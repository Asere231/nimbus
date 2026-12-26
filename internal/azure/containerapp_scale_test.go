package azure

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/azure/storage"
	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Scaling a container app. Time is given, never waited for: every evaluation
// here is at a moment the test chose.

type scaledApp struct {
	t    *testing.T
	srv  *httptest.Server
	s    *Server
	f    *docker.Fake
	q    *storage.Queue
	conn string
	fqdn string
	now  time.Time
}

// newScaledApp makes an app whose template.scale is scale, nil for none.
func newScaledApp(t *testing.T, scale map[string]any, change func(props map[string]any)) *scaledApp {
	t.Helper()
	srv, f := newAppServer(t)
	f.Answer = true
	s := serverOf(t, srv)
	acct := s.storage.Store().CreateAccount("scacct")
	q, _ := acct.CreateQueue("work", nil)
	a := &scaledApp{t: t, srv: srv, s: s, f: f, q: q}
	a.conn = "DefaultEndpointsProtocol=https;EndpointSuffix=" + s.storageSuffix() + ";AccountName=scacct;AccountKey=" + acct.Keys[0]
	mustPut(t, srv, rgPath("rg"), map[string]any{"location": "eastus"})
	mustPut(t, srv, envPath, map[string]any{"location": "eastus"})
	a.put(scale, change)
	s.waitForProvisions()
	a.now = time.Now()
	if got := str(a.props()["provisioningState"]); got != "Succeeded" {
		t.Fatalf("the app is %s: %v", got, a.props()["error"])
	}
	return a
}

func (a *scaledApp) put(scale map[string]any, change func(props map[string]any)) {
	a.t.Helper()
	body := containerAppBody("nginx:alpine")
	props := body["properties"].(map[string]any)
	if scale != nil {
		props["template"].(map[string]any)["scale"] = scale
	}
	props["configuration"].(map[string]any)["secrets"] = []any{map[string]any{"name": "cs", "value": a.conn}}
	if change != nil {
		change(props)
	}
	mustPut(a.t, a.srv, appPath("web"), body)
	a.fqdn = str(appIngress(a.props())["fqdn"])
}

func (a *scaledApp) props() map[string]any {
	a.t.Helper()
	code, body := do(a.t, a.srv, http.MethodGet, appPath("web"), nil)
	if code != 200 {
		a.t.Fatalf("reading the app: %d %v", code, body)
	}
	return body["properties"].(map[string]any)
}

// after moves the clock on, a second at a time as the server does, and
// returns how many replicas there are then.
func (a *scaledApp) after(d time.Duration) int {
	a.t.Helper()
	for end := a.now.Add(d); a.now.Before(end); {
		a.now = a.now.Add(time.Second)
		a.s.pollScaling(a.now)
		a.s.waitForProvisions()
	}
	return a.replicas()
}

func (a *scaledApp) replicas() int {
	n := 0
	for _, c := range a.f.Containers() {
		if c.Running && c.Labels[docker.LabelRole] == "service" {
			n++
		}
	}
	return n
}

func (a *scaledApp) want(n int, when string, d time.Duration) {
	a.t.Helper()
	if got := a.after(d); got != n {
		a.t.Errorf("%s: %d replicas, want %d", when, got, n)
	}
}

// served counts n requests that ended now.
func (a *scaledApp) served(n int) {
	l := a.s.appLoads.of(appPath("web"))
	for range n {
		l.begin()
		l.end(a.now)
	}
}

func (a *scaledApp) get(path string) (int, string) {
	a.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, a.srv.URL+path, nil)
	req.Host = a.fqdn
	res, err := a.srv.Client().Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func (a *scaledApp) notes() string {
	var b strings.Builder
	for _, e := range a.s.bus.RecentEvents(1000) {
		if e.ResourceType == typeContainerApp {
			fmt.Fprintln(&b, e.Note)
		}
	}
	return b.String()
}

func scaleOf(min, max float64, rules ...any) map[string]any {
	return map[string]any{"minReplicas": min, "maxReplicas": max, "rules": rules}
}

func httpRule(n string) any {
	return map[string]any{"name": "h", "http": map[string]any{"metadata": map[string]any{"concurrentRequests": n}}}
}

func queueScaleRule(length float64) any {
	return map[string]any{"name": "q", "azureQueue": map[string]any{"queueName": "work", "queueLength": length,
		"auth": []any{map[string]any{"triggerParameter": "connection", "secretRef": "cs"}}}}
}

func customRule(typ string, meta map[string]any) any {
	return map[string]any{"name": "c", "custom": map[string]any{"type": typ, "metadata": meta}}
}

