package gcp

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Cloud Run services and Cloud Functions, after a --persist restart that
// interrupted a create. The rule is the one restart_interrupted.go records.
//
// The two kinds are NOT the same shape, which is the whole reason they are
// here together. Measured 2026-12-10 against a --persist scratch server:
//
// A Cloud Run service created with `command: ["sleep"], args: ["3600"]`, so
// its readiness probe can never succeed, SIGTERMed with the start in
// flight:
//
//	GET /v2/.../services/svc1
//	  -> reconciling: true, terminalCondition CONDITION_RECONCILING
//	  -> the same 50 seconds later, with its container still running
//
// So Run has a transient state, and `reconciling` is it: the provisioning
// goroutine writes `reconciling: false` with CONDITION_SUCCEEDED or
// CONDITION_FAILED when it is done, so the resource itself records whether
// the deploy finished.
//
// A Cloud Function is different, and worse. `fillFunction` writes
// `state: "ACTIVE"` at the CREATE, before anything is built, and the
// provisioning goroutine writes nothing to the body on success -- it calls
// lros.finish, and operations live in memory. Measured, a function whose
// create was SIGTERMed during the build:
//
//	GET /v2/.../functions/fn1  (right after the create, nothing built)
//	  -> state ACTIVE
//	GET /v2/.../functions/fn1  (after the restart, container exited)
//	  -> state ACTIVE, stateMessages absent
//	GET its url                -> 502
//
// So there is no transient state to be stuck in: it keeps a false SUCCESS,
// and a client is told the function is ready while every call fails. The
// settle therefore needs a third condition, and `nimbusDeployed` is it --
// written by provisionFunction once Start succeeds, which is the
// transient/settled distinction this kind lacks.

// putService stores a Cloud Run service and optionally runs its container.
//
// The container is labelled with the REVISION's resource id, not the
// service's, because that is what a real one carries: run.go starts a
// container per revision, so `nimbus-run-svcbad-...` is labelled
// `.../services/svcbad/revisions/svcbad-00001-942`. The first version of
// this helper labelled it with the SERVICE's id and so could never fail --
// the live measurement is what caught it, with a running container settling
// to CONDITION_FAILED because the lookup missed.
func putService(t *testing.T, f *docker.Fake, store *core.Store, name string, reconciling bool, container string) string {
	t.Helper()
	id := "projects/nimbus-local/locations/us-central1/services/" + name
	rev := id + "/revisions/" + name + "-00001-abc"
	body := `{"name":"` + name + `","reconciling":false,"latestCreatedRevision":"` + rev + `",` +
		`"terminalCondition":{"type":"Ready","state":"CONDITION_SUCCEEDED"}}`
	if reconciling {
		body = `{"name":"` + name + `","reconciling":true,"latestCreatedRevision":"` + rev + `",` +
			`"terminalCondition":{"type":"Ready","state":"CONDITION_RECONCILING"}}`
	}
	store.Put(&core.Resource{
		ID: id, Cloud: "gcp", Type: TypeRunService, Name: name, Body: []byte(body),
	})
	// The revision is a resource of its own, as run.go stores it -- and it
	// has to be, or the adoption's `keep` filter (store.OwnedBy) drops the
	// container before it is ever reported.
	store.Put(&core.Resource{
		ID: rev, Cloud: "gcp", Type: TypeRunRevision, Name: name + "-00001-abc",
		ParentID: id, Body: []byte(`{"name":"` + name + `-00001-abc"}`),
	})
	runFound(t, f, "nimbus-run-"+name+"-deadbeef", rev, "service", container)
	return id
}

// A service whose body names no latest revision falls back to the service's
// own id, which is what a body written before revisions existed carries.
func TestARestartSettlesAServiceWhoseContainerCarriesTheServiceID(t *testing.T) {
	s, f, store := interruptedServer(t)
	id := "projects/nimbus-local/locations/us-central1/services/svcold"
	store.Put(&core.Resource{
		ID: id, Cloud: "gcp", Type: TypeRunService, Name: "svcold",
		Body: []byte(`{"name":"svcold","reconciling":true,` +
			`"terminalCondition":{"type":"Ready","state":"CONDITION_RECONCILING"}}`),
	})
	runFound(t, f, "nimbus-run-svcold-deadbeef", id, "service", "running")

	s.reattach(context.Background())

	if state, recon := conditionState(t, store, id); state != "CONDITION_SUCCEEDED" || recon {
		t.Errorf("a service whose container carries its own id settled to %q (reconciling %v)", state, recon)
	}
}

