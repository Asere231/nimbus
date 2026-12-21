package azure

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // a cron rule names a time zone, and Windows has no list of them

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/cron"
	"github.com/Asere231/nimbus/internal/engines/run"
)

// What a container app's scale rules ask for (2026-12-19).
//
// The numbers are Microsoft's ("Scaling in Azure Container Apps", read
// 2026-12-19):
//
//	"Every 15 seconds, the number of concurrent requests is calculated as the
//	 number of requests in the past 15 seconds divided by 15"
//	polling interval 30 s, for the other rules
//	desiredReplicas = ceil(currentMetricValue / targetMetricValue)
//	min(maxReplicaCount, desiredReplicas, max(4, 2*currentReplicaCount)),
//	 and from none to one first
//	scale in only once it has been right for 300 s
//	to none only 300 s (the cooldown period) after the last event
//	no rule at all: HTTP, 10 requests, 0 to 10 replicas
//
// Several rules: the one that asks for the most decides, as KEDA has it.
//
// http, azure-queue, cron, cpu and memory rules are evaluated (cpu and
// memory in containerapp_resource_scale.go). tcp and the ones that read a
// service Nimbus does not have are stored and not evaluated. An app that has one keeps a replica whatever minReplicas says,
// because nothing here could ever start it again; that is Nimbus's choice.
//
// Doing it is in containerapp_replicas.go.

const (
	httpScaleWindow    = 15 * time.Second
	scaleInWindow      = 300 * time.Second
	defaultAppCooldown = 300
	defaultAppMax      = 10
	defaultConcurrency = 10
	// azureMaxReplicas is Azure's own limit. Nimbus runs run.MaxReplicas.
	azureMaxReplicas = 1000
)

// appScale is a container app's template.scale, read.
type appScale struct {
	min, max           int
	interval, cooldown time.Duration
	rules              []appRule
}

// start is how many replicas a new or woken app begins with: minReplicas, and
// one for none, since Azure starts a revision before it scales it.
func (s appScale) start() int { return max(1, s.min) }

// appRule is one scale rule. An azureQueue rule is KEDA's azure-queue scaler
// by a shorter name, and is read as one.
type appRule struct {
	name, kind  string
	concurrency int            // http
	custom      map[string]any // the others: metadata, auth, identity
}

func (r appRule) is(kind string) bool { return r.kind == kind }

// evaluated reports whether Nimbus reads this kind of rule.
func (r appRule) evaluated() bool {
	return r.is("http") || r.is("azure-queue") || r.is("cron") || r.is("cpu") || r.is("memory") || r.is("tcp") || r.is("azure-blob")
}

func readAppScale(props map[string]any) appScale {
	template, _ := props["template"].(map[string]any)
	scale, _ := template["scale"].(map[string]any)
	out := appScale{
		min:      intOr(scale["minReplicas"], 0),
		max:      intOr(scale["maxReplicas"], defaultAppMax),
		interval: time.Duration(intOr(scale["pollingInterval"], defaultPollingInterval)) * time.Second,
		cooldown: time.Duration(intOr(scale["cooldownPeriod"], defaultAppCooldown)) * time.Second,
	}
	for _, raw := range toList(scale["rules"]) {
		if rule, _ := raw.(map[string]any); rule != nil {
			out.rules = append(out.rules, readAppRule(rule))
		}
	}
	if len(out.rules) == 0 && appIngress(props) != nil {
		// "If you don't create a scale rule, the default scale rule is
		// applied": http. An ingress that is tcp has no http to count.
		rule := appRule{name: "the default rule", kind: "http", concurrency: defaultConcurrency}
		if isTCPIngress(props) {
			rule.kind = "tcp"
		}
		out.rules = []appRule{rule}
	}
	return out
}

func readAppRule(rule map[string]any) appRule {
	out := appRule{name: str(rule["name"])}
	if http, _ := rule["http"].(map[string]any); http != nil {
		out.kind = "http"
		meta, _ := http["metadata"].(map[string]any)
		n, err := ruleNumber(meta, "concurrentRequests", defaultConcurrency)
		if err != nil {
			n = 0 // refused by checkAppScale
		}
		out.concurrency = n
		return out
	}
	if tcp, _ := rule["tcp"].(map[string]any); tcp != nil {
		out.kind = "tcp"
		meta, _ := tcp["metadata"].(map[string]any)
		n, err := ruleNumber(meta, "concurrentConnections", defaultConcurrency)
		if err != nil {
			n = 0 // refused by checkAppScale
		}
		out.concurrency = n
		return out
	}
	if q, _ := rule["azureQueue"].(map[string]any); q != nil {
		meta := map[string]any{"queueName": q["queueName"], "accountName": q["accountName"]}
		if q["queueLength"] != nil {
			meta["queueLength"] = q["queueLength"]
		}
		out.kind = "azure-queue"
		out.custom = map[string]any{"name": out.name, "type": out.kind,
			"metadata": meta, "auth": q["auth"], "identity": q["identity"]}
		return out
	}
	custom, _ := rule["custom"].(map[string]any)
	out.kind, out.custom = strings.ToLower(str(custom["type"])), custom
	return out
}

