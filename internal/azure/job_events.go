package azure

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"log"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Event-driven Container Apps jobs (2026-12-12).
//
// "Container apps and event-driven jobs use KEDA scalers. They both evaluate
// scaling rules on a polling interval", says Microsoft's jobs page, and it
// points at KEDA's ScaledJob for the rest. So this follows KEDA: its
// azure-queue scaler reads how long a queue is, and its ScaledJob
// specification turns that into how many executions to start.
//
// Only azure-queue is evaluated, and only on a queue of this Nimbus. The
// other scalers read services that are not here. A job with one of those, or
// with a queue somewhere else, is stored and never started by it, and the
// activity feed says why: Nimbus calls nothing outside itself.
//
// Which of KEDA's strategies Container Apps uses is not documented. KEDA's
// own default is Nimbus's choice.

// Defaults. The polling interval is in Microsoft's jobs page, queueLength in
// KEDA's azure-queue page, and 0 and 100 are in both KEDA's specification and
// what az 2.90.0 sends.
const (
	defaultPollingInterval = 30
	defaultMinExecutions   = 0
	defaultMaxExecutions   = 100
	defaultQueueLength     = 5
)

// jobScale is what a job's eventTriggerConfig.scale says.
type jobScale struct {
	interval time.Duration
	min, max int
	rules    []map[string]any
}

func readJobScale(props map[string]any) jobScale {
	cfg, _ := props["configuration"].(map[string]any)
	trigger, _ := cfg["eventTriggerConfig"].(map[string]any)
	scale, _ := trigger["scale"].(map[string]any)
	out := jobScale{
		interval: time.Duration(intOr(scale["pollingInterval"], defaultPollingInterval)) * time.Second,
		min:      intOr(scale["minExecutions"], defaultMinExecutions),
		max:      intOr(scale["maxExecutions"], defaultMaxExecutions),
	}
	for _, raw := range toList(scale["rules"]) {
		if rule, _ := raw.(map[string]any); rule != nil {
			out.rules = append(out.rules, rule)
		}
	}
	return out
}

// checkJobScale refuses numbers no poll could use.
func checkJobScale(scale jobScale) *armError {
	switch {
	case scale.interval < time.Second:
		return badJob("pollingInterval is %d, and cannot be less than one second", int(scale.interval/time.Second))
	case scale.min < 0 || scale.max < 0:
		return badJob("minExecutions is %d and maxExecutions %d, and neither can be less than 0", scale.min, scale.max)
	}
	return nil
}

// jobPolls is when each event job was last polled, and what was last said of
// it. In memory: a restart polls every job at once, and counts the executions
// the store says are running, so nothing starts twice.
type jobPolls struct {
	mu   sync.Mutex
	last map[string]time.Time
	said map[string]string
}

// due reports whether a job's interval has passed, and starts the next one.
func (p *jobPolls) due(id string, every time.Duration, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	last, polled := p.last[id]
	// A clock set back must not hold a job up until it has caught up.
	if polled && now.Sub(last) < every && !now.Before(last) {
		return false
	}
	if p.last == nil {
		p.last = map[string]time.Time{}
	}
	p.last[id] = now
	return true
}

// news reports whether this is something else than was last said of a job.
func (p *jobPolls) news(id, reason string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.said[id] == reason {
		return false
	}
	if p.said == nil {
		p.said = map[string]string{}
	}
	p.said[id] = reason
	return true
}

// forget is for a job that was written or deleted.
func (p *jobPolls) forget(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.last, id)
	delete(p.said, id)
}

// runEvents polls every event job at its own interval.
func (s *Server) runEvents(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.pollEvents(time.Now())
		}
	}
}

// pollEvents starts what the jobs that are due ask for.
func (s *Server) pollEvents(now time.Time) {
	for _, job := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeJob) && !r.Deleting }) {
		props, _ := appBody(job)["properties"].(map[string]any)
		if readJobSpec(props).trigger != "Event" {
			continue
		}
		scale := readJobScale(props)
		if !s.jobPolls.due(job.ID, scale.interval, now) {
			continue
		}
		n, err := s.executionsToStart(job, props, scale)
		s.reportEventJob(job, err)
		template, _ := props["template"].(map[string]any)
		for range n {
			if _, err := s.startExecution(job, job.Name+"-"+strings.ToLower(rand.Text()[:7]), template); err != nil {
				log.Printf("nimbus: job %s: %v", job.Name, err)
				break
			}
		}
	}
}

