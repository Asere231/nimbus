package azure

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/azure/storage"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Event-driven jobs. The rule is the shape az 2.90.0 sends for Microsoft's
// own example, whose connection string is in a secret.

type eventJob struct {
	t    *testing.T
	srv  *httptest.Server
	s    *Server
	f    *docker.Fake
	q    *storage.Queue
	conn string
	now  time.Time
}

// newEventJob makes a job on a queue q1. change may alter its scale, its
// rule and the whole body, before it is written.
func newEventJob(t *testing.T, change func(e *eventJob, scale, rule, body map[string]any)) *eventJob {
	t.Helper()
	srv, s, f := newJobServer(t, nil)
	acct := s.storage.Store().CreateAccount("evacct")
	q, _ := acct.CreateQueue("q1", nil)
	e := &eventJob{t: t, srv: srv, s: s, f: f, q: q, now: time.Now()}
	e.conn = "DefaultEndpointsProtocol=https;EndpointSuffix=" + s.storageSuffix() + ";AccountName=evacct;AccountKey=" + acct.Keys[1]
	e.write(change)
	return e
}

func (e *eventJob) write(change func(e *eventJob, scale, rule, body map[string]any)) {
	e.t.Helper()
	rule := map[string]any{"name": "queue", "type": "azure-queue",
		"metadata": map[string]any{"accountName": "evacct", "queueName": "q1", "queueLength": "1"},
		"auth":     []any{map[string]any{"triggerParameter": "connection", "secretRef": "cs"}}}
	scale := map[string]any{"rules": []any{rule}}
	body := jobBody(func(cfg, tmpl map[string]any) {
		delete(cfg, "manualTriggerConfig")
		cfg["triggerType"] = "Event"
		cfg["eventTriggerConfig"] = map[string]any{"scale": scale}
		cfg["secrets"] = []any{map[string]any{"name": "cs", "value": e.conn}}
	})
	if change != nil {
		change(e, scale, rule, body)
	}
	mustPut(e.t, e.srv, jobID, body)
}

func (e *eventJob) send(n int) {
	for range n {
		e.q.Put("m", time.Hour, 0)
	}
}

// poll is one poll, the given time after the last.
func (e *eventJob) poll(after time.Duration) {
	e.now = e.now.Add(after)
	e.s.pollEvents(e.now)
}

func (e *eventJob) count() int { return len(e.s.executionsOf(jobID)) }

func (e *eventJob) notes() (notes []string) {
	for _, ev := range e.s.bus.RecentEvents(500) {
		if strings.HasPrefix(ev.Note, "event job") {
			notes = append(notes, ev.Note)
		}
	}
	return notes
}

func TestAMessageStartsAnEventJob(t *testing.T) {
	e := newEventJob(t, nil)
	e.poll(0)
	if e.count() != 0 {
		t.Fatal("an empty queue started it")
	}
	e.send(1)
	e.poll(29 * time.Second)
	if e.count() != 0 {
		t.Error("it was polled before its 30 seconds had passed")
	}
	e.poll(2 * time.Second)
	if e.count() != 1 {
		t.Fatalf("%d executions after a message", e.count())
	}
	// The message is still there, being worked on: no second one.
	e.q.Get(1, time.Minute, false)
	e.poll(30 * time.Second)
	if e.count() != 1 {
		t.Errorf("%d executions for one message", e.count())
	}
}