// --- what is asked for ---------------------------------------------------------

// "the number of requests in the past 15 seconds divided by 15", over the
// target, rounded up.
func TestHTTPArithmetic(t *testing.T) {
	for _, c := range []struct{ per, requests, want int }{
		{10, 0, 0}, {10, 1, 1}, {10, 150, 1}, {10, 151, 2}, {10, 300, 2}, {2, 301, 11}, {100, 1501, 2},
	} {
		got := httpAsks(appRule{kind: "http", concurrency: c.per}, c.requests)
		if got.want != c.want || got.active != (c.requests > 0) {
			t.Errorf("%d requests, target %d: %+v, want %d", c.requests, c.per, got, c.want)
		}
	}
}

func TestCronRuleIsAWindowInItsOwnZone(t *testing.T) {
	rule := appRule{name: "c", kind: "cron", custom: map[string]any{"metadata": map[string]any{
		"timezone": "Asia/Kolkata", "start": "0 6 * * *", "end": "0 20 * * *", "desiredReplicas": "3"}}}
	for _, c := range []struct {
		utc    string
		active bool
	}{ // Kolkata is UTC+5:30
		{"2026-12-19T00:29:59Z", false}, {"2026-12-19T00:30:00Z", true}, {"2026-12-19T06:00:00Z", true},
		{"2026-12-19T14:29:59Z", true}, {"2026-12-19T14:30:00Z", false}, {"2026-12-19T20:00:00Z", false},
	} {
		at, _ := time.Parse(time.RFC3339, c.utc)
		got, err := cronAsks(rule, at)
		if err != nil || got.active != c.active || c.active != (got.want == 3) {
			t.Errorf("%s: %+v %v, want active %v", c.utc, got, err, c.active)
		}
	}
	for field, bad := range map[string]string{"timezone": "Mars/Olympus", "start": "nonsense", "end": "0 6 * * *", "desiredReplicas": "0"} {
		meta := map[string]any{"timezone": "UTC", "start": "0 6 * * *", "end": "0 20 * * *", "desiredReplicas": "3"}
		meta[field] = bad
		if _, err := cronAsks(appRule{custom: map[string]any{"metadata": meta}}, time.Now()); err == nil {
			t.Errorf("%s = %q was accepted", field, bad)
		}
	}
}

// --- limits ----------------------------------------------------------------------

func TestScaleLimitsThatAreRefused(t *testing.T) {
	srv, _ := newAppServer(t)
	mustPut(t, srv, rgPath("rg"), map[string]any{"location": "eastus"})
	mustPut(t, srv, envPath, map[string]any{"location": "eastus"})
	for name, c := range map[string]struct {
		scale map[string]any
		says  string
	}{
		"min over max":     {scaleOf(3, 1), "more than maxReplicas"},
		"min over default": {map[string]any{"minReplicas": float64(11)}, "more than maxReplicas"},
		"negative":         {scaleOf(-1, 3), "minReplicas is -1"},
		"max zero":         {scaleOf(0, 0), "maxReplicas is 0"},
		"max huge":         {scaleOf(0, 1001), "maxReplicas is 1001"},
		"no interval":      {map[string]any{"pollingInterval": float64(0)}, "pollingInterval"},
		"cooldown":         {map[string]any{"cooldownPeriod": float64(-1)}, "cooldownPeriod"},
		"target text":      {scaleOf(0, 3, httpRule("many")), "concurrentRequests"},
		"target zero":      {scaleOf(0, 3, httpRule("0")), "concurrentRequests"},
		"no type":          {scaleOf(0, 3, map[string]any{"name": "x"}), "has no type"},
	} {
		body := containerAppBody("nginx:alpine")
		body["properties"].(map[string]any)["template"].(map[string]any)["scale"] = c.scale
		code, out := do(t, srv, http.MethodPut, appPath("web"), body)
		if code != 400 || !strings.Contains(fmt.Sprint(out), c.says) {
			t.Errorf("%s: %d %v, want 400 saying %q", name, code, out, c.says)
		}
	}
}

// --- scaling by requests ------------------------------------------------------------

func TestRequestsScaleAnAppOutAndQuietScalesItIn(t *testing.T) {
	a := newScaledApp(t, scaleOf(0, 7, httpRule("2")), nil)
	a.want(1, "at first", 14*time.Second)
	a.served(200) // 200/15/2 = 6.7
	a.want(4, "the first step, max(4, 2)", time.Second)
	a.after(14 * time.Second)
	a.served(200)
	a.want(7, "the second, up to maxReplicas", time.Second)
	a.want(7, "quiet for less than 300 s", 280*time.Second)
	if got := a.after(40 * time.Second); got > 1 {
		t.Errorf("quiet for over 300 s: still %d", got)
	}
	a.want(0, "past the cooldown", 30*time.Second)
	if n := a.notes(); !strings.Contains(n, "Scaled from 1 to 4 replicas: scale rule 'h' asks for 7") {
		t.Errorf("nothing said why:\n%s", n)
	}
}

