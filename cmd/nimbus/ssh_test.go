package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// Docker Desktop's parting hint names the CONTAINER, and this command
// exists so that nobody has to think about one.
//
// After an interactive exec it prints "What's next: Try Docker Debug ...
// -> docker debug nimbus-ec2-web-b640338a", which is addressed to
// someone debugging a container and ends a session about an INSTANCE by
// leaking the generated name. Seen on Docker Desktop 29.9.2 on macOS
// while testing `nimbus ssh` by hand -- the interactive form is the one
// part of this command a tool cannot drive, because it allocates a TTY,
// which is why it took a person to notice.
//
// Asserted against the source rather than by running docker: the thing
// worth pinning is that the variable is still SET, and a test that
// needed a daemon would skip itself on every machine without one and
// say nothing -- this repository's "a skipped test passes" trap.
func TestDockerCLIHintsAreSuppressed(t *testing.T) {
	data, err := os.ReadFile("ssh.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)
	if !strings.Contains(src, "DOCKER_CLI_HINTS=false") {
		t.Error("nimbus ssh does not suppress Docker's CLI hints")
	}
	// Appended to the real environment rather than replacing it: docker
	// needs DOCKER_HOST, PATH and the rest to work at all.
	if !strings.Contains(src, "append(os.Environ()") {
		t.Error("the environment is replaced rather than extended, which would break docker")
	}
}

func resourcesServer(t *testing.T, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/resources" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// `nimbus ssh web --print` prints the plain ssh command for an instance,
// from what the instance recorded: its port and its usual user. It runs
// nothing, so it is what a person copies into another tool.
func TestPrintGivesThePlainSSHCommand(t *testing.T) {
	base := resourcesServer(t, `[
	 {"id":"i-0abc","name":"web","body":{"nimbusContainer":"nimbus-ec2-web-1","nimbusSSHPort":52011,"nimbusSSHUser":"ec2-user"}},
	 {"id":"vpc-1","name":"main","body":{}}]`)
	inst, err := findInstance(base, "web")
	if err != nil {
		t.Fatal(err)
	}
	got, err := sshCommandFor(inst)
	if err != nil {
		t.Fatal(err)
	}
	if want := "ssh -i KEY -p 52011 ec2-user@127.0.0.1"; got != want {
		t.Errorf("--print = %q, want %q", got, want)
	}
	if inst.Container != "nimbus-ec2-web-1" {
		t.Errorf("container = %q; the exec path must still find it", inst.Container)
	}
}

// An instance that recorded no port -- started before Nimbus served SSH,
// or by a Nimbus with no host key -- says so rather than printing a
// command that cannot connect.
func TestPrintRefusesAnInstanceWithNoSSH(t *testing.T) {
	base := resourcesServer(t, `[{"id":"i-0abc","name":"web","body":{"nimbusContainer":"c"}}]`)
	inst, err := findInstance(base, "web")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sshCommandFor(inst); err == nil || !strings.Contains(err.Error(), "does not answer SSH") {
		t.Errorf("err = %v, want one saying the instance does not answer SSH", err)
	}
}