// KEDA's ScaledJob page, its table and its text.
func TestHowManyExecutionsStart(t *testing.T) {
	for _, c := range []struct {
		name                    string
		messages, target        int
		min, max, running, want int
	}{
		{"ten, at most three", 10, 1, 0, 3, 0, 3},
		{"two to an execution", 10, 2, 0, 3, 0, 3},
		{"one is running", 10, 1, 0, 3, 1, 2},
		{"each its own", 10, 1, 0, 100, 0, 10},
		{"rounded up", 4, 5, 0, 3, 0, 1},
		{"rounded up again", 6, 5, 0, 3, 0, 2},
		{"all running", 3, 1, 0, 100, 3, 0},
		{"more running than wanted", 1, 1, 0, 100, 3, 0},
		{"the minimum, with nothing to do", 0, 1, 2, 100, 0, 2},
		{"the minimum is missing one", 0, 1, 2, 100, 1, 1},
		{"the minimum is there, three more", 3, 1, 2, 100, 2, 3},
		{"the minimum comes first", 3, 1, 2, 100, 0, 2},
		{"a minimum over the maximum", 0, 1, 5, 2, 0, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEventJob(t, func(_ *eventJob, scale, rule, _ map[string]any) {
				scale["minExecutions"], scale["maxExecutions"] = c.min, c.max
				rule["metadata"].(map[string]any)["queueLength"] = c.target // a number, as in the ARM example
			})
			for range c.running {
				startJob(t, e.srv, nil)
			}
			e.send(c.messages)
			e.poll(0)
			if got := e.count() - c.running; got != c.want {
				t.Errorf("%d started, want %d", got, c.want)
			}
		})
	}
}

// Executions that have ended are history, not work under way.
func TestEndedExecutionsDoNotHoldBackNewOnes(t *testing.T) {
	e := newEventJob(t, func(_ *eventJob, scale, _, _ map[string]any) { scale["maxExecutions"] = 1 })
	ends(e.f, 0)
	e.send(1)
	e.poll(0)
	e.s.waitForJobs()
	e.poll(time.Minute)
	if e.count() != 2 {
		t.Errorf("%d executions, want a second one once the first had ended", e.count())
	}
}

// What starts a job is its trigger type; a rule left behind says nothing.
func TestARuleDoesNotMakeAManualJobAnEventJob(t *testing.T) {
	e := newEventJob(t, func(_ *eventJob, _, _, body map[string]any) {
		body["properties"].(map[string]any)["configuration"].(map[string]any)["triggerType"] = "Manual"
	})
	e.send(1)
	e.poll(0)
	if e.count() != 0 || len(e.notes()) != 0 {
		t.Errorf("%d executions, notes %q", e.count(), e.notes())
	}
}

func TestAnEventJobsDefaults(t *testing.T) {
	e := newEventJob(t, func(_ *eventJob, _, rule, _ map[string]any) {
		delete(rule["metadata"].(map[string]any), "queueLength")
	})
	scale := readJobScale(jobPropsOf(t, e.s))
	if scale.interval != 30*time.Second || scale.min != 0 || scale.max != 100 {
		t.Errorf("%+v", scale)
	}
	e.send(6)
	e.poll(0)
	if e.count() != 2 { // five to an execution
		t.Errorf("%d executions for six messages", e.count())
	}
}

func jobPropsOf(t *testing.T, s *Server) map[string]any {
	t.Helper()
	r, err := s.store.Get(jobID)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := appBody(r)["properties"].(map[string]any)
	return p
}

func TestWhichMessagesCount(t *testing.T) {
	for _, c := range []struct {
		name, key  string
		value      any
		hidden, in int
		want       int
	}{
		{"hidden ones do", "queueLengthStrategy", "all", 2, 3, 3},
		{"hidden ones do not, when asked", "queueLengthStrategy", "visibleonly", 2, 3, 1},
		{"from 32 on they do again", "queueLengthStrategy", "visibleonly", 2, 34, 34},
		{"not up to the activation length", "activationQueueLength", "3", 0, 3, 0},
		{"all of them past it", "activationQueueLength", "3", 0, 4, 4},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEventJob(t, func(_ *eventJob, _, rule, _ map[string]any) {
				rule["metadata"].(map[string]any)[c.key] = c.value
			})
			e.send(c.in)
			if c.hidden > 0 {
				e.q.Get(c.hidden, time.Hour, false)
			}
			e.poll(0)
			if e.count() != c.want {
				t.Errorf("%d started, want %d", e.count(), c.want)
			}
		})
	}
}

