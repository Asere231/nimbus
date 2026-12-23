package aws

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Event source mappings: the thing that invokes a function from a stream.
//
// This closes a pairing Nimbus made for itself. DynamoDB got streams and
// Lambda got versions, and the roadmap then said, accurately, "nothing
// invokes a Lambda from a stream: you read it yourself" -- which leaves
// out the whole point of a stream. A mapping is the poller in between.
//
// # It is a POLLER, and that is the part worth understanding
//
// Lambda does not "receive" stream events. A managed poller owned by the
// Lambda service reads the stream on a schedule, batches what it finds and
// invokes the function with those records. Everything a mapping configures
// -- batch size, batching window, starting position -- is configuration of
// that poller, which is why a mapping is a resource of its own rather than
// a field on the function. Nimbus's poller is a goroutine per mapping and
// behaves the same way.
//
// # What a failure does
//
// A handler that throws blocks its records: the batch is sent again until it
// succeeds, runs out of the retries the mapping allows, or is too old. The
// defaults allow every retry for the 24 hours a stream keeps a record, so with
// nothing configured one bad record really does stop everything behind it, as
// it does in AWS. Bisecting, a retry limit, a record age and an on-failure
// destination are the ways out, and all of them decide here.
//
// Nimbus has one shard per table. A mapping's parallelization factor divides
// that shard into lanes by item key, as Lambda's does, so a bad record holds
// up only the items in its lane.

const typeEventSourceMapping = "AWS::Lambda::EventSourceMapping"

// esmPollInterval is how often a mapping looks for new records. Real
// Lambda polls about four times a second for DynamoDB; this is slower
// because nothing here is under load and a tight loop is noise in the
// activity feed.
const esmPollInterval = 500 * time.Millisecond

// eventSourceMapping is the stored shape. The field names are the wire's,
// because the provider reads most of them back on every refresh.
type eventSourceMapping struct {
	UUID                  string  `json:"UUID"`
	EventSourceArn        string  `json:"EventSourceArn"`
	FunctionArn           string  `json:"FunctionArn"`
	State                 string  `json:"State"`
	StateTransitionReason string  `json:"StateTransitionReason"`
	LastModified          float64 `json:"LastModified"`
	LastProcessingResult  string  `json:"LastProcessingResult"`
	StartingPosition      string  `json:"StartingPosition,omitempty"`

	esmSettings

	// Enabled is not a wire field on the way out -- State carries it --
	// but it is what the client sends and what the poller reads.
	NimbusEnabled bool `json:"nimbusEnabled"`
	// NimbusCursor is where a mapping made before lanes had read up to.
	NimbusCursor int64 `json:"nimbusCursor"`
	// NimbusLanes is how far each lane has read and what it is in the middle
	// of. Stored rather than held in the goroutine, so a restart neither
	// replays everything nor forgets how often a batch has failed.
	NimbusLanes []esmLane         `json:"nimbusLanes,omitempty"`
	NimbusTags  map[string]string `json:"nimbusTags,omitempty"`
}

// esmSettings are what a client may set on create and change on update.
type esmSettings struct {
	BatchSize                      int                `json:"BatchSize"`
	MaximumBatchingWindowInSeconds int                `json:"MaximumBatchingWindowInSeconds"`
	ParallelizationFactor          int                `json:"ParallelizationFactor"`
	MaximumRecordAgeInSeconds      int                `json:"MaximumRecordAgeInSeconds"`
	MaximumRetryAttempts           int                `json:"MaximumRetryAttempts"`
	BisectBatchOnFunctionError     bool               `json:"BisectBatchOnFunctionError"`
	TumblingWindowInSeconds        int                `json:"TumblingWindowInSeconds"`
	FunctionResponseTypes          []string           `json:"FunctionResponseTypes,omitempty"`
	DestinationConfig              *destinationConfig `json:"DestinationConfig,omitempty"`
	FilterCriteria                 *filterCriteria    `json:"FilterCriteria,omitempty"`
}

