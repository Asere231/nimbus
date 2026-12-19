package vm

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"testing"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// An adopted instance's metadata listener, after a --persist restart.
//
// The address an instance looks for its metadata at is baked into its
// container's environment when the container starts, so it cannot be
// changed afterwards: the only listener that is any use to an adopted
// container is one on the port it was already told about. reattach.go used
// to say that port "would be a different one" and leave metadata
// unreachable -- true only because nothing recorded the port. SSH has
// recorded nimbusSSHPort since Milestone 11; metadata simply never did.
//
// Measured 2026-12-10 with aws-cli 1.40.33 against a scratch server, a
// debian:12 instance with an instance profile. Before the restart the host
// listened on *:51551, the container's
// AWS_EC2_METADATA_SERVICE_ENDPOINT read http://host.docker.internal:51551
// and a request from inside returned the role name. After a --persist
// restart nothing listened on 51551, SSH had been re-served on a NEW port
// (51552), and from inside the container the same request answered
// "Network is unreachable" -- while the instance read `running` and
// nothing said the credential path was dead.

func metadataHandler(id string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "instance "+id)
	})
}

// mdInstance is what a cloud plugin hands Start: the handler is set per
// instance there, exactly as ec2_instance.go does it.
func mdInstance() *Instance {
	return &Instance{
		ResourceID: "i-md", Name: "md", Image: "debian:12",
		Metadata: metadataHandler("i-md"),
	}
}

func metadataEngine(t *testing.T, f *docker.Fake, ports map[string]int) *Engine {
	t.Helper()
	return New(Config{
		NamePrefix:  "nimbus-md",
		KeepRunning: true,
		Metadata: &MetadataConfig{
			Handler: metadataHandler,
			Port:    func(id string) int { return ports[id] },
			Record:  func(id string, port int) { ports[id] = port },
		},
	}, f)
}

func getMetadata(t *testing.T, port int) (int, string) {
	t.Helper()
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/latest/meta-data/instance-id", port))
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	buf := make([]byte, 256)
	n, _ := resp.Body.Read(buf)
	return resp.StatusCode, string(buf[:n])
}

// TestAnAdoptedInstanceServesMetadataOnTheRecordedPort is the whole point:
// the port the container was told about is the port that answers again.
func TestAnAdoptedInstanceServesMetadataOnTheRecordedPort(t *testing.T) {
	f := docker.NewFakeFor(t)
	ports := map[string]int{}
	e := metadataEngine(t, f, ports)
	i := mdInstance()
	if err := e.Start(context.Background(), i); err != nil {
		t.Fatal(err)
	}
	port := i.MetadataPort
	if port == 0 {
		t.Fatal("a started instance has no metadata port")
	}
	if ports["i-md"] != port {
		t.Fatalf("the engine recorded port %d, the listener is on %d", ports["i-md"], port)
	}
	if code, body := getMetadata(t, port); code != 200 {
		t.Fatalf("before the restart: %d %q", code, body)
	}

	// The process goes away; --persist leaves the container running.
	e.Shutdown(context.Background())
	if code, _ := getMetadata(t, port); code != 0 {
		t.Fatal("the old listener is still up")
	}

	fresh := metadataEngine(t, f, ports)
	fresh.Reattach(context.Background(), func(string) bool { return true })

	adopted := fresh.Get("i-md")
	if adopted == nil {
		t.Fatal("the instance was not adopted")
	}
	if adopted.MetadataPort != port {
		t.Errorf("metadata came back on port %d, want the recorded %d", adopted.MetadataPort, port)
	}
	if code, body := getMetadata(t, port); code != 200 || body != "instance i-md" {
		t.Errorf("after the restart, on the recorded port %d: %d %q", port, code, body)
	}
}

// If the recorded port has been taken by something else, the adopted
// instance gets NO listener rather than one somewhere else. A different
// port is no use to a container whose environment names the old one, and
// recording it would claim a credential path that cannot work.
func TestAnAdoptedInstanceWhoseRecordedPortIsTakenGetsNoListener(t *testing.T) {
	f := docker.NewFakeFor(t)
	ports := map[string]int{}
	e := metadataEngine(t, f, ports)
	i := mdInstance()
	if err := e.Start(context.Background(), i); err != nil {
		t.Fatal(err)
	}
	port := i.MetadataPort
	e.Shutdown(context.Background())

	// Somebody else on that port before the restart gets there.
	squatter, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		t.Skipf("could not take port %d back: %v", port, err)
	}
	defer squatter.Close()

	fresh := metadataEngine(t, f, ports)
	fresh.Reattach(context.Background(), func(string) bool { return true })
	adopted := fresh.Get("i-md")
	if adopted == nil {
		t.Fatal("the instance was not adopted")
	}
	if adopted.MetadataPort != 0 {
		t.Errorf("metadata port = %d, want 0: a port the container was never told about is no use",
			adopted.MetadataPort)
	}
	if ports["i-md"] != port {
		t.Errorf("the recorded port moved to %d; nothing is serving it", ports["i-md"])
	}
}

// A fresh start is the opposite case: the container's environment is baked
// AFTER the listener opens, so any free port will do and a fallback is
// right there.
func TestAFreshStartFallsBackToAnotherPortWhenTheRecordedOneIsTaken(t *testing.T) {
	f := docker.NewFakeFor(t)
	ports := map[string]int{}
	e := metadataEngine(t, f, ports)
	i := mdInstance()
	if err := e.Start(context.Background(), i); err != nil {
		t.Fatal(err)
	}
	port := i.MetadataPort
	e.closeMetadata(i)
	squatter, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		t.Skipf("could not take port %d back: %v", port, err)
	}
	defer squatter.Close()

	again := mdInstance()
	if err := e.Start(context.Background(), again); err != nil {
		t.Fatalf("a start whose recorded port is taken failed: %v", err)
	}
	if again.MetadataPort == 0 || again.MetadataPort == port {
		t.Errorf("metadata port = %d, want a fresh one (the old %d is taken)", again.MetadataPort, port)
	}
	if code, _ := getMetadata(t, again.MetadataPort); code != 200 {
		t.Errorf("the fresh listener does not answer on %d", again.MetadataPort)
	}
}