// Every way to say which account, and every way it can be wrong. A wrong one
// starts nothing, and the feed says why, once.
func TestWhatAQueueRuleMayRead(t *testing.T) {
	identity := "/subscriptions/x/resourceGroups/y/providers/Microsoft.ManagedIdentity/userAssignedIdentities/me"
	secret := func(e *eventJob, body map[string]any, v string) {
		cfg := body["properties"].(map[string]any)["configuration"].(map[string]any)
		cfg["secrets"] = []any{map[string]any{"name": "cs", "value": v}}
	}
	meta := func(rule map[string]any) map[string]any { return rule["metadata"].(map[string]any) }
	for name, c := range map[string]struct {
		change func(e *eventJob, scale, rule, body map[string]any)
		says   string // "" for one that works
	}{
		"endpoints in the string": {func(e *eventJob, _, _, body map[string]any) {
			secret(e, body, e.conn+";QueueEndpoint=https://evacct.queue."+e.s.storageSuffix()+"/")
		}, ""},
		"a variable of the container": {func(e *eventJob, _, rule, body map[string]any) {
			delete(rule, "auth")
			meta(rule)["connectionFromEnv"] = "CS"
			c := body["properties"].(map[string]any)["template"].(map[string]any)["containers"].([]any)[0].(map[string]any)
			c["env"] = []any{map[string]any{"name": "CS", "secretRef": "cs"}}
		}, ""},
		"the system's identity": {func(_ *eventJob, _, rule, body map[string]any) {
			delete(rule, "auth")
			rule["identity"] = "system"
			body["identity"] = map[string]any{"type": "SystemAssigned"}
		}, ""},
		"a user's identity": {func(_ *eventJob, _, rule, body map[string]any) {
			delete(rule, "auth")
			rule["identity"] = strings.ToUpper(identity)
			body["identity"] = map[string]any{"type": "UserAssigned", "userAssignedIdentities": map[string]any{identity: map[string]any{}}}
		}, ""},
		"an identity it was not given": {func(_ *eventJob, _, rule, _ map[string]any) { rule["identity"] = identity }, "does not have the identity"},
		"no way in":                    {func(_ *eventJob, _, rule, _ map[string]any) { delete(rule, "auth") }, "no connection and no identity"},
		"a wrong key": {func(e *eventJob, _, _, body map[string]any) {
			secret(e, body, strings.Replace(e.conn, "AccountKey=", "AccountKey=AAAA", 1))
		}, "key in the connection string"},
		"real Azure": {func(e *eventJob, _, _, body map[string]any) {
			secret(e, body, strings.Replace(e.conn, e.s.storageSuffix(), "core.windows.net", 1))
		}, "evacct.queue.core.windows.net"},
		"no suffix, which is real Azure": {func(e *eventJob, _, _, body map[string]any) {
			secret(e, body, strings.Replace(e.conn, "EndpointSuffix="+e.s.storageSuffix()+";", "", 1))
		}, "evacct.queue.core.windows.net"},
		"another endpoint": {func(e *eventJob, _, _, body map[string]any) {
			secret(e, body, e.conn+";QueueEndpoint=https://elsewhere.example/")
		}, "elsewhere.example"},
		"no such account": {func(e *eventJob, _, _, body map[string]any) {
			secret(e, body, strings.Replace(e.conn, "AccountName=evacct", "AccountName=other", 1))
		}, "no storage account 'other'"},
		"no such queue":  {func(_ *eventJob, _, rule, _ map[string]any) { meta(rule)["queueName"] = "q2" }, "no queue 'q2'"},
		"another scaler": {func(_ *eventJob, _, rule, _ map[string]any) { rule["type"] = "azure-servicebus" }, "azure-servicebus"},
		"not a number":   {func(_ *eventJob, _, rule, _ map[string]any) { meta(rule)["queueLength"] = "lots" }, "not a number"},
		"a length of 0":  {func(_ *eventJob, _, rule, _ map[string]any) { meta(rule)["queueLength"] = "0" }, "at least 1"},
		"no rule":        {func(_ *eventJob, scale, _, _ map[string]any) { scale["rules"] = []any{} }, "no scale rule"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEventJob(t, c.change)
			e.send(1)
			e.poll(0)
			e.poll(time.Minute)
			notes := e.notes()
			if c.says == "" {
				if e.count() != 1 {
					t.Errorf("%d executions; %v", e.count(), notes)
				}
				return
			}
			if e.count() != 0 {
				t.Errorf("%d executions", e.count())
			}
			if len(notes) != 1 || !strings.Contains(notes[0], c.says) {
				t.Errorf("the feed has %q, want %q once", notes, c.says)
			}
		})
	}
}