// executionsToStart is KEDA's arithmetic for a ScaledJob, with the default
// strategy and the default way of combining several triggers:
//
//	maxScale = min(maxReplicaCount, ceil(queueLength / target)), of the
//	           longest queue
//	start      maxScale - running
//
// minExecutions are kept running whatever the queue holds, and are not taken
// off: KEDA's page has two kept running and three messages starting three
// more. An error from one rule does not stop another from counting.
func (s *Server) executionsToStart(job *core.Resource, props map[string]any, scale jobScale) (int, error) {
	running := 0
	for _, r := range s.executionsOf(job.ID) {
		if readExecution(r).Properties.Status == executionRunning {
			running++
		}
	}
	var failed error
	longest, want := 0, 0
	if len(scale.rules) == 0 {
		failed = fmt.Errorf("it has no scale rule")
	}
	for _, rule := range scale.rules {
		q, err := s.readQueueRule(job, props, rule)
		if err != nil {
			failed = fmt.Errorf("rule '%s': %w", str(rule["name"]), err)
			continue
		}
		if q.messages > q.activation && q.messages > longest {
			longest, want = q.messages, min((q.messages+q.target-1)/q.target, scale.max)
		}
	}
	floor := min(scale.min, scale.max)
	if running < floor {
		return floor - running, failed
	}
	return max(want-(running-floor), 0), failed
}

// reportEventJob says once why a job's events cannot start it, and once that
// they can again.
func (s *Server) reportEventJob(job *core.Resource, err error) {
	reason := ""
	if err != nil {
		reason = err.Error()
	}
	if !s.jobPolls.news(job.ID, reason) {
		return
	}
	e := core.Event{Kind: "resource", Action: "update", Cloud: "azure",
		ResourceID: job.ID, ResourceType: typeJob, Name: job.Name, Note: "event job: its scale rules are being read"}
	if err != nil {
		e.Status, e.Note = 501, "event job not started by its events: "+reason
	}
	s.bus.Publish(e)
}

// queueRule is one azure-queue rule, read.
type queueRule struct{ messages, target, activation int }

func (s *Server) readQueueRule(job *core.Resource, props, rule map[string]any) (queueRule, error) {
	if typ := str(rule["type"]); !eq(typ, "azure-queue") {
		return queueRule{}, fmt.Errorf("Nimbus evaluates azure-queue rules only, and not '%s'", typ)
	}
	meta, _ := rule["metadata"].(map[string]any)
	q := queueRule{}
	var err error
	if q.target, err = ruleNumber(meta, "queueLength", defaultQueueLength); err != nil {
		return q, err
	}
	if q.activation, err = ruleNumber(meta, "activationQueueLength", 0); err != nil {
		return q, err
	}
	if q.target < 1 {
		return q, fmt.Errorf("queueLength is %d, and has to be at least 1", q.target)
	}
	account, err := s.ruleAccount(job, props, rule, meta)
	if err != nil {
		return q, err
	}
	acct := s.storage.Store().Account(account)
	if acct == nil {
		return q, fmt.Errorf("there is no storage account '%s' here, and Nimbus reads no other", account)
	}
	name := str(meta["queueName"])
	queue := acct.Queue(name)
	if queue == nil {
		return q, fmt.Errorf("the storage account '%s' has no queue '%s'", account, name)
	}
	// KEDA: "all considers both visible and invisible messages, while
	// visibleonly uses Peek to count only visible messages. In visibleonly,
	// if the count of messages is 32 or higher, it falls back to the default".
	q.messages = queue.Len()
	if eq(str(meta["queueLengthStrategy"]), "visibleonly") {
		if n := len(queue.Get(32, 0, true)); n < 32 {
			q.messages = n
		}
	}
	return q, nil
}