func appIngress(props map[string]any) map[string]any {
	cfg, _ := props["configuration"].(map[string]any)
	ingress, _ := cfg["ingress"].(map[string]any)
	return ingress
}

// checkAppScale refuses limits no app could keep to. Azure's own numbers,
// except the two refusals its pages do not mention: a minimum above the
// maximum, and an interval of nothing.
func checkAppScale(props map[string]any) *armError {
	scale := readAppScale(props)
	bad := func(format string, args ...any) *armError {
		return &armError{400, "InvalidParameterValue", fmt.Sprintf(format, args...) + " (Nimbus's wording)."}
	}
	switch {
	case scale.min < 0 || scale.min > azureMaxReplicas:
		return bad("minReplicas is %d, and has to be between 0 and %d", scale.min, azureMaxReplicas)
	case scale.max < 1 || scale.max > azureMaxReplicas:
		return bad("maxReplicas is %d, and has to be between 1 and %d", scale.max, azureMaxReplicas)
	case scale.min > scale.max:
		return bad("minReplicas is %d, which is more than maxReplicas, %d", scale.min, scale.max)
	case scale.interval < time.Second:
		return bad("pollingInterval has to be at least one second")
	case scale.cooldown < 0:
		return bad("cooldownPeriod cannot be less than 0")
	}
	for _, rule := range scale.rules {
		if rule.kind == "" {
			return bad("the scale rule '%s' has no type: it needs http, tcp, azureQueue or custom", rule.name)
		}
		if rule.is("tcp") && rule.concurrency < 1 {
			return bad("the scale rule '%s' needs concurrentConnections of at least 1", rule.name)
		}
		if rule.is("http") && rule.concurrency < 1 {
			return bad("the scale rule '%s' needs concurrentRequests of at least 1", rule.name)
		}
		if rule.is("cpu") || rule.is("memory") {
			if _, err := readResourceTarget(rule); err != nil {
				return bad("the scale rule '%s' %v", rule.name, err)
			}
		}
	}
	return nil
}

// asks is what one rule, or all of them, come to: whether there is anything
// to run for, and how many replicas it takes.
type asks struct {
	active bool
	want   int
	rule   string
}

func (a asks) or(b asks) asks {
	if b.want > a.want {
		a.want, a.rule = b.want, b.rule
	}
	a.active = a.active || b.active
	return a
}

// httpAsks is an http rule's: requests is how many were being answered at some
// moment of the last 15 seconds.
func httpAsks(rule appRule, requests int) asks {
	per := rule.concurrency * int(httpScaleWindow/time.Second)
	return asks{active: requests > 0, want: (requests + per - 1) / per, rule: rule.name}
}

// cronAsks is a cron rule's. KEDA: desiredReplicas "between the start and end
// of the cron schedule", which is whenever the next end comes before the next
// start.
func cronAsks(rule appRule, now time.Time) (asks, error) {
	meta, _ := rule.custom["metadata"].(map[string]any)
	want, err := ruleNumber(meta, "desiredReplicas", 0)
	if err != nil {
		return asks{}, err
	}
	if want < 1 {
		return asks{}, fmt.Errorf("it needs desiredReplicas of at least 1")
	}
	if str(meta["timezone"]) == "" {
		return asks{}, fmt.Errorf("it needs a timezone")
	}
	zone, err := time.LoadLocation(str(meta["timezone"]))
	if err != nil {
		return asks{}, fmt.Errorf("'%s' is not a time zone", str(meta["timezone"]))
	}
	start, err := cron.Parse(str(meta["start"]))
	if err != nil {
		return asks{}, fmt.Errorf("start: %w", err)
	}
	end, err := cron.Parse(str(meta["end"]))
	if err != nil {
		return asks{}, fmt.Errorf("end: %w", err)
	}
	if str(meta["start"]) == str(meta["end"]) {
		return asks{}, fmt.Errorf("start and end are the same")
	}
	// The schedule reads a clock on the wall, and package cron reads UTC.
	l := now.In(zone)
	wall := time.Date(l.Year(), l.Month(), l.Day(), l.Hour(), l.Minute(), l.Second(), 0, time.UTC)
	starts, ends := start.Next(wall), end.Next(wall)
	if ends.IsZero() || !starts.IsZero() && starts.Before(ends) {
		return asks{}, nil
	}
	return asks{active: true, want: want, rule: rule.name}, nil
}

