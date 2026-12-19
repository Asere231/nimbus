package vm

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/sshd"
	"github.com/Asere231/nimbus/internal/sshd/sshdtest"
)

// sshFixture is an engine serving SSH, with a key it authorizes for
// "ec2-user" on every instance and a record of the ports it was told.
type sshFixture struct {
	e    *Engine
	f    *docker.Fake
	key  string
	pub  sshd.PublicKey
	mu   sync.Mutex
	asks []string // "resourceID user" for every Authorize
	port map[string]int
}

func newSSHFixture(t *testing.T) *sshFixture {
	t.Helper()
	key, line := sshdtest.Keygen(t)
	pub, err := sshd.ParseAuthorizedKey(line)
	if err != nil {
		t.Fatal(err)
	}
	_, host, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	x := &sshFixture{key: key, pub: pub, port: map[string]int{}}
	x.f = docker.NewFakeFor(t)
	x.f.Images["alpine:3.20"] = true
	// The container side: a command is echoed with its container's name,
	// so a test can see which instance a session reached.
	x.f.ExecStreamFunc = func(name string, cmd []string, stdin io.Reader, stdout, stderr io.Writer) int {
		in, _ := io.ReadAll(stdin)
		fmt.Fprintf(stdout, "%s ran %q with %q", name, strings.Join(cmd, " "), in)
		return 3
	}
	x.e = New(x.config(host), x.f)
	t.Cleanup(func() { x.e.Shutdown(context.Background()) })
	return x
}

func (x *sshFixture) config(host ed25519.PrivateKey) Config {
	return Config{NamePrefix: "nimbus-test-vm", SSH: &SSHConfig{
		HostKey: host,
		Authorize: func(id, user string, k sshd.PublicKey) bool {
			x.mu.Lock()
			x.asks = append(x.asks, id+" "+user)
			x.mu.Unlock()
			return user == "ec2-user" && k.Equal(x.pub)
		},
		Port: func(id string) int {
			x.mu.Lock()
			defer x.mu.Unlock()
			return x.port[id]
		},
		Record: func(id string, port int) {
			x.mu.Lock()
			defer x.mu.Unlock()
			x.port[id] = port
		},
	}}
}

func (x *sshFixture) recorded(id string) int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.port[id]
}

// Starting an instance serves SSH for it on a port of its own, records the
// port, and a session runs in THAT instance's container: a command through
// `sh -c`, with its stdin, output and exit status passed through.
func TestStartingAnInstanceServesSSHIntoItsOwnContainer(t *testing.T) {
	x := newSSHFixture(t)
	ctx := context.Background()
	i := inst()
	if err := x.e.Start(ctx, i); err != nil {
		t.Fatal(err)
	}
	if i.SSHPort == 0 || x.recorded(i.ResourceID) != i.SSHPort {
		t.Fatalf("SSHPort = %d, recorded %d", i.SSHPort, x.recorded(i.ResourceID))
	}

	r := sshdtest.Run(t, i.SSHPort, x.key, "ec2-user", "input", "uname -a")
	if r.Code != 3 {
		t.Errorf("exit = %d, want the command's 3; stderr %q", r.Code, r.Stderr)
	}
	want := fmt.Sprintf("%s ran %q with %q", i.Container, "sh -c uname -a", "input")
	if r.Stdout != want {
		t.Errorf("stdout = %q, want %q", r.Stdout, want)
	}
	if got := strings.Join(x.asks, ","); !strings.Contains(got, i.ResourceID+" ec2-user") {
		t.Errorf("Authorize was asked %q, want it asked about %s", got, i.ResourceID)
	}
}

// A shell is `sh` with the session's input, not `sh -c ""`.
func TestAShellSessionRunsShInTheContainer(t *testing.T) {
	x := newSSHFixture(t)
	i := inst()
	if err := x.e.Start(context.Background(), i); err != nil {
		t.Fatal(err)
	}
	r := sshdtest.Run(t, i.SSHPort, x.key, "ec2-user", "echo hi\n")
	if want := fmt.Sprintf("%s ran %q with %q", i.Container, "sh", "echo hi\n"); r.Stdout != want {
		t.Errorf("stdout = %q, want %q", r.Stdout, want)
	}
}

// The engine asks about the instance being logged in to, so two instances
// can authorize different keys. A user the cloud does not allow is refused.
func TestEachInstanceIsAuthorizedOnItsOwn(t *testing.T) {
	x := newSSHFixture(t)
	ctx := context.Background()
	a, b := inst(), inst()
	b.ResourceID, b.Name = "i-0fedcba987654321f", "db"
	for _, i := range []*Instance{a, b} {
		if err := x.e.Start(ctx, i); err != nil {
			t.Fatal(err)
		}
	}
	if a.SSHPort == b.SSHPort {
		t.Fatalf("two instances share port %d", a.SSHPort)
	}
	if r := sshdtest.Run(t, b.SSHPort, x.key, "root", "", "true"); !r.Denied() {
		t.Errorf("a user the cloud does not allow got %d %q", r.Code, r.Stderr)
	}
	if got := strings.Join(x.asks, ","); !strings.Contains(got, b.ResourceID+" root") {
		t.Errorf("Authorize was asked %q, want it asked about %s", got, b.ResourceID)
	}
}