// With minReplicas 1 the cooldown changes nothing, and a lower want waits for
// the whole window from the LAST time more was wanted.
func TestScaleInWaitsFromTheLastTimeMoreWasWanted(t *testing.T) {
	a := newScaledApp(t, scaleOf(1, 4, httpRule("1")), nil)
	a.after(14 * time.Second)
	a.served(60)
	a.want(4, "60 requests", time.Second)
	a.after(200 * time.Second)
	a.served(60)
	a.want(4, "asked for again", 10*time.Second)
	a.want(4, "300 s after the first but not the second", 285*time.Second)
	a.want(1, "300 s after the second", 30*time.Second)
	a.want(1, "minReplicas", 400*time.Second)
}

// A request being answered is something to run for, however long it takes.
func TestAnOpenRequestKeepsTheApp(t *testing.T) {
	a := newScaledApp(t, scaleOf(0, 3), nil)
	l := a.s.appLoads.of(appPath("web"))
	l.begin()
	a.want(1, "a request open for 10 minutes", 10*time.Minute)
	l.end(a.now)
	a.want(0, "once it has ended", 331*time.Second)
}

func TestTheDefaultsAreHTTPZeroToTen(t *testing.T) {
	if got := readAppScale(map[string]any{}); got.min != 0 || got.max != 10 { // the run stops at 8
		t.Errorf("no scale block reads as %d to %d", got.min, got.max)
	}
	a := newScaledApp(t, nil, nil)
	a.after(14 * time.Second)
	a.served(10*15 + 1)
	a.want(2, "151 requests in 15 s", time.Second)
	a.want(0, "and to none by itself", 331*time.Second)
}

// The app's own cooldown wins over 300.
func TestTheAppsOwnCooldown(t *testing.T) {
	scale := scaleOf(0, 3)
	scale["cooldownPeriod"] = float64(20)
	a := newScaledApp(t, scale, nil)
	a.want(1, "15 s", 15*time.Second)
	a.want(0, "past 20 s", 16*time.Second)
}

func TestNimbusRunsAtMostEight(t *testing.T) {
	a := newScaledApp(t, scaleOf(0, 100, httpRule("1")), nil)
	a.after(14 * time.Second)
	a.served(15 * 50)
	a.want(4, "first step", time.Second)
	a.after(14 * time.Second)
	a.served(15 * 50)
	a.want(8, "the most", time.Second)
	a.want(8, "and no more", 15*time.Second)
	if n := a.notes(); strings.Count(n, "asks for 50 replicas. Nimbus runs at most 8") != 1 || strings.Contains(n, "Scaled from 8") {
		t.Errorf("want the limit said once:\n%s", n)
	}
}

// --- to zero and back ---------------------------------------------------------------

func TestARequestWakesAnAppAtZero(t *testing.T) {
	a := newScaledApp(t, scaleOf(0, 3), nil)
	a.want(0, "idle", 331*time.Second)
	var wg sync.WaitGroup
	codes := make(chan int, 8)
	hold := make(chan struct{})
	a.f.BlockRun = hold
	for range 8 {
		wg.Add(1)
		go func() { defer wg.Done(); code, _ := a.get("/"); codes <- code }()
	}
	l := a.s.appLoads.of(appPath("web"))
	for open := 0; open < 8; time.Sleep(time.Millisecond) { // all of them are waiting
		l.mu.Lock()
		open = l.open
		l.mu.Unlock()
	}
	close(hold)
	wg.Wait()
	close(codes)
	for code := range codes {
		if code != 200 {
			t.Errorf("a request to an app at zero got %d", code)
		}
	}
	if got := a.replicas(); got != 1 {
		t.Errorf("%d replicas after eight requests together, want 1", got)
	}
	if n := strings.Count(a.notes(), "a request came"); n != 1 {
		t.Errorf("woken %d times, want once", n)
	}
	a.now = time.Now()
	a.want(1, "right after", 200*time.Second)
}

func TestAnAppThatCannotBeWokenSaysWhy(t *testing.T) {
	a := newScaledApp(t, scaleOf(0, 3), nil)
	a.after(331 * time.Second)
	a.f.FailRun = fmt.Errorf("no space left on device")
	if code, body := a.get("/"); code != 503 || !strings.Contains(body, "no space left") {
		t.Errorf("%d %s, want 503 with the reason", code, body)
	}
}