// ruleNumber reads a metadata value, which az writes as text and Microsoft's
// own template example as a number.
func ruleNumber(meta map[string]any, key string, def int) (int, error) {
	v, ok := meta[key]
	if text, isText := v.(string); isText {
		n, err := strconv.Atoi(strings.TrimSpace(text))
		if err != nil {
			return 0, fmt.Errorf("%s is '%s', which is not a number", key, text)
		}
		return n, nil
	}
	if !ok {
		return def, nil
	}
	return intOr(v, def), nil
}

// ruleAccount is the storage account a rule may read: the one its connection
// string is for, or with a managed identity the one it names. As in KEDA a
// connection is the trigger parameter "connection", from a secret, or the
// variable of the job's container that connectionFromEnv names.
func (s *Server) ruleAccount(job *core.Resource, props, rule, meta map[string]any) (string, error) {
	if identity := str(rule["identity"]); identity != "" {
		if !hasIdentity(appBody(job), identity) {
			return "", fmt.Errorf("the job does not have the identity '%s'", identity)
		}
		if str(meta["accountName"]) == "" {
			return "", fmt.Errorf("a rule with an identity needs accountName")
		}
		return str(meta["accountName"]), nil
	}
	connection := ""
	for _, raw := range toList(rule["auth"]) {
		auth, _ := raw.(map[string]any)
		if eq(str(auth["triggerParameter"]), "connection") {
			ref := str(auth["secretRef"])
			if connection = s.secretsOf(job.ID)[ref]; connection == "" {
				return "", fmt.Errorf("the secret '%s' has no value here", ref)
			}
		}
	}
	if name := str(meta["connectionFromEnv"]); connection == "" && name != "" {
		template, _ := props["template"].(map[string]any)
		if containers := toList(template["containers"]); len(containers) > 0 {
			c, _ := containers[0].(map[string]any)
			connection = envFrom(c, s.secretsOf(job.ID))[name]
		}
		if connection == "" {
			return "", fmt.Errorf("the container has no variable '%s'", name)
		}
	}
	if connection == "" {
		return "", fmt.Errorf("it has no connection and no identity")
	}
	return s.connectionAccount(connection)
}

// hasIdentity reports whether a resource was given an identity: "system", or
// the id of a user-assigned one.
func hasIdentity(body map[string]any, identity string) bool {
	have, _ := body["identity"].(map[string]any)
	if eq(identity, "system") {
		return strings.Contains(strings.ToLower(str(have["type"])), "systemassigned")
	}
	users, _ := have["userAssignedIdentities"].(map[string]any)
	for id := range users {
		if eq(id, identity) {
			return true
		}
	}
	return false
}

// connectionAccount is the account of a storage connection string, when the
// string points here and its key is the account's.
func (s *Server) connectionAccount(connection string) (string, error) {
	fields := map[string]string{}
	for _, part := range strings.Split(connection, ";") {
		if k, v, ok := strings.Cut(part, "="); ok {
			fields[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
	}
	name := fields["accountname"]
	if name == "" || fields["accountkey"] == "" {
		return "", fmt.Errorf("the connection string needs AccountName and AccountKey")
	}
	host := name + ".queue." + fields["endpointsuffix"]
	if fields["endpointsuffix"] == "" {
		host = name + ".queue.core.windows.net" // what a client takes it to be
	}
	if u, err := url.Parse(fields["queueendpoint"]); err == nil && u.Host != "" {
		host = u.Host
	}
	if !eq(host, name+".queue."+s.storageSuffix()) {
		return "", fmt.Errorf("its queue is at %s, and Nimbus reads only its own", host)
	}
	acct := s.storage.Store().Account(name)
	if acct == nil {
		return "", fmt.Errorf("there is no storage account '%s' here", name)
	}
	given, err := base64.StdEncoding.DecodeString(fields["accountkey"])
	for _, key := range acct.Keys {
		want, _ := base64.StdEncoding.DecodeString(key)
		if err == nil && subtle.ConstantTimeCompare(given, want) == 1 {
			return name, nil
		}
	}
	return "", fmt.Errorf("the key in the connection string is not one of the account '%s'", name)
}
