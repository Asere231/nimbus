package vm

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"net"
	"strconv"

	"github.com/Asere231/nimbus/internal/sshd"
)

// SSH into an instance.
//
// An instance is a container with no sshd in it, and installing one would
// mean a package manager, a network and an image of our choosing. So the
// server runs HERE, on the host, one listener per instance, and each
// session is `docker exec -i` into that instance's container: nothing is
// needed in the image, and `ssh -i key.pem user@127.0.0.1 -p PORT` works
// against any image a configuration names.
//
// The listener is on 127.0.0.1 only. It is for the person at this machine,
// and an instance's real port 22 does not exist here.

// SSHConfig is what a cloud supplies so its instances answer SSH.
type SSHConfig struct {
	// HostKey identifies every instance this engine serves. One key per
	// Nimbus home, so known_hosts does not change across restarts.
	HostKey ed25519.PrivateKey
	// Authorize decides whether user may log in to the instance with key.
	// It is asked at every attempt, so it reads the instance's keys as
	// they are now; the cloud decides which users there are.
	Authorize func(resourceID, user string, key sshd.PublicKey) bool
	// Port returns the port this instance served on before, or 0. Asked
	// before listening, so a restart answers where a person was told to
	// connect.
	Port func(resourceID string) int
	// Record is told the port once the instance is listening.
	Record func(resourceID string, port int)
}

// serveSSH opens the instance's SSH listener if the engine serves SSH and
// it is not already open.
func (e *Engine) serveSSH(i *Instance) error {
	c := e.cfg.SSH
	if c == nil || i.ssh != nil {
		return nil
	}
	// The port a person was told about: the recorded one, else the one
	// this instance last had. Taken by something else in the meantime, a
	// new one is better than no SSH at all, and Record says where it went.
	want := i.SSHPort
	if c.Port != nil {
		if p := c.Port(i.ResourceID); p > 0 {
			want = p
		}
	}
	var ln net.Listener
	var err error
	if want > 0 {
		ln, err = net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(want))
	}
	if ln == nil {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		return fmt.Errorf("serving SSH for instance %s: %w", i.Name, err)
	}
	id := i.ResourceID
	srv := sshd.NewServer(sshd.Config{
		HostKey: c.HostKey,
		Authorize: func(user string, key sshd.PublicKey) bool {
			return c.Authorize != nil && c.Authorize(id, user, key)
		},
		Run: func(ctx context.Context, r sshd.Request) int {
			return e.runSession(ctx, id, r)
		},
	})
	i.ssh, i.sshLn = srv, ln
	i.SSHPort = ln.Addr().(*net.TCPAddr).Port
	go func() { _ = srv.Serve(ln) }()
	if c.Record != nil {
		c.Record(id, i.SSHPort)
	}
	return nil
}

// runSession runs one session in the instance's container, found afresh so
// a session after a restart reaches the container that is there now.
func (e *Engine) runSession(ctx context.Context, resourceID string, r sshd.Request) int {
	i := e.Get(resourceID)
	if i == nil || i.Container == "" {
		fmt.Fprintln(r.Stderr, "nimbus: this instance has no container")
		return 255
	}
	cmd := []string{"sh"}
	if !r.Shell {
		// A command line is one string, as sshd hands it to the user's
		// shell; splitting it here would change what it means.
		cmd = []string{"sh", "-c", r.Command}
	}
	code, err := e.docker.ExecStream(ctx, i.Container, r.Stdin, r.Stdout, r.Stderr, cmd...)
	if err != nil {
		fmt.Fprintf(r.Stderr, "nimbus: %v\n", err)
		return 255
	}
	return code
}

// closeSSH closes the listener and every session on it. The recorded port
// is kept, so the instance comes back on it.
func (e *Engine) closeSSH(i *Instance) {
	if i.ssh == nil {
		return
	}
	// The listener is closed HERE, synchronously, as well as by the
	// server: Serve runs on its own goroutine and may not have registered
	// it yet, and a re-boot listening on the same port straight after
	// would find it still bound.
	_ = i.sshLn.Close()
	_ = i.ssh.Close()
	i.ssh, i.sshLn = nil, nil
}