func defaultESMSettings() esmSettings {
	return esmSettings{BatchSize: 100, ParallelizationFactor: 1,
		MaximumRecordAgeInSeconds: -1, MaximumRetryAttempts: -1}
}

// UnmarshalJSON reads a mapping saved before these settings existed: its
// absent retry limit and record age mean "no limit" and not zero.
func (m *eventSourceMapping) UnmarshalJSON(data []byte) error {
	type plain eventSourceMapping
	p := plain{esmSettings: defaultESMSettings()}
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	*m = eventSourceMapping(p)
	return nil
}

func (e *esmSettings) reportsItems() bool {
	return len(e.FunctionResponseTypes) > 0 // the one value there is
}

// esmRefused are settings Nimbus has nothing behind.
var esmRefused = map[string]string{
	"KMSKeyArn":                           "Nimbus has no KMS",
	"MetricsConfig":                       "Nimbus keeps no CloudWatch metrics",
	"LoggingConfig":                       "Nimbus writes no mapping logs",
	"ProvisionedPollerConfig":             "it is for Kafka and SQS sources",
	"ScalingConfig":                       "it is for SQS sources",
	"SourceAccessConfigurations":          "it is for Kafka and MQ sources",
	"SelfManagedEventSource":              "it is for Kafka sources",
	"SelfManagedKafkaEventSourceConfig":   "it is for Kafka sources",
	"AmazonManagedKafkaEventSourceConfig": "it is for Kafka sources",
	"DocumentDBEventSourceConfig":         "it is for DocumentDB sources",
	"Topics":                              "it is for Kafka sources",
	"Queues":                              "it is for MQ sources",
	"StartingPositionTimestamp":           "it is for Kinesis and Kafka sources",
}

// refuseSettings refuses a setting a client really set. An SDK sends the ones
// it was not given as null, empty or {}, and those must pass.
func refuseSettings(req map[string]any, refused map[string]string) *apiError {
	for _, name := range sortedKeys(refused) {
		if isSet(req[name]) {
			return &apiError{Status: 400, Code: "InvalidParameterValueException",
				Message: "Nimbus does not support " + name + ": " + refused[name] + "."}
		}
	}
	return nil
}

func isSet(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case bool:
		return x
	case []any:
		return len(x) > 0
	case map[string]any:
		for _, inner := range x {
			if isSet(inner) {
				return true
			}
		}
		return false
	}
	return true
}

// apply reads the settings present in a request over the ones there are, and
// checks the result.
func (s *Server) applyESM(settings *esmSettings, req map[string]any) *apiError {
	bad := func(format string, args ...any) *apiError {
		return &apiError{Status: 400, Code: "InvalidParameterValueException", Message: fmt.Sprintf(format, args...)}
	}
	if aerr := refuseSettings(req, esmRefused); aerr != nil {
		return aerr
	}
	// An object given is given whole: {} removes the filters or the
	// destination, and an empty list the response types.
	for name, clearIt := range map[string]func(){
		"FilterCriteria":        func() { settings.FilterCriteria = nil },
		"DestinationConfig":     func() { settings.DestinationConfig = nil },
		"FunctionResponseTypes": func() { settings.FunctionResponseTypes = nil },
	} {
		if req[name] != nil {
			clearIt()
		}
	}
	raw, _ := json.Marshal(req)
	if err := json.Unmarshal(raw, settings); err != nil {
		return bad("%s", err)
	}
	if settings.FilterCriteria != nil && len(settings.FilterCriteria.Filters) == 0 {
		settings.FilterCriteria = nil
	}
	if _, err := settings.FilterCriteria.compile(); err != nil {
		return bad("Invalid filter pattern definition: %s", err)
	}
	between := func(name string, v, least, most int) *apiError {
		if v < least || v > most {
			return bad("%s is %d; it must be between %d and %d.", name, v, least, most)
		}
		return nil
	}
	for _, aerr := range []*apiError{
		between("BatchSize", settings.BatchSize, 1, 10000),
		between("MaximumBatchingWindowInSeconds", settings.MaximumBatchingWindowInSeconds, 0, 300),
		between("ParallelizationFactor", settings.ParallelizationFactor, 1, 10),
		between("MaximumRetryAttempts", settings.MaximumRetryAttempts, -1, 10000),
		between("TumblingWindowInSeconds", settings.TumblingWindowInSeconds, 0, 900),
		s.checkDestination(settings.DestinationConfig.failure(), "sqs", "s3"),
	} {
		if aerr != nil {
			return aerr
		}
	}
	if age := settings.MaximumRecordAgeInSeconds; age != -1 {
		if aerr := between("MaximumRecordAgeInSeconds", age, 60, 604800); aerr != nil {
			return aerr
		}
	}
	if settings.DestinationConfig.success() != "" {
		return bad("An event source mapping has an OnFailure destination only.")
	}
	for _, kind := range settings.FunctionResponseTypes {
		if kind != "ReportBatchItemFailures" {
			return bad("FunctionResponseTypes has one value, ReportBatchItemFailures; %q is not it.", kind)
		}
	}
	return nil
}