// A restart finds an app at zero with no container, and it still answers.
func TestAnAppAtZeroSurvivesARestart(t *testing.T) {
	a := newScaledApp(t, scaleOf(0, 3), nil)
	a.after(331 * time.Second)
	a.s.reattach(context.Background())
	a.s.waitForProvisions()
	if got := a.replicas(); got != 0 {
		t.Fatalf("the restart started %d", got)
	}
	if code, _ := a.get("/"); code != 200 {
		t.Errorf("after a restart the app at zero answers %d", code)
	}
}

// --- queue and cron --------------------------------------------------------------------

func TestAQueueScalesAnAppWithNoIngress(t *testing.T) {
	a := newScaledApp(t, scaleOf(0, 5, queueScaleRule(2)), func(props map[string]any) {
		delete(props["configuration"].(map[string]any), "ingress")
	})
	o, _ := a.f.RunOptionsFor(a.f.Containers()[0].Name)
	if len(o.Ports) != 0 {
		t.Errorf("an app with no ingress published %v", o.Ports)
	}
	a.want(0, "an empty queue", 331*time.Second)
	for range 9 {
		a.q.Put("m", time.Hour, 0)
	}
	a.want(1, "from none it is one first", 30*time.Second)
	a.want(4, "then max(4, 2)", 15*time.Second)
	a.want(5, "then ceil(9/2)", 15*time.Second)
	a.q.Clear()
	a.want(0, "emptied", 331*time.Second)
}

func TestTheRuleThatAsksForMostDecides(t *testing.T) {
	a := newScaledApp(t, scaleOf(0, 8, queueScaleRule(1), httpRule("1")), nil)
	for range 3 {
		a.q.Put("m", time.Hour, 0)
	}
	a.want(3, "three messages, no requests", 30*time.Second)
	a.served(15 * 4)
	a.want(4, "four by requests", 15*time.Second)
}

func TestACronRuleScalesAnApp(t *testing.T) {
	a := newScaledApp(t, scaleOf(0, 5, customRule("cron", map[string]any{"timezone": "UTC",
		"start": "0 6 * * *", "end": "0 8 * * *", "desiredReplicas": "3"})), nil)
	day := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	a.now = day.Add(5*time.Hour + 50*time.Minute)
	a.s.appLoads.of(appPath("web")).restart(a.now)
	a.want(0, "before it starts", 9*time.Minute)
	a.want(3, "soon after six", 3*time.Minute)
	a.now = day.Add(7*time.Hour + 59*time.Minute)
	a.s.pollScaling(a.now)
	a.want(3, "just after eight", 2*time.Minute)
	a.want(0, "five minutes after that", 5*time.Minute)
}

// --- what is not evaluated ----------------------------------------------------------------

func TestARuleNimbusCannotReadKeepsOneReplicaAndSaysSo(t *testing.T) {
	for name, c := range map[string]struct {
		rule any
		says string
	}{
		"service bus": {customRule("azure-servicebus", map[string]any{"queueName": "x"}), `does not evaluate "azure-servicebus" rules`},
		"kafka":       {customRule("kafka", map[string]any{"topic": "x"}), `does not evaluate "kafka" rules`},
		"blob glob":   {customRule("azure-blob", map[string]any{"blobContainerName": "c", "globPattern": "*.csv"}), "does not read globPattern"},
		"no queue": {map[string]any{"name": "q", "azureQueue": map[string]any{"queueName": "other", "queueLength": float64(1),
			"auth": []any{map[string]any{"triggerParameter": "connection", "secretRef": "cs"}}}}, "has no queue 'other'"},
	} {
		t.Run(name, func(t *testing.T) {
			a := newScaledApp(t, scaleOf(0, 3, c.rule), nil)
			a.want(1, "idle for a quarter of an hour", 15*time.Minute)
			if n := a.notes(); strings.Count(n, c.says) != 1 {
				t.Errorf("want %q said once:\n%s", c.says, n)
			}
		})
	}
}

// --- stop and start ---------------------------------------------------------------------------

