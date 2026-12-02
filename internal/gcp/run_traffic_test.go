package gcp

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Traffic splitting across Cloud Run revisions.
//
// The weights are WHOLE PERCENTAGES out of 100, so every boundary here
// is exact -- no floating point, and no case sitting on a value like
// 0.30000000000000004. That is the one thing this test can do that the
// Lambda weighted-alias test could not without choosing weights that
// sum exactly in binary.

func TestTrafficDefaultsToAllOnTheLatestRevision(t *testing.T) {
	targets, aerr := trafficTargetsOf(map[string]any{}, "svc-00001-abc")
	if aerr != nil {
		t.Fatalf("a service with no traffic was refused: %v", aerr.Message)
	}
	if len(targets) != 1 || targets[0].Revision != "svc-00001-abc" || targets[0].Percent != 100 {
		t.Fatalf("targets = %+v", targets)
	}
	if !targets[0].Latest {
		t.Error("the default target is not marked LATEST")
	}
}

// A LATEST target resolves to the newest revision, and the STATUS
// reports which one that is -- real Cloud Run does the same, and it is
// how a client sees what is actually serving.
func TestALatestTargetResolvesAndTheStatusNamesTheRevision(t *testing.T) {
	body := map[string]any{"traffic": []any{
		map[string]any{"type": "TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST", "percent": 100},
	}}
	targets, aerr := trafficTargetsOf(body, "svc-00007-zzz")
	if aerr != nil {
		t.Fatal(aerr.Message)
	}
	if targets[0].Revision != "svc-00007-zzz" {
		t.Errorf("LATEST resolved to %q", targets[0].Revision)
	}
	statuses := trafficStatusesOf(targets)
	entry := statuses[0].(map[string]any)
	if entry["revision"] != "svc-00007-zzz" {
		t.Errorf("the status does not name the revision: %v", entry)
	}
	if entry["type"] != "TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST" {
		t.Errorf("the status lost the LATEST type: %v", entry)
	}
}

// Real Cloud Run requires the percentages to sum to 100 and refuses
// anything else. Refused here too: normalising 50/30 to 62/38 would
// route traffic in proportions nobody wrote, and dropping the remainder
// would route some requests nowhere.
func TestTrafficMustSumToOneHundred(t *testing.T) {
	for name, pcts := range map[string][]int{
		"too little": {50, 30},
		"too much":   {90, 20},
		"zero":       {0, 0},
	} {
		var raw []any
		for _, p := range pcts {
			raw = append(raw, map[string]any{
				"type":     "TRAFFIC_TARGET_ALLOCATION_TYPE_REVISION",
				"revision": "r", "percent": p,
			})
		}
		_, aerr := trafficTargetsOf(map[string]any{"traffic": raw}, "latest")
		if aerr == nil {
			t.Errorf("%s: %v was accepted", name, pcts)
			continue
		}
		if !strings.Contains(aerr.Message, "must sum to 100") {
			t.Errorf("%s: the refusal does not say why: %s", name, aerr.Message)
		}
	}
}

// A NEGATIVE percent is refused rather than skipped or clamped. Adding
// one moves the running total backwards, so a later target's slice
// starts below where the previous ended and claims traffic that is not
// its own -- the Lambda weighted-alias finding, one cloud over.
func TestANegativePercentIsRefused(t *testing.T) {
	raw := []any{
		map[string]any{"revision": "a", "percent": -10},
		map[string]any{"revision": "b", "percent": 110},
	}
	_, aerr := trafficTargetsOf(map[string]any{"traffic": raw}, "latest")
	if aerr == nil {
		t.Fatal("a negative percent was accepted")
	}
	if !strings.Contains(aerr.Message, "cannot be negative") {
		t.Errorf("the refusal does not name the problem: %s", aerr.Message)
	}
}