func (s *Server) esmARN(uuid string) string {
	return arn("lambda", s.cfg.Region, s.cfg.AccountID, "event-source-mapping:"+uuid)
}

// --- the API --------------------------------------------------------------

func (s *Server) createEventSourceMapping(w http.ResponseWriter, r *http.Request) *apiError {
	var req map[string]any
	if err := readJSON(r, &req); err != nil {
		return &apiError{Status: 400, Code: "InvalidParameterValueException", Message: err.Error()}
	}
	source, function := str(req["EventSourceArn"]), str(req["FunctionName"])
	if source == "" || function == "" {
		return &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: "EventSourceArn and FunctionName are both required"}
	}
	functionARN, aerr := s.mappedFunction(function)
	if aerr != nil {
		return aerr
	}
	// The event source has to EXIST, and be something Nimbus can poll.
	// Refusing here beats a mapping that reports Enabled and silently
	// never fires -- which is indistinguishable from a handler that is
	// never reached.
	table, aerr := s.streamTableFor(source)
	if aerr != nil {
		return aerr
	}

	enabled, given := req["Enabled"].(bool)
	m := eventSourceMapping{
		UUID:                 stableUUID(source + "/" + functionARN),
		EventSourceArn:       source,
		FunctionArn:          functionARN,
		StartingPosition:     str(req["StartingPosition"]),
		LastProcessingResult: "No records processed",
		NimbusEnabled:        enabled || !given,
		esmSettings:          defaultESMSettings(),
		NimbusTags:           stringMap(req["Tags"]),
	}
	if aerr := s.applyESM(&m.esmSettings, req); aerr != nil {
		return aerr
	}
	if s.store.Exists(s.esmARN(m.UUID)) {
		return &apiError{Status: 409, Code: "ResourceConflictException",
			Message: "An event source mapping between " + source +
				" and " + functionARN + " already exists"}
	}
	// TRIM_HORIZON starts at the beginning of what the stream still holds;
	// LATEST skips it. Getting this backwards either replays every record
	// a table ever saw or silently drops the ones already there.
	switch m.StartingPosition {
	case "TRIM_HORIZON":
	case "LATEST":
		if _, last, has := s.streams.bounds(table); has {
			m.NimbusCursor = last
		}
	default:
		return &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: fmt.Sprintf("StartingPosition is %q; a stream needs TRIM_HORIZON or LATEST.", m.StartingPosition)}
	}
	m.State = esmState(m.NimbusEnabled)
	m.StateTransitionReason = "User action"
	m.LastModified = esmNow()

	if aerr := s.saveESM(&m); aerr != nil {
		return aerr
	}
	s.startPoller(m.UUID)
	writeJSON(w, 202, m.wire(s))
	return nil
}