func TestStopAndStart(t *testing.T) {
	a := newScaledApp(t, scaleOf(2, 3), nil)
	code, out := do(t, a.srv, http.MethodPost, appPath("web")+"/stop", nil)
	if code != 200 || str(out["properties"].(map[string]any)["runningStatus"]) != "Stopped" {
		t.Fatalf("stop: %d %v", code, out)
	}
	if got := a.replicas(); got != 0 {
		t.Errorf("stopped with %d replicas", got)
	}
	if code, body := a.get("/"); code != 403 || !strings.Contains(body, "ContainerAppStopped") {
		t.Errorf("a stopped app answers %d %s", code, body)
	}
	a.want(0, "stopped, and minReplicas is 2", time.Minute)
	a.s.changeReplicas(appPath("web"), 0, 1, "decided before the stop")
	if got := a.replicas(); got != 0 {
		t.Errorf("a decision made before the stop started %d replicas", got)
	}
	a.s.reattach(context.Background())
	a.put(scaleOf(2, 3), nil) // writing it does not start it
	a.s.waitForProvisions()
	if got, st := a.replicas(), str(a.props()["runningStatus"]); got != 0 || st != "Stopped" {
		t.Errorf("after an update: %d replicas, %s", got, st)
	}
	code, out = do(t, a.srv, http.MethodPost, appPath("web")+"/start", nil)
	if code != 200 || str(out["properties"].(map[string]any)["runningStatus"]) != "Running" {
		t.Fatalf("start: %d %v", code, out)
	}
	if got := a.replicas(); got != 2 {
		t.Errorf("started with %d replicas, want 2", got)
	}
	if code, _ := a.get("/"); code != 200 {
		t.Errorf("a started app answers %d", code)
	}
}

// --- a decision is not carried out on an app that has changed -------------------------------------

func TestADecisionAboutAnOlderAppIsDropped(t *testing.T) {
	a := newScaledApp(t, scaleOf(0, 5), nil)
	a.s.changeReplicas(appPath("web"), 3, 5, "made when there were three")
	if got := a.replicas(); got != 1 {
		t.Errorf("%d replicas, want the 1 there was", got)
	}
}

// --- logs of every replica ---------------------------------------------------------------------------

func TestEveryReplicasConsoleReachesTheWorkspace(t *testing.T) {
	a := newScaledApp(t, scaleOf(2, 3), nil)
	cust, _ := putLaw(t, a.s, map[string]any{"location": "eastus"})
	_ = a.s.store.Update(envPath, func(body map[string]any) error {
		body["properties"].(map[string]any)["appLogsConfiguration"] = map[string]any{
			"logAnalyticsConfiguration": map[string]any{"customerId": cust}}
		return nil
	})
	var cs []string
	for _, c := range a.f.Containers() {
		cs = append(cs, c.Name)
	}
	for round := range 3 {
		for i, c := range cs {
			a.f.AppendLog(c, fmt.Sprintf("round%d-%d\n\n", round, i))
			a.s.ingestAppLogs(context.Background(), appPath("web"), "web")
		}
	}
	a.s.appLog.read = nil // a restart
	a.s.ingestAppLogs(context.Background(), appPath("web"), "web")
	got, groups := map[string]int{}, map[string]bool{}
	for _, l := range a.s.logs.all(cust) {
		got[l.Message]++
		groups[l.Fields[containerGroupColumn]] = true
		if l.Revision == "" {
			t.Error("a row with no revision")
		}
	}
	for round := range 3 {
		for i := range cs {
			if line := fmt.Sprintf("round%d-%d", round, i); got[line] != 1 {
				t.Errorf("%s is there %d times, want once", line, got[line])
			}
		}
	}
	if len(groups) != 2 {
		t.Errorf("rows of %d replicas, want 2: %v", len(groups), groups)
	}
}

// --- what a stop leaves --------------------------------------------------------------------------------

func TestAnAppThatFailedIsGoneAfterShutdown(t *testing.T) {
	bus := core.NewBus(100)
	store, _ := core.NewStore(bus, "")
	s := New(Config{PublicURL: "https://localhost:4701", ClusterTimeout: 300 * time.Millisecond}, store, bus)
	f := docker.NewFakeFor(t)
	f.Images["nginx:alpine"] = true
	s.useDocker(f)
	body := containerAppBody("nginx:alpine")
	body["properties"].(map[string]any)["template"].(map[string]any)["scale"] = scaleOf(2, 3)
	raw, _ := json.Marshal(body)
	store.Put(&core.Resource{Cloud: "azure", ID: appPath("web"), Type: typeContainerApp, Name: "web", Body: raw})
	tgt, _ := parseTarget(appPath("web"))
	if err := provisionContainerApp(s, tgt, body); err == nil {
		t.Fatal("it started")
	}
	if len(f.Containers()) == 0 {
		t.Fatal("want the failed app kept for its logs until Nimbus stops")
	}
	s.Shutdown(context.Background())
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("left: %v", left)
	}
}
