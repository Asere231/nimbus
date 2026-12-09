package aws

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// UpdateClusterConfig: moving a cluster's authentication mode.
//
// The three modes already existed as constants and already decided
// admission, and the mode was validated only at CREATE -- so a cluster
// could never leave the mode it was born in, and `aws eks
// update-cluster-config` answered a 404. What is built here is the
// transition and its IRREVERSIBILITY.
//
// The shape is read from botocore's own EKS model (2017-11-01, botocore
// 1.38.34): POST /clusters/{name}/update-config takes
// `accessConfig.authenticationMode`; the answer is an Update with id,
// status, type, params, createdAt and errors; the type is
// `AccessConfigUpdate` and the param type is `AuthenticationMode`; and
// UpdateStatus is one of InProgress, Failed, Cancelled, Successful. Those
// are the client's vocabulary, not Nimbus's.

// updateMode sends the call `aws eks update-cluster-config
// --access-config authenticationMode=X` sends.
func updateMode(t *testing.T, s *Server, key, cluster, mode string) (int, map[string]any) {
	t.Helper()
	body := `{"accessConfig":{"authenticationMode":"` + mode + `"}}`
	rec, got := eksAs(t, s, key, http.MethodPost, "/clusters/"+cluster+"/update-config", body)
	return rec.Code, got
}

// The forward moves are the whole feature: CONFIG_MAP ->
// API_AND_CONFIG_MAP -> API, each answering an Update the client can read.
func TestTheAuthenticationModeMovesForward(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"CONFIG_MAP"}`)

	for _, mode := range []string{authModeBoth, authModeAPI} {
		code, got := updateMode(t, s, "nimbus", "c1", mode)
		if code != 200 {
			t.Fatalf("moving to %s: %d %v", mode, code, got)
		}
		up, _ := got["update"].(map[string]any)
		if up == nil {
			t.Fatalf("no update object: %v", got)
		}
		if up["type"] != "AccessConfigUpdate" {
			t.Errorf("type = %v, want AccessConfigUpdate", up["type"])
		}
		// Successful, not InProgress: the mode really has changed by the
		// time this answers, so reporting a pending update would send a
		// client polling for something that already happened.
		if up["status"] != "Successful" {
			t.Errorf("status = %v, want Successful", up["status"])
		}
		if up["id"] == "" || up["id"] == nil {
			t.Error("the update carries no id")
		}
		if up["createdAt"] == nil {
			t.Error("the update carries no createdAt")
		}
		params, _ := up["params"].([]any)
		if len(params) != 1 {
			t.Fatalf("params = %v, want one", up["params"])
		}
		p, _ := params[0].(map[string]any)
		if p["type"] != "AuthenticationMode" || p["value"] != mode {
			t.Errorf("param = %v, want AuthenticationMode/%s", p, mode)
		}
		// And the cluster itself must report the new mode, which is what
		// the webhook and every later read go by.
		_, desc := eksAs(t, s, "nimbus", http.MethodGet, "/clusters/c1", "")
		cl, _ := desc["cluster"].(map[string]any)
		ac, _ := cl["accessConfig"].(map[string]any)
		if ac["authenticationMode"] != mode {
			t.Errorf("the cluster still reports %v", ac["authenticationMode"])
		}
	}
}

// Backwards is REFUSED. Real EKS makes this one-way, and the reason is
// that going back would strip access entries of their effect while the
// ConfigMap that used to grant it may no longer exist -- locking everyone
// out of a running cluster. A silent no-op would be worse: the
// configuration would say one mode and the cluster use another.
func TestTheAuthenticationModeWillNotMoveBackwards(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"API"}`)

	for _, mode := range []string{authModeBoth, authModeConfigMap} {
		code, got := updateMode(t, s, "nimbus", "c1", mode)
		if code != 400 {
			t.Fatalf("moving API -> %s: %d %v, want 400", mode, code, got)
		}
		if !strings.Contains(fmt.Sprint(got["message"]), mode) {
			t.Errorf("the refusal does not name the mode asked for: %v", got["message"])
		}
		// The cluster must be unchanged: a refused update that half
		// applied is worse than either outcome.
		_, desc := eksAs(t, s, "nimbus", http.MethodGet, "/clusters/c1", "")
		cl, _ := desc["cluster"].(map[string]any)
		ac, _ := cl["accessConfig"].(map[string]any)
		if ac["authenticationMode"] != authModeAPI {
			t.Fatalf("a refused update changed the mode to %v", ac["authenticationMode"])
		}
	}
}