// mappedFunction is the ARN a mapping calls. A qualifier stays in it: a
// mapping onto an alias follows the alias.
func (s *Server) mappedFunction(ref string) (string, *apiError) {
	qualifier := lambdaQualifier(ref, nil)
	name := lambdaName(ref)
	if !strings.HasPrefix(ref, "arn:") {
		name, _, _ = strings.Cut(name, ":")
	}
	fn, aerr := s.loadFunction(name)
	if aerr != nil {
		return "", aerr
	}
	if qualifier == "" {
		return fn.FunctionArn, nil
	}
	if _, aerr := s.resolveQualified(name, qualifier); aerr != nil {
		return "", aerr
	}
	return fn.FunctionArn + ":" + qualifier, nil
}

// esmState is what the provider waits on. "Enabled"/"Disabled" rather
// than a bool, because that is the field the API reports.
func esmState(enabled bool) string {
	if enabled {
		return "Enabled"
	}
	return "Disabled"
}

func esmNow() float64 { return float64(time.Now().UnixMilli()) / 1000 }

// wire is the mapping on its way out, without Nimbus's own bookkeeping.
func (m eventSourceMapping) wire(s *Server) map[string]any {
	types := m.FunctionResponseTypes
	if types == nil {
		types = []string{}
	}
	out := map[string]any{
		"UUID":                           m.UUID,
		"EventSourceMappingArn":          s.esmARN(m.UUID),
		"EventSourceArn":                 m.EventSourceArn,
		"FunctionArn":                    m.FunctionArn,
		"State":                          m.State,
		"StateTransitionReason":          m.StateTransitionReason,
		"LastModified":                   m.LastModified,
		"LastProcessingResult":           m.LastProcessingResult,
		"StartingPosition":               m.StartingPosition,
		"BatchSize":                      m.BatchSize,
		"MaximumBatchingWindowInSeconds": m.MaximumBatchingWindowInSeconds,
		"ParallelizationFactor":          m.ParallelizationFactor,
		"MaximumRecordAgeInSeconds":      m.MaximumRecordAgeInSeconds,
		"MaximumRetryAttempts":           m.MaximumRetryAttempts,
		"BisectBatchOnFunctionError":     m.BisectBatchOnFunctionError,
		"TumblingWindowInSeconds":        m.TumblingWindowInSeconds,
		"FunctionResponseTypes":          types,
		"DestinationConfig":              map[string]any{"OnFailure": map[string]any{}},
	}
	if target := m.DestinationConfig.failure(); target != "" {
		out["DestinationConfig"] = m.DestinationConfig
	}
	if m.FilterCriteria != nil {
		out["FilterCriteria"] = m.FilterCriteria
	}
	return out
}

func (s *Server) loadESM(uuid string) (*eventSourceMapping, *apiError) {
	res, err := s.store.Get(s.esmARN(uuid))
	if err != nil || res.Type != typeEventSourceMapping {
		return nil, &apiError{Status: 404, Code: "ResourceNotFoundException",
			Message: "The resource you requested does not exist."}
	}
	var m eventSourceMapping
	if err := json.Unmarshal(res.Body, &m); err != nil {
		return nil, &apiError{Status: 500, Code: "ServiceException", Message: err.Error()}
	}
	return &m, nil
}

func (s *Server) saveESM(m *eventSourceMapping) *apiError {
	body, err := json.Marshal(m)
	if err != nil {
		return &apiError{Status: 500, Code: "ServiceException", Message: err.Error()}
	}
	s.store.Put(&core.Resource{
		Cloud:    "aws",
		ID:       s.esmARN(m.UUID),
		Type:     typeEventSourceMapping,
		Name:     m.UUID,
		ParentID: s.lambdaARN(lambdaName(m.FunctionArn)),
		Body:     body,
	})
	return nil
}

func (s *Server) getEventSourceMapping(w http.ResponseWriter, uuid string) *apiError {
	m, aerr := s.loadESM(uuid)
	if aerr != nil {
		return aerr
	}
	writeJSON(w, 200, m.wire(s))
	return nil
}