// An allocation type nobody implemented is REFUSED rather than treated
// as LATEST. Defaulting it would send every request to the newest
// revision while the configuration said something else.
func TestAnUnknownAllocationTypeIsRefused(t *testing.T) {
	raw := []any{map[string]any{"type": "TRAFFIC_TARGET_ALLOCATION_TYPE_TAG", "percent": 100}}
	_, aerr := trafficTargetsOf(map[string]any{"traffic": raw}, "latest")
	if aerr == nil {
		t.Fatal("an unknown allocation type was accepted")
	}
	if !strings.Contains(aerr.Message, "TRAFFIC_TARGET_ALLOCATION_TYPE_TAG") {
		t.Errorf("the refusal does not name the type: %s", aerr.Message)
	}
}

// The boundaries, asserted rather than sampled. 90/10 means rolls 0..89
// go one way and 90..99 the other, exactly.
func TestThePickerBoundariesAreExact(t *testing.T) {
	targets := []trafficTarget{
		{Revision: "old", Percent: 90},
		{Revision: "new", Percent: 10},
	}
	for _, c := range []struct {
		roll int
		want string
	}{
		{0, "old"}, {89, "old"}, {90, "new"}, {99, "new"},
	} {
		if got := pickRevision(targets, c.roll); got != c.want {
			t.Errorf("roll %d picked %q, want %q", c.roll, got, c.want)
		}
	}
}

// A ZERO-percent target must be SKIPPED, not accumulated: a zero share
// that claimed the boundary of the one before it would take that
// revision's first request.
func TestAZeroPercentTargetNeverServes(t *testing.T) {
	targets := []trafficTarget{
		{Revision: "none", Percent: 0},
		{Revision: "all", Percent: 100},
	}
	for roll := 0; roll < 100; roll++ {
		if got := pickRevision(targets, roll); got != "all" {
			t.Fatalf("roll %d picked %q, want all", roll, got)
		}
	}
	// And it gets no container, which is what keeps "a redeploy leaves a
	// history" from meaning "everything you ever deployed is running".
	if revs := servingRevisions(targets); len(revs) != 1 || revs[0] != "all" {
		t.Errorf("servingRevisions = %v", revs)
	}
}

// Two targets naming ONE revision is a legal way to write "all of it" --
// a LATEST target and an explicit one for the same revision -- and
// starting two containers for it would be absurd.
func TestServingRevisionsAreDeduplicated(t *testing.T) {
	targets := []trafficTarget{
		{Revision: "svc-1", Percent: 50, Latest: true},
		{Revision: "svc-1", Percent: 50},
	}
	if revs := servingRevisions(targets); len(revs) != 1 {
		t.Errorf("servingRevisions = %v, want one", revs)
	}
}

// --- the wiring ---------------------------------------------------------

// A named revision serves what IT was deployed as, not what the service
// looks like now. Reading the current service instead would make a
// canary run the new image on both sides of the split, which is the one
// thing a canary exists to avoid.
//
// Asserted through the stored revision rather than through a running
// container, because the `run` engine's readiness probe is a real HTTP
// GET and cannot succeed against the Docker Fake.
func TestARevisionKeepsTheImageItWasDeployedWith(t *testing.T) {
	s := newTestServer(t)
	create := `{"template":{"containers":[{"image":"nginx:1.25"}]}}`
	must(t, s, http.MethodPost,
		"/v2/projects/nimbus-local/locations/us-central1/services?serviceId=web", create)

	first := must(t, s, http.MethodGet,
		"/v2/projects/nimbus-local/locations/us-central1/services/web", "")
	rev1 := lastSegment(str(first["latestCreatedRevision"]))

	// Redeploy with a different image.
	must(t, s, http.MethodPatch,
		"/v2/projects/nimbus-local/locations/us-central1/services/web",
		`{"template":{"containers":[{"image":"nginx:1.27"}]}}`)

	body, aerr := s.loadRevisionBody("us-central1", "web", rev1)
	if aerr != nil {
		t.Fatalf("the first revision is gone: %v", aerr.Message)
	}
	// Read through the SERVICE-shaped helpers, which is the shape
	// loadRevisionBody exists to restore: a revision stores the
	// template's fields one level up, so an unwrapped body yields an
	// empty image and docker is asked for an image named "".
	if got := firstImage(body); got != "nginx:1.25" {
		t.Errorf("revision %s reports image %q, want nginx:1.25", rev1, got)
	}
}

