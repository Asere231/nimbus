package azure

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The SERVER really runs both sweeps.
//
// internal/azure/keyvault's own tests call Store.SweepRotation and
// Store.SweepCertificates directly, which proves the functions and not the
// wiring -- this repository's signature trap, named in CLAUDE.md about
// vm.Engine.Reattach, which was written, unit-tested and called by nobody.
// Neither sweep had a wiring test before this one.
//
// THIS IS A SOURCE GUARD, and that is forced rather than preferred. The
// obvious live test -- create a certificate that is due, start the server,
// watch a version appear -- cannot be written, because no certificate a live
// client can create is due the moment it is made: every trigger is inside the
// validity period by the time the certificate exists, and a policy whose
// trigger precedes issuance is refused at create (see
// TestAnUnsatisfiableRenewalPolicyIsRefused -- that refusal exists because
// such a policy renewed six times in four seconds, measured with az 2.90.0).
// There is no clock seam to pass an instant through the ticker, so the live
// test would have to wait out a real day. The invariant is read off the
// source instead, which is what this project already does for
// saveEKSCluster, where no deterministic test could reach the window either.
func TestTheServerRunsBothKeyVaultSweeps(t *testing.T) {
	raw, err := os.ReadFile("keyvault.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)

	body := funcBody(t, src, "rotateKeys")
	for _, call := range []string{"SweepRotation(now)", "SweepCertificates(now)", "SweepExpiry(now)"} {
		if !strings.Contains(body, call) {
			t.Errorf("rotateKeys does not call %s, so the server never runs that sweep:\n%s",
				call, body)
		}
	}

	// And nothing else calls them, so this one function is the whole wiring
	// and there is no second caller to keep in step.
	for _, name := range []string{"SweepRotation", "SweepCertificates", "SweepExpiry"} {
		if got := strings.Count(src, "Store()."+name+"("); got != 1 {
			t.Errorf("keyvault.go calls Store().%s %d times, want exactly 1 (in rotateKeys)",
				name, got)
		}
	}
}

// funcBody returns the source of one top-level function, so a guard reads the
// function it means rather than the whole file.
func funcBody(t *testing.T, src, name string) string {
	t.Helper()
	re := regexp.MustCompile(`(?s)\nfunc \(s \*Server\) ` + name + `\(.*?\n}\n`)
	m := re.FindString(src)
	if m == "" {
		t.Fatalf("could not find func (s *Server) %s in the source", name)
	}
	return m
}