// A stopped machine refuses connections, and a resumed one answers again on
// the SAME port -- the one recorded, which is what a client was told.
func TestStopRefusesSSHAndResumeServesItOnTheSamePort(t *testing.T) {
	x := newSSHFixture(t)
	ctx := context.Background()
	i := inst()
	if err := x.e.Start(ctx, i); err != nil {
		t.Fatal(err)
	}
	port := i.SSHPort
	if err := x.e.Stop(ctx, i); err != nil {
		t.Fatal(err)
	}
	if r := sshdtest.Run(t, port, x.key, "ec2-user", "", "true"); !r.Refused() {
		t.Errorf("a stopped instance answered SSH: %d %q", r.Code, r.Stderr)
	}
	if err := x.e.Resume(ctx, i); err != nil {
		t.Fatal(err)
	}
	if i.SSHPort != port {
		t.Errorf("resumed on port %d, was %d", i.SSHPort, port)
	}
	if r := sshdtest.Run(t, port, x.key, "ec2-user", "", "true"); r.Code != 3 {
		t.Errorf("the resumed instance = %d %q", r.Code, r.Stderr)
	}
}

func TestDeleteClosesTheSSHListener(t *testing.T) {
	x := newSSHFixture(t)
	ctx := context.Background()
	i := inst()
	if err := x.e.Start(ctx, i); err != nil {
		t.Fatal(err)
	}
	port := i.SSHPort
	if err := x.e.Delete(ctx, i); err != nil {
		t.Fatal(err)
	}
	if r := sshdtest.Run(t, port, x.key, "ec2-user", "", "true"); !r.Refused() {
		t.Errorf("a deleted instance answered SSH: %d %q", r.Code, r.Stderr)
	}
}

// After a restart with --persist the container is adopted and SSH is served
// again on the port that was recorded, so the command a person was given
// before the restart still works.
func TestReattachServesSSHAgainOnTheRecordedPort(t *testing.T) {
	x := newSSHFixture(t)
	ctx := context.Background()
	i := inst()
	if err := x.e.Start(ctx, i); err != nil {
		t.Fatal(err)
	}
	port := i.SSHPort
	// The old process goes away without removing the container.
	x.e.closeSSH(i)

	_, host, _ := ed25519.GenerateKey(rand.Reader)
	fresh := New(x.config(host), x.f)
	t.Cleanup(func() { fresh.Shutdown(ctx) })
	if found := fresh.Reattach(ctx, func(string) bool { return true }); len(found) != 1 {
		t.Fatalf("adopted %d", len(found))
	}
	if got := fresh.Get(i.ResourceID).SSHPort; got != port {
		t.Errorf("adopted instance serves SSH on %d, want the recorded %d", got, port)
	}
	if r := sshdtest.Run(t, port, x.key, "ec2-user", "", "true"); r.Code != 3 {
		t.Errorf("after reattach = %d %q", r.Code, r.Stderr)
	}
}

// Without an SSH configuration nothing listens, and nothing is recorded.
func TestNoSSHConfigServesNothing(t *testing.T) {
	e, _ := testEngine(t)
	i := inst()
	if err := e.Start(context.Background(), i); err != nil {
		t.Fatal(err)
	}
	if i.SSHPort != 0 {
		t.Errorf("SSHPort = %d with no SSH configured", i.SSHPort)
	}
}

// A cloud re-boots a machine on update by starting a NEW Instance for the
// same resource. The old one's listener must close, not leak, and SSH must
// stay where it was even when nothing recorded the port.
func TestRebootingTheSameResourceKeepsItsSSHPort(t *testing.T) {
	x := newSSHFixture(t)
	x.e.cfg.SSH.Port = nil // nothing recorded: only the engine remembers
	ctx := context.Background()
	first := inst()
	if err := x.e.Start(ctx, first); err != nil {
		t.Fatal(err)
	}
	second := inst()
	if err := x.e.Start(ctx, second); err != nil {
		t.Fatal(err)
	}
	if second.SSHPort != first.SSHPort {
		t.Errorf("the re-boot moved SSH from %d to %d", first.SSHPort, second.SSHPort)
	}
	if first.ssh != nil {
		t.Error("the replaced instance's SSH server was left open")
	}
	if r := sshdtest.Run(t, second.SSHPort, x.key, "ec2-user", "", "true"); r.Code != 3 {
		t.Errorf("after the re-boot: %d %q", r.Code, r.Stderr)
	}
}

func dialLocal(port int) (net.Conn, error) {
	return net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
}