// One rule that cannot be read does not stop the others.
func TestTheLongestQueueDecides(t *testing.T) {
	for _, longestFirst := range []bool{false, true} {
		e := newEventJob(t, func(e *eventJob, scale, rule, _ map[string]any) {
			e.s.storage.Store().Account("evacct").CreateQueue("q2", nil)
			second := map[string]any{"name": "two", "type": "azure-queue", "auth": rule["auth"],
				"metadata": map[string]any{"queueName": "q2", "queueLength": "4"}}
			other := map[string]any{"name": "sb", "type": "azure-servicebus"}
			scale["rules"] = []any{other, rule, second}
			if longestFirst {
				scale["rules"] = []any{second, rule, other}
			}
		})
		e.send(3)
		for range 8 {
			e.s.storage.Store().Account("evacct").Queue("q2").Put("m", time.Hour, 0)
		}
		e.poll(0)
		if e.count() != 2 { // eight, four to an execution
			t.Errorf("%d started, longest first %v", e.count(), longestFirst)
		}
	}
}

// A job written again is read again at once, and what was wrong with it is
// said again if it still is.
func TestAnEventJobWrittenAgainIsPolledAtOnce(t *testing.T) {
	e := newEventJob(t, func(_ *eventJob, _, rule, _ map[string]any) { rule["type"] = "kafka" })
	e.send(1)
	e.poll(0)
	e.write(nil)
	e.poll(time.Second)
	if e.count() != 1 {
		t.Errorf("%d executions after the rule was put right", e.count())
	}
}

// What is running is counted from the store, so a Nimbus that starts again
// does not start a second execution for the same message.
func TestARestartDoesNotStartAnEventJobTwice(t *testing.T) {
	e := newEventJob(t, nil)
	e.send(2)
	e.poll(0)
	e.s.jobPolls = jobPolls{} // all a restart loses
	e.poll(time.Second)
	if e.count() != 2 {
		t.Errorf("%d executions for two messages", e.count())
	}
}

func TestABadScaleIsRefused(t *testing.T) {
	e := newEventJob(t, nil)
	for _, key := range []string{"pollingInterval", "minExecutions", "maxExecutions"} {
		body := jobBody(func(cfg, _ map[string]any) {
			cfg["triggerType"] = "Event"
			cfg["eventTriggerConfig"] = map[string]any{"scale": map[string]any{key: -1}}
		})
		if code, out := do(t, e.srv, "PUT", jobID, body); code != 400 || !strings.Contains(string(mustJSON(out)), key) {
			t.Errorf("%s -1: %d %v", key, code, out)
		}
	}
}

// The loop itself, as Start runs it.
func TestEventJobsArePolledByTheServer(t *testing.T) {
	e := newEventJob(t, nil)
	e.send(1)
	stop := e.s.Start()
	defer stop()
	for end := time.Now().Add(10 * time.Second); e.count() == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("nothing polled it")
		}
	}
}