// The statuses on the SERVICE are derived from its traffic, so a split a
// client wrote is reported back resolved. A status that always said
// "100% latest" would contradict a split the same document asked for.
func TestAServiceReportsItsSplitBack(t *testing.T) {
	s := newTestServer(t)
	must(t, s, http.MethodPost,
		"/v2/projects/nimbus-local/locations/us-central1/services?serviceId=web",
		`{"template":{"containers":[{"image":"nginx:1.25"}]}}`)
	first := must(t, s, http.MethodGet,
		"/v2/projects/nimbus-local/locations/us-central1/services/web", "")
	rev1 := lastSegment(str(first["latestCreatedRevision"]))

	doc := must(t, s, http.MethodPatch,
		"/v2/projects/nimbus-local/locations/us-central1/services/web",
		`{"template":{"containers":[{"image":"nginx:1.27"}]},"traffic":[`+
			`{"type":"TRAFFIC_TARGET_ALLOCATION_TYPE_REVISION","revision":"`+rev1+`","percent":90},`+
			`{"type":"TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST","percent":10}]}`)
	_ = doc

	svc := must(t, s, http.MethodGet,
		"/v2/projects/nimbus-local/locations/us-central1/services/web", "")
	statuses, _ := svc["trafficStatuses"].([]any)
	if len(statuses) != 2 {
		t.Fatalf("trafficStatuses = %v", svc["trafficStatuses"])
	}
	var ninety, ten map[string]any
	for _, raw := range statuses {
		e := raw.(map[string]any)
		switch e["percent"] {
		case 90.0:
			ninety = e
		case 10.0:
			ten = e
		}
	}
	if ninety == nil || ninety["revision"] != rev1 {
		t.Errorf("the 90%% share does not name the old revision: %v", ninety)
	}
	if ten == nil || ten["revision"] == rev1 || ten["revision"] == "" {
		t.Errorf("the 10%% share did not resolve to the new revision: %v", ten)
	}
}