// Moving to the mode it is already in is accepted and changes nothing --
// which is what makes a re-apply of unchanged configuration clean rather
// than an error.
func TestMovingToTheSameModeIsAccepted(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"API_AND_CONFIG_MAP"}`)
	if code, got := updateMode(t, s, "nimbus", "c1", authModeBoth); code != 200 {
		t.Fatalf("re-applying the same mode: %d %v", code, got)
	}
}

// A mode nobody recognises is refused with the same message the create
// gives, and an empty accessConfig is refused rather than read as a
// request to change nothing -- the call exists to change something.
func TestUpdateClusterConfigRefusesWhatItCannotAct0n(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"CONFIG_MAP"}`)

	if code, _ := updateMode(t, s, "nimbus", "c1", "SOMETHING_ELSE"); code != 400 {
		t.Errorf("an unknown mode got %d, want 400", code)
	}
	rec, got := eksAs(t, s, "nimbus", http.MethodPost, "/clusters/c1/update-config", `{}`)
	if rec.Code != 400 {
		t.Errorf("an empty update got %d, want 400: %v", rec.Code, got)
	}
	rec, _ = eksAs(t, s, "nimbus", http.MethodPost, "/clusters/nosuch/update-config",
		`{"accessConfig":{"authenticationMode":"API"}}`)
	if rec.Code != 404 {
		t.Errorf("updating a cluster that does not exist got %d, want 404", rec.Code)
	}
}

// The POINT of the transition: the webhook must follow the new mode. A
// CONFIG_MAP cluster whose ConfigMap maps a role admits it; once moved to
// API the same role is refused, because only access entries decide there.
func TestTheWebhookFollowsTheNewMode(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"CONFIG_MAP"}`)
	makeMappedRoles(t, s, "viewer", "admin")
	stubAWSAuth(s, sampleMapRoles, "", "")

	if got := reviewToken(t, s, "c1", eksToken("viewer", time.Now())); !got.Authenticated {
		t.Fatalf("the ConfigMap principal was refused before the move: %s", got.Error)
	}
	// API_AND_CONFIG_MAP must honour BOTH, which is the entire reason the
	// middle state exists: it is how a cluster migrates without an outage.
	if code, got := updateMode(t, s, "nimbus", "c1", authModeBoth); code != 200 {
		t.Fatalf("moving to both: %d %v", code, got)
	}
	if got := reviewToken(t, s, "c1", eksToken("viewer", time.Now())); !got.Authenticated {
		t.Fatalf("API_AND_CONFIG_MAP refused a ConfigMap principal: %s", got.Error)
	}
	// And an access entry works in the same mode.
	makeEntry(t, s, "c1", roleARN("admin"), `,"kubernetesGroups":["entry-group"]`)
	got := reviewToken(t, s, "c1", eksToken("admin", time.Now()))
	if !got.Authenticated || strings.Join(got.User.Groups, ",") != "entry-group" {
		t.Fatalf("an access entry did not decide in both mode: %v %s", got.User.Groups, got.Error)
	}
	// Once in API mode the ConfigMap stops deciding.
	if code, _ := updateMode(t, s, "nimbus", "c1", authModeAPI); code != 200 {
		t.Fatal("moving to API")
	}
	if got := reviewToken(t, s, "c1", eksToken("viewer", time.Now())); got.Authenticated {
		t.Errorf("API mode still admitted a ConfigMap-only principal as %q", got.User.Username)
	}
}

// In API_AND_CONFIG_MAP, a principal named in BOTH gets its access
// entry's mapping. AWS states it verbatim on the migration page
// ("Migrate existing aws-auth ConfigMap entries to access entries",
// docs.aws.amazon.com/eks/latest/userguide/migrating-access-entries.html,
// read 2026-12-09): "Access entries take precedence over `ConfigMap`
// entries for the same IAM principal." Neither grant-k8s-access.html nor
// access-entries.html says it, so this is the only page that settles it.
func TestAnAccessEntryTakesPrecedenceOverTheConfigMap(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"API_AND_CONFIG_MAP"}`)
	makeMappedRoles(t, s, "viewer")
	stubAWSAuth(s, sampleMapRoles, "", "")
	makeEntry(t, s, "c1", roleARN("viewer"),
		`,"username":"from-the-entry","kubernetesGroups":["entry-group"]`)

	got := reviewToken(t, s, "c1", eksToken("viewer", time.Now()))
	if !got.Authenticated {
		t.Fatalf("refused: %s", got.Error)
	}
	if got.User.Username != "from-the-entry" {
		t.Errorf("username = %q, want the entry's", got.User.Username)
	}
	if strings.Join(got.User.Groups, ",") != "entry-group" {
		t.Errorf("groups = %v, want the entry's, not the ConfigMap's", got.User.Groups)
	}
}

// The two prohibitions AWS states verbatim, each as its own case
// (grant-k8s-access.html, read 2026-12-09): "Once the access entry method
// is enabled, it cannot be disabled" rules out leaving API or
// API_AND_CONFIG_MAP for CONFIG_MAP, and "If the ConfigMap method is not
// enabled during cluster creation, it cannot be enabled later" rules out
// API -> API_AND_CONFIG_MAP.
func TestTheTwoProhibitionsAWSStates(t *testing.T) {
	for _, c := range []struct{ from, to string }{
		{authModeBoth, authModeConfigMap}, // the access entry method cannot be disabled
		{authModeAPI, authModeConfigMap},  // likewise
		{authModeAPI, authModeBoth},       // the ConfigMap method cannot be enabled later
	} {
		s := newEKSTestServer(t)
		makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"`+c.from+`"}`)
		if code, got := updateMode(t, s, "nimbus", "c1", c.to); code != 400 {
			t.Errorf("%s -> %s: got %d %v, want 400", c.from, c.to, code, got)
		}
	}
}
