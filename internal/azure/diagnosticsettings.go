package azure

import (
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Diagnostic settings: the second of the two sources that could not reach a
// Log Analytics workspace.
//
// A `Microsoft.Insights/diagnosticSettings` resource says "send this scope's
// platform logs to that workspace". It has always been STORABLE here --
// it is an ordinary ARM extension resource and the generic path in arm.go
// handles its PUT, GET and DELETE without a hook -- so an apply succeeded,
// Terraform read it back cleanly, and the workspace it named stayed empty
// for ever. A setting that is accepted and does nothing is worse than one
// that is refused: the configuration says the audit is on. That is the
// lesson Pub/Sub's `setIamPolicy` taught, whose comment claimed the policy
// was "recorded, never enforced" while the code threw it away.
//
// # What a platform log IS here, and the one stated divergence
//
// Real Azure routes two different things through a diagnostic setting: the
// subscription ACTIVITY log, which is control-plane operations and lands in
// `AzureActivity`, and a resource's own diagnostic CATEGORIES, which land in
// `AzureDiagnostics` or a resource-specific table. Nimbus has the first and
// not the second: every ARM request is a control-plane operation it knows
// everything about, and a storage account here emits no `StorageRead`
// category because nothing in the emulator generates one.
//
// So a setting at ANY scope collects ARM operations within that scope into
// `AzureActivity`. At subscription scope that is exactly what Azure does. At
// resource scope Azure would use the resource's own categories instead, so
// the table name diverges -- stated here rather than discovered, and chosen
// because the alternative is an empty table under a more faithful name. The
// `logs` and `metrics` category lists are stored and read back verbatim and
// do not filter, for the same reason: there is one category of log to filter.
//
// # Why it hangs off ServeHTTP
//
// The request event is published there, once the status and the duration are
// known -- and that is also the only place that knows them. Note the
// ordering rule this package already recorded: `store.Put` publishes the
// RESOURCE event in the middle of handling a request and `ServeHTTP`
// publishes the REQUEST event afterwards, so looking backwards from a
// resource change for "the call that did this" finds the previous one. The
// activity row is written from the request itself for that reason, rather
// than by correlating two events.

// tableAzureActivity is Azure's own name for the control-plane log, so a
// query copied from a tutorial finds it.
const tableAzureActivity = "AzureActivity"

// typeDiagnosticSettings is the extension resource's ARM type.
const typeDiagnosticSettings = "Microsoft.Insights/diagnosticSettings"

// activityColumns is AzureActivity's shape. A BUILT-IN table's columns carry
// no `_s` suffix -- that convention belongs to custom columns the service
// creates, and Azure's own tables have real schemas. Fixed rather than
// derived from the rows, so a query against an empty AzureActivity is
// answered rather than refused for an unknown column: an audit workspace
// nobody has written to yet is the ordinary state of a new one.
var activityColumns = []queryColumn{
	{Name: "TimeGenerated", Type: "datetime"},
	{Name: "Category", Type: "string"},
	{Name: "OperationName", Type: "string"},
	{Name: "OperationNameValue", Type: "string"},
	{Name: "ResourceId", Type: "string"},
	{Name: "ResourceGroup", Type: "string"},
	{Name: "SubscriptionId", Type: "string"},
	{Name: "ActivityStatusValue", Type: "string"},
	{Name: "Level", Type: "string"},
	{Name: "Caller", Type: "string"},
	{Name: "CallerIpAddress", Type: "string"},
	{Name: "HTTPRequest", Type: "string"},
	{Name: "DurationMs", Type: "real"},
}

// ingestActivity records one completed ARM request in every workspace a
// diagnostic setting routes it to.
//
// Cheap when nothing is configured, which is the common case: one store
// listing of a type that usually has no members, and then nothing.
func (s *Server) ingestActivity(r *http.Request, status int, durationMs float64) {
	// Only ARM, and this test FIRST because it is the cheap one: every
	// request on this listener reaches here, and store.List takes the
	// store's lock and walks every resource. A data-plane request is not a
	// control-plane operation -- and the query API is reached on this same
	// listener, so collecting everything would make every READ of the
	// table add a row to it, and the table would grow each time anybody
	// looked at it.
	resourceID, operation, ok := armOperation(r)
	if !ok {
		return
	}

	settings := s.store.List(func(res *core.Resource) bool {
		return eq(res.Type, typeDiagnosticSettings)
	})

	for _, set := range settings {
		scope := diagnosticScope(set.ID)
		if !scopeCovers(scope, resourceID) {
			continue
		}
		customerID := s.diagnosticWorkspace(set)
		if customerID == "" {
			continue
		}
		s.logs.append(customerID, logLine{
			Time:  time.Now().UTC().Format(time.RFC3339),
			Table: tableAzureActivity,
			Fields: map[string]string{
				"Category":            "Administrative",
				"OperationName":       operation,
				"OperationNameValue":  operation,
				"ResourceId":          resourceID,
				"ResourceGroup":       resourceGroupOf(resourceID),
				"SubscriptionId":      subscriptionOf(resourceID),
				"ActivityStatusValue": activityStatus(status),
				"Level":               activityLevel(status),
				"Caller":              activityCaller(r),
				"CallerIpAddress":     callerIP(r),
				"HTTPRequest":         r.Method + " " + r.URL.Path,
				"DurationMs":          strconv.FormatFloat(durationMs, 'f', -1, 64),
			},
		})
	}
}

// armOperation turns a request into the resource it was about and Azure's
// own operation name for it, or reports false for anything that is not an
// ARM write, read or delete of a resource.
//
// The operation name is UPPER-CASED, because Azure's is
// ("MICROSOFT.STORAGE/STORAGEACCOUNTS/WRITE") and a query compares against
// that spelling.
func armOperation(r *http.Request) (resourceID, operation string, ok bool) {
	// parseTarget is the discriminator, and it is enough on its own: it
	// resolves an ARM path and refuses everything else, so a data-plane
	// request is rejected here without a path-prefix test in front of it.
	// An explicit prefix check was written first and deleted -- an
	// injection removing it broke no test, correctly, because every
	// non-ARM path it would have caught parseTarget refuses anyway.
	t, parsed := parseTarget(r.URL.Path)
	if !parsed || t.ID == "" {
		return "", "", false
	}

	var verb string
	switch r.Method {
	case http.MethodPut, http.MethodPatch:
		verb = "WRITE"
	case http.MethodDelete:
		verb = "DELETE"
	case http.MethodPost:
		// A POST's verb is already on the end of the Type, which is the
		// rule the action classifier follows too.
		verb = "ACTION"
	default:
		// A GET is deliberately NOT collected. Azure's activity log
		// records management WRITES and deletes; including reads would
		// bury the writes under Terraform's own refresh, which reads
		// every resource on every plan.
		return "", "", false
	}
	typ := t.Type
	if typ == "" {
		return "", "", false
	}
	return t.ID, strings.ToUpper(typ + "/" + verb), true
}

// diagnosticScope is the resource a setting is attached to: everything
// before the `/providers/Microsoft.Insights/diagnosticSettings/` segment.
// An extension resource's id embeds its target, so there is nothing to
// look up.
func diagnosticScope(settingID string) string {
	lower := strings.ToLower(settingID)
	marker := "/providers/microsoft.insights/diagnosticsettings/"
	if i := strings.Index(lower, marker); i >= 0 {
		return settingID[:i]
	}
	return settingID
}

// diagnosticWorkspace reads the setting's workspaceId and turns it into the
// customerId the log store is keyed by.
//
// Keyed by customerId rather than by ARM id because that is what the data
// plane is addressed by and what the store already holds -- see logstore.go.
func (s *Server) diagnosticWorkspace(set *core.Resource) string {
	var body map[string]any
	if json.Unmarshal(set.Body, &body) != nil {
		return ""
	}
	props, _ := body["properties"].(map[string]any)
	wsID := str(props["workspaceId"])
	if wsID == "" {
		// A setting may instead name a storage account or an event hub.
		// Nimbus routes neither, and says so by collecting nothing rather
		// than by guessing that a workspace was meant.
		return ""
	}
	res, err := s.store.Get(wsID)
	if err != nil {
		return ""
	}
	var wsBody map[string]any
	if json.Unmarshal(res.Body, &wsBody) != nil {
		return ""
	}
	wsProps, _ := wsBody["properties"].(map[string]any)
	return strings.ToLower(str(wsProps["customerId"]))
}

func activityStatus(status int) string {
	if status >= 400 {
		return "Failure"
	}
	return "Success"
}

func activityLevel(status int) string {
	if status >= 400 {
		return "Error"
	}
	return "Informational"
}

// activityCaller names the principal, which is what an audit row is for.
// The same `oid` the enforcement point resolves, so the audit and the
// decision agree about who called.
func activityCaller(r *http.Request) string {
	if oid := objectIDFromToken(r.Header.Get("Authorization")); oid != "" {
		return oid
	}
	return "nimbus"
}

func callerIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// resourceGroupOf and subscriptionOf read the two scope segments an
// AzureActivity row carries, from the id rather than from the request, so a
// case-insensitive path still reports the casing the resource was created
// with.
func resourceGroupOf(id string) string { return idSegmentAfter(id, "resourcegroups") }

func subscriptionOf(id string) string { return idSegmentAfter(id, "subscriptions") }

func idSegmentAfter(id, want string) string {
	seg := strings.Split(strings.Trim(id, "/"), "/")
	for i := 0; i+1 < len(seg); i++ {
		if strings.EqualFold(seg[i], want) {
			return seg[i+1]
		}
	}
	return ""
}
