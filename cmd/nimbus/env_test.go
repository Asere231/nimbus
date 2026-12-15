package main

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/azure/storage"
)

// `eval "$(nimbus env azure --storage-account NAME)"` must set the whole
// connection string, which until 2026-12-15 it did not.
//
// The string contains SEMICOLONS and was printed bare, so a POSIX shell
// read each one as the end of a command. Measured on 2026-12-15 against a
// scratch server: AZURE_STORAGE_CONNECTION_STRING came out holding only
// "DefaultEndpointsProtocol=https", while AccountName, AccountKey and the
// three endpoints were set as shell variables of their own -- so every
// `az storage container create` afterwards failed to authenticate, with
// nothing anywhere naming the quoting. An ACCOUNT KEY landing in a
// variable nobody expects it in is the sharper half.
//
// This drives a real shell rather than asserting on the printed text,
// because the printed text is exactly what looked correct: the bug is in
// what the shell does with it.
func TestTheConnectionStringSurvivesTheShell(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh on this machine")
	}
	want := storage.ConnectionString("stnimbus", "a+b/c==", "storage.nimbus.localhost:4701")
	if !strings.Contains(want, ";") {
		t.Fatalf("the connection string has no semicolon, so this asserts nothing: %q", want)
	}
	// Through envScript, not shellQuote: a teeth-check found that calling
	// shellQuote directly proved the function and not the WIRING, so the
	// quoting could be dropped from printEnv's own loop with this test
	// still green -- this repo's "unit-tested and called by nobody" trap.
	script := envScript([][2]string{{"AZURE_STORAGE_CONNECTION_STRING", want}}, "linux")
	out, err := exec.Command(sh, "-c", script+`printf '%s' "$AZURE_STORAGE_CONNECTION_STRING"`).Output()
	if err != nil {
		t.Fatalf("the shell refused the script %q: %v", script, err)
	}
	if string(out) != want {
		t.Errorf("the shell set\n  %q\nwant\n  %q", out, want)
	}
}

// A value holding a single quote still survives, which is the only case
// POSIX single quoting cannot handle naively. No value printed today holds
// one; the next one might.
func TestShellQuoteSurvivesASingleQuote(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh on this machine")
	}
	for _, v := range []string{`it's`, `'`, `a'b'c`, `$HOME`, "back`tick`"} {
		out, err := exec.Command(sh, "-c",
			envScript([][2]string{{"V", v}}, "linux")+`printf '%s' "$V"`).Output()
		if err != nil {
			t.Fatalf("%q: %v", v, err)
		}
		if string(out) != v {
			t.Errorf("%q came back as %q", v, out)
		}
	}
}