// An illegible split is refused by the WRITE, before anything is
// stored. Leaving it to the provisioning goroutine accepted it with a
// 200 and failed inside the operation, where a client reading the
// response it was already waiting on learned nothing -- the same rule
// `resourceGroup()` at subscription scope needed. Found by a CI step
// that expected the 400 real Cloud Run sends.
func TestAnIllegibleSplitIsRefusedByTheWrite(t *testing.T) {
	s := newTestServer(t)
	base := "/v2/projects/nimbus-local/locations/us-central1/services"
	tmpl := `"template":{"containers":[{"image":"nginx:1.25"}]}`

	// On the CREATE, where the revision being named does not exist yet.
	rec, _ := call(t, s, http.MethodPost, base+"?serviceId=bad",
		`{`+tmpl+`,"traffic":[{"type":"TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST","percent":50}]}`)
	if rec.Code != 400 {
		t.Fatalf("a create with a 50%% split gave %d, want 400: %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "must sum to 100") {
		t.Errorf("the refusal does not say why:\n%s", rec.Body)
	}
	// And nothing was stored, which is what "before anything is stored"
	// means: a half-written service with an illegible split would be
	// unreadable afterwards.
	if rec2, _ := call(t, s, http.MethodGet, base+"/bad", ""); rec2.Code != 404 {
		t.Errorf("a refused create left a service behind: %d", rec2.Code)
	}

	// And on the PATCH, which is where a canary is actually written.
	must(t, s, http.MethodPost, base+"?serviceId=web", `{`+tmpl+`}`)
	rec, _ = call(t, s, http.MethodPatch, base+"/web",
		`{"traffic":[{"revision":"web-00001-abc","percent":150}]}`)
	if rec.Code != 400 {
		t.Errorf("a patch with a 150%% split gave %d, want 400: %s", rec.Code, rec.Body)
	}
}

// A fresh write reports RECONCILING, not success. It used to say
// CONDITION_SUCCEEDED before anything was running -- harmless for
// Terraform, which polls the operation, and not harmless for anything
// reading the resource. Found by being misled by it: a measurement of
// traffic splitting polled this field after a PATCH, read the PREVIOUS
// deploy's success, and reported one container where two were coming up.
func TestAFreshWriteReportsReconciling(t *testing.T) {
	s := newTestServer(t)

	// The state has to be HELD STILL, not caught in passing.
	//
	// This package's default Fake is `Unavailable`, deliberately, so that
	// no unit test can start a real container -- which means the
	// provisioning goroutine does not merely finish quickly, it FAILS
	// almost instantly and writes CONDITION_FAILED. Whether the GET below
	// saw RECONCILING or that was therefore a question about the
	// scheduler: it passed on every local run and failed on the Windows CI
	// runner, reporting `docker is not available: fake daemon is stopped`
	// as the condition -- which reads as a Docker problem and is a test
	// problem. Exactly the trap CLAUDE.md records twice, for the AKS
	// credentials test and for the VM one: a test that asserts a state
	// must PUT the system in that state.
	//
	// So: a Fake that IS available, with Run blocked. The goroutine sits
	// inside Run and the service stays reconciling for as long as the test
	// needs, which is what makes the assertion about fillService rather
	// than about timing.
	//
	// The channel is deliberately never closed. Releasing it would send
	// the goroutine on to the readiness probe, which is a real HTTP GET
	// against a port nothing is listening on, so it would wait out
	// StartTimeout -- the three-minute mistake CLAUDE.md records about the
	// sidecar tests. A goroutine parked on a channel costs nothing and
	// goes when the process does.
	f := docker.NewFake()
	f.BlockRun = make(chan struct{})
	s.UseDocker(f)

	base := "/v2/projects/nimbus-local/locations/us-central1/services"
	must(t, s, http.MethodPost, base+"?serviceId=web",
		`{"template":{"containers":[{"image":"nginx:1.25"}]}}`)

	doc := must(t, s, http.MethodGet, base+"/web", "")
	cond, _ := doc["terminalCondition"].(map[string]any)
	if cond == nil || cond["state"] != "CONDITION_RECONCILING" {
		t.Errorf("a fresh service reports %v", doc["terminalCondition"])
	}
	if doc["reconciling"] != true {
		t.Errorf("reconciling = %v, want true", doc["reconciling"])
	}
}

// The `nimbus.service` LABEL must carry the SERVICE's name, not the
// revision's. It is how everything finds a service's containers -- the
// Log Analytics tailer, the group sweep, a CI step reading its logs --
// and `docker.Name` already hashes the ResourceID into the container
// name, so two revisions get two containers without this field
// differing.
//
// Nothing pinned it, and putting the revision in `Service.Name` broke a
// CI step that had nothing to do with traffic splitting: the filter
// matched no container and `docker logs ""` reported "invalid container
// name or ID: value is empty".
func TestEveryRevisionsContainerIsLabelledWithTheServiceName(t *testing.T) {
	s := newTestServer(t)
	f := docker.NewFake()
	// A service cannot reach ready against the Fake -- the readiness
	// probe is a real HTTP GET -- so the start is expected to give up.
	// What is asserted is what docker was ASKED for.
	s.UseDocker(f)

	base := "/v2/projects/nimbus-local/locations/us-central1/services"
	must(t, s, http.MethodPost, base+"?serviceId=echo",
		`{"template":{"containers":[{"image":"nginx:1.25"}]}}`)

	// Through the LOCKED accessors, not `f.Runs` directly: the start
	// happens in a background goroutine, and reading that slice while it
	// appends is the data race `-race` catches.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, c := range f.Containers() {
			opts, ok := f.LastRunOptionsFor(c.Name)
			if !ok || opts.Labels[docker.LabelRole] != "service" {
				continue
			}
			if got := opts.Labels[docker.LabelService]; got != "echo" {
				t.Fatalf("container %s is labelled nimbus.service=%q, want echo",
					c.Name, got)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no service container was started")
}