// putFunction stores a Cloud Function and optionally runs its container.
func putFunction(t *testing.T, f *docker.Fake, store *core.Store, name string, deployed bool, container string) string {
	t.Helper()
	id := "projects/nimbus-local/locations/us-central1/functions/" + name
	body := `{"name":"` + name + `","state":"ACTIVE"}`
	if deployed {
		body = `{"name":"` + name + `","state":"ACTIVE","nimbusDeployed":true}`
	}
	store.Put(&core.Resource{
		ID: id, Cloud: "gcp", Type: TypeFunction, Name: name, Body: []byte(body),
	})
	runFound(t, f, "nimbus-gcf-"+name+"-deadbeef", id, "function", container)
	return id
}

func runFound(t *testing.T, f *docker.Fake, cname, id, role, container string) {
	t.Helper()
	if container == "" {
		return
	}
	port := "80"
	if role == "function" {
		port = "8080"
	}
	if _, err := f.Run(context.Background(), docker.RunOptions{
		Name: cname, Image: "alpine:3.20",
		Ports: map[string]string{"127.0.0.1:9001": port},
		Labels: map[string]string{
			docker.LabelRole: role, docker.LabelResource: id,
			docker.LabelService: "x", docker.LabelFunction: "x",
		},
	}); err != nil {
		t.Fatal(err)
	}
	// Running is TRUE for a restarting container, which is why Status has
	// to be consulted as well.
	f.SetState(cname, container == "running" || container == "restarting", container)
}

func conditionState(t *testing.T, store *core.Store, id string) (string, bool) {
	t.Helper()
	body := storedBody(t, store, id)
	cond, _ := body["terminalCondition"].(map[string]any)
	recon, _ := body["reconciling"].(bool)
	return str(cond["state"]), recon
}

func TestARestartSettlesAReconcilingServiceFromItsContainer(t *testing.T) {
	for _, tc := range []struct {
		name      string
		container string
		want      string
	}{
		{"running", "running", "CONDITION_SUCCEEDED"},
		{"exited", "exited", "CONDITION_FAILED"},
		{"restarting", "restarting", "CONDITION_FAILED"},
		{"none", "", "CONDITION_FAILED"},
	} {
		t.Run("with a "+tc.name+" container", func(t *testing.T) {
			s, f, store := interruptedServer(t)
			id := putService(t, f, store, "svc-"+tc.name, true, tc.container)

			s.reattach(context.Background())

			state, recon := conditionState(t, store, id)
			if state != tc.want {
				t.Errorf("terminalCondition.state = %q, want %q", state, tc.want)
			}
			// reconciling must be cleared whichever way it settled, or the
			// client is still told the deploy is in progress.
			if recon {
				t.Error("reconciling is still true after the settle")
			}
			if tc.want == "CONDITION_FAILED" {
				body := storedBody(t, store, id)
				cond, _ := body["terminalCondition"].(map[string]any)
				if str(cond["message"]) == "" {
					t.Error("a settled failure carries no message")
				}
			}
		})
	}
}

// A service that already finished reconciling is left alone -- including
// one whose container has since gone, which is a service that stopped
// rather than a deploy that failed.
func TestARestartLeavesASettledServiceAlone(t *testing.T) {
	for _, container := range []string{"running", "exited", ""} {
		t.Run("container "+container, func(t *testing.T) {
			s, f, store := interruptedServer(t)
			id := putService(t, f, store, "svc-settled-"+container+"x", false, container)

			s.reattach(context.Background())

			state, recon := conditionState(t, store, id)
			if state != "CONDITION_SUCCEEDED" || recon {
				t.Errorf("a settled service became %q (reconciling %v)", state, recon)
			}
		})
	}
}