// --- deciding -----------------------------------------------------------------

// appLoad is one app's requests and what its scaling remembers. In memory: a
// restart begins the two waits of 300 seconds again, which keeps replicas
// longer and never loses one.
type appLoad struct {
	mu sync.Mutex

	open  int         // requests being answered now
	ended []time.Time // when the others ended, the oldest first

	since    time.Time       // when this started being watched
	active   time.Time       // when a rule last had something to run for
	http     time.Time       // when the http rules are read next
	poll     time.Time       // when the others are
	polled   asks            // what those last said
	broken   bool            // one of them could not be evaluated
	wanted   []pastAsk       // what was asked for in the last 300 s
	said     map[string]bool // what has been said already
	changing bool
}

type pastAsk struct {
	at time.Time
	n  int
}

// begin counts a request in. A request counts for as long as it is open and
// in the 15 seconds after it: Microsoft's page counts requests "in the past 15
// seconds" and does not say what one that lasts longer is.
func (l *appLoad) begin() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.open++
}

func (l *appLoad) end(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.open--
	l.ended = append(l.ended, now)
	l.trim(now)
}

func (l *appLoad) trim(now time.Time) {
	i := 0
	for i < len(l.ended) && now.Sub(l.ended[i]) >= httpScaleWindow {
		i++
	}
	l.ended = l.ended[i:]
}

func (l *appLoad) requests(now time.Time) int {
	l.trim(now)
	return l.open + len(l.ended)
}

// restart forgets everything but the requests, for an app that was written,
// started or woken.
func (l *appLoad) restart(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.since, l.active = now, now
	l.http, l.poll = now.Add(httpScaleWindow), now
	l.polled, l.broken, l.wanted, l.said = asks{}, false, nil, nil
}

// decide is how many replicas an app should have now, having current.
func (l *appLoad) decide(now time.Time, scale appScale, current int, a asks, floor int) int {
	limit := min(scale.max, run.MaxReplicas)
	floor = min(floor, limit)
	if a.active {
		l.active = now
	}
	if current == 0 {
		if !a.active {
			return floor
		}
		return max(floor, 1)
	}
	if floor == 0 && !a.active && now.Sub(l.active) >= scale.cooldown {
		return 0
	}
	want := max(min(a.want, limit), floor, 1)
	if len(l.wanted) == 0 {
		l.wanted = append(l.wanted, pastAsk{l.since, current})
	}
	l.wanted = append(l.wanted, pastAsk{now, want})
	for len(l.wanted) > 0 && now.Sub(l.wanted[0].at) >= scaleInWindow {
		l.wanted = l.wanted[1:]
	}
	if want > current {
		return min(want, max(4, 2*current))
	}
	most := 0
	for _, w := range l.wanted {
		most = max(most, w.n)
	}
	return min(current, max(most, want))
}

// queueAsks is KEDA's azure-queue scaler: active above activationQueueLength,
// and one replica for each queueLength messages.
func (s *Server) queueAsks(app *core.Resource, props map[string]any, rule appRule) (asks, error) {
	q, err := s.readQueueRule(app, props, rule.custom)
	if err != nil {
		return asks{}, err
	}
	if q.messages <= q.activation {
		return asks{}, nil
	}
	return asks{active: true, want: (q.messages + q.target - 1) / q.target, rule: rule.name}, nil
}

// readRules evaluates every rule that is not http.
func (s *Server) readRules(app *core.Resource, props map[string]any, scale appScale, now time.Time) (all asks, failed []error) {
	for _, rule := range scale.rules {
		var a asks
		var err error
		switch {
		case rule.is("http"):
			continue
		case rule.is("azure-queue"):
			a, err = s.queueAsks(app, props, rule)
		case rule.is("cron"):
			a, err = cronAsks(rule, now)
		case rule.is("tcp"):
			n := s.tcp.connections(app.ID)
			a = asks{active: n > 0, want: (n + rule.concurrency - 1) / rule.concurrency, rule: rule.name}
		case rule.is("azure-blob"):
			a, err = s.blobAsks(app, props, rule)
		case rule.is("cpu"), rule.is("memory"):
			a, err = s.resourceAsks(app, props, rule)
		default:
			err = fmt.Errorf("Nimbus does not evaluate %s rules", strconv.Quote(rule.kind))
		}
		if err != nil {
			failed = append(failed, fmt.Errorf("scale rule '%s': %w", rule.name, err))
			continue
		}
		all = all.or(a)
	}
	return all, failed
}