func (s *Server) listEventSourceMappings(w http.ResponseWriter, r *http.Request) *apiError {
	q := r.URL.Query()
	wantFn := lambdaName(q.Get("FunctionName"))
	wantSrc := q.Get("EventSourceArn")

	out := []map[string]any{}
	for _, res := range s.store.List(func(r *core.Resource) bool {
		return r.Type == typeEventSourceMapping
	}) {
		var m eventSourceMapping
		if json.Unmarshal(res.Body, &m) != nil {
			continue
		}
		if wantFn != "" && !strings.EqualFold(lambdaName(m.FunctionArn), wantFn) {
			continue
		}
		if wantSrc != "" && !strings.EqualFold(m.EventSourceArn, wantSrc) {
			continue
		}
		out = append(out, m.wire(s))
	}
	sort.Slice(out, func(i, j int) bool {
		return str(out[i]["UUID"]) < str(out[j]["UUID"])
	})
	writeJSON(w, 200, map[string]any{"EventSourceMappings": out})
	return nil
}

func (s *Server) updateEventSourceMapping(w http.ResponseWriter, r *http.Request, uuid string) *apiError {
	m, aerr := s.loadESM(uuid)
	if aerr != nil {
		return aerr
	}
	var req map[string]any
	if err := readJSON(r, &req); err != nil {
		return &apiError{Status: 400, Code: "InvalidParameterValueException", Message: err.Error()}
	}
	// A field the client left out keeps its value: this is a partial
	// update, and the provider sends only what changed.
	settings := m.esmSettings
	if aerr := s.applyESM(&settings, req); aerr != nil {
		return aerr
	}
	functionARN := m.FunctionArn
	if name := str(req["FunctionName"]); name != "" {
		if functionARN, aerr = s.mappedFunction(name); aerr != nil {
			return aerr
		}
	}
	// In one step with the poller's own writes, or a change could put back
	// the place it had read up to.
	err := updateTyped(s, s.esmARN(uuid), func(stored *eventSourceMapping) {
		if enabled, given := req["Enabled"].(bool); given {
			stored.NimbusEnabled = enabled
			stored.State = esmState(enabled)
		}
		stored.esmSettings = settings
		stored.FunctionArn = functionARN
		stored.LastModified = esmNow()
		*m = *stored
	})
	if err != nil {
		return &apiError{Status: 404, Code: "ResourceNotFoundException",
			Message: "The resource you requested does not exist."}
	}
	writeJSON(w, 202, m.wire(s))
	return nil
}

func (s *Server) deleteEventSourceMapping(w http.ResponseWriter, uuid string) *apiError {
	m, aerr := s.loadESM(uuid)
	if aerr != nil {
		return aerr
	}
	s.stopPoller(uuid)
	_, _ = s.store.Delete(s.esmARN(uuid))
	m.State = "Deleting"
	writeJSON(w, 202, m.wire(s))
	return nil
}

// streamTableFor resolves an event source ARN to the table whose stream it
// names, refusing anything Nimbus cannot poll.
//
// Refusing by NAME rather than accepting and never firing: a mapping that
// reports Enabled and silently delivers nothing is indistinguishable from
// a handler that is never reached, which is the worst of both.
func (s *Server) streamTableFor(eventSource string) (string, *apiError) {
	for _, t := range s.streamTables() {
		if strings.EqualFold(s.streamARN(t), eventSource) {
			return t.TableName, nil
		}
	}
	if strings.Contains(strings.ToLower(eventSource), ":table/") {
		return "", &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: "Stream not found, or the table has no stream enabled: " + eventSource}
	}
	return "", &apiError{Status: 400, Code: "InvalidParameterValueException",
		Message: "Nimbus polls DynamoDB streams only; " + eventSource +
			" is not one (Kinesis, SQS and Kafka sources are not supported)"}
}