// The three-condition guard: ACTIVE, no running container, AND no marker.
func TestARestartSettlesAFunctionOnlyWhenItNeverDeployed(t *testing.T) {
	for _, tc := range []struct {
		name      string
		deployed  bool
		container string
		want      string
	}{
		// Never finished deploying and nothing is up: interrupted.
		{"no marker, no container", false, "", "FAILED"},
		{"no marker, exited container", false, "exited", "FAILED"},
		{"no marker, restarting container", false, "restarting", "FAILED"},
		// A container that is up means the work finished, marker or not --
		// which is also what keeps a function deployed by an older Nimbus
		// untouched.
		{"no marker, running container", false, "running", "ACTIVE"},
		// The marker says the deploy finished. A container that has since
		// stopped is a function that stopped, NOT a deploy that failed:
		// settling it would rewrite history.
		{"marker, no container", true, "", "ACTIVE"},
		{"marker, exited container", true, "exited", "ACTIVE"},
		{"marker, running container", true, "running", "ACTIVE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f, store := interruptedServer(t)
			id := putFunction(t, f, store, "fn-"+str(len(tc.name))+tc.container+boolName(tc.deployed), tc.deployed, tc.container)

			s.reattach(context.Background())

			if got := storedField(t, store, id, "state"); got != tc.want {
				t.Errorf("state = %q, want %q", got, tc.want)
			}
			body := storedBody(t, store, id)
			msgs, _ := body["stateMessages"].([]any)
			if tc.want == "FAILED" && len(msgs) == 0 {
				t.Error("a settled failure records no stateMessages")
			}
			if tc.want == "ACTIVE" && len(msgs) != 0 {
				t.Errorf("an untouched function gained stateMessages: %v", msgs)
			}
		})
	}
}

func boolName(b bool) string {
	if b {
		return "-marked"
	}
	return "-plain"
}

// A function that FAILED before the restart keeps its own failure: the
// settle must not overwrite a recorded reason with its own.
func TestARestartLeavesAFailedFunctionAlone(t *testing.T) {
	s, _, store := interruptedServer(t)
	id := "projects/nimbus-local/locations/us-central1/functions/fnfailed"
	store.Put(&core.Resource{
		ID: id, Cloud: "gcp", Type: TypeFunction, Name: "fnfailed",
		Body: []byte(`{"state":"FAILED","stateMessages":[{"severity":"ERROR","message":"the image could not be built"}]}`),
	})

	s.reattach(context.Background())

	body := storedBody(t, store, id)
	msgs, _ := body["stateMessages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("stateMessages = %v, want the one it already had", msgs)
	}
	m, _ := msgs[0].(map[string]any)
	if str(m["message"]) != "the image could not be built" {
		t.Errorf("the recorded reason was overwritten: %q", str(m["message"]))
	}
}

// Another cloud's function and service are not GCP's to settle.
func TestARestartDoesNotSettleAnotherCloudsFunctionOrService(t *testing.T) {
	s, _, store := interruptedServer(t)
	const fnID = "arn:aws:lambda:us-east-1:000000000000:function:fn1"
	store.Put(&core.Resource{
		ID: fnID, Cloud: "aws", Type: "AWS::Lambda::Function", Name: "fn1",
		Body: []byte(`{"State":"Pending","state":"ACTIVE"}`),
	})

	s.reattach(context.Background())

	if got := storedField(t, store, fnID, "state"); got != "ACTIVE" {
		t.Errorf("AWS's function was settled to %q by GCP's restart", got)
	}
}

// The marker has to be WRITTEN, and no test above can show it: they put it
// in the stored body themselves, so an injection that deleted the write in
// provisionFunction passed every one of them -- the "a test proves the
// function and not the wiring" trap this repo keeps finding.
//
// It cannot be driven end to end either. provisionFunction reaches
// functions.Start, whose readiness probe is a real HTTP GET against the
// published port, and that can never succeed against docker.Fake -- which
// is deliberate, because a Cloud Run service must not report ready before
// anything is listening. So the success path is unreachable in a unit test,
// and the invariant is read off the SOURCE instead, exactly as
// TestTheEKSClusterBodyIsOnlyWrittenThroughSetFields reads saveEKSCluster.
func TestTheDeployedMarkerIsWrittenOnTheSuccessPath(t *testing.T) {
	src, err := os.ReadFile("cloudfunctions.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	// The field is written exactly once in that file, and the write sits
	// after a successful Start rather than anywhere a failure can reach.
	if n := strings.Count(text, "[functionDeployedField] = true"); n != 1 {
		t.Fatalf("cloudfunctions.go writes %s %d times, want exactly 1", functionDeployedField, n)
	}
	idx := strings.Index(text, "[functionDeployedField] = true")
	start := strings.Index(text, "if err := s.functions.Start(ctx, svc); err != nil {")
	if start < 0 {
		t.Fatal("the Start call provisionFunction makes could not be found; this guard needs rewriting")
	}
	if idx < start {
		t.Error("the marker is written BEFORE the Start succeeds, so an interrupted deploy would carry it")
	}
	// And restart_interrupted_run.go is the only reader, which is what
	// keeps the boundary in one place.
	for _, f := range []string{"run.go", "knative.go", "cloudfunctions_proxy.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), functionDeployedField) {
			t.Errorf("%s reads %s; the settle is meant to be its only reader", f, functionDeployedField)
		}
	}
}
