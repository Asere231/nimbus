package aws

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/sshd/sshdtest"
)

func instanceContainersLeft(f *docker.Fake) []string {
	var out []string
	for _, c := range f.Containers() {
		if c.Labels[docker.LabelRole] == "instance" {
			out = append(out, c.Name)
		}
	}
	return out
}

// Shutting down without --persist removes every instance container and
// closes its SSH port. Measured before: a SIGTERM left the EC2 instance's
// container running, orphaned, because the store went with the process.
// With --persist the container stays, on purpose, for the next start to
// adopt.
func TestShutdownRemovesEC2InstancesUnlessPersisting(t *testing.T) {
	for _, keep := range []bool{false, true} {
		t.Run(fmt.Sprintf("persist=%v", keep), func(t *testing.T) {
			bus := core.NewBus(100)
			store, err := core.NewStore(bus, "")
			if err != nil {
				t.Fatal(err)
			}
			s, f := sshServer(t, store, bus, keep)
			_, pub := sshdtest.Keygen(t)
			id := runWithKey(t, s, "laptop", pub)
			port := instanceSSH(t, s, id).Port

			s.Shutdown(context.Background())

			left := instanceContainersLeft(f)
			if !keep {
				if len(left) != 0 {
					t.Errorf("instance containers left after shutdown: %v", left)
				}
				if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second); err == nil {
					c.Close()
					t.Errorf("SSH still listening on %d after shutdown", port)
				}
			} else if len(left) != 1 {
				t.Errorf("with --persist the instance's container must stay; left = %v", left)
			}
		})
	}
}
