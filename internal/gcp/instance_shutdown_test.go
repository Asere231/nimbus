package gcp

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

// Shutting down without --persist removes every instance container and
// closes its SSH port; with --persist the container stays for the next
// start to adopt. Measured before: a SIGTERM left the GCE container running.
func TestShutdownRemovesGCEInstancesUnlessPersisting(t *testing.T) {
	for _, keep := range []bool{false, true} {
		t.Run(fmt.Sprintf("persist=%v", keep), func(t *testing.T) {
			bus := core.NewBus(100)
			store, _ := core.NewStore(bus, "")
			f := sshGCPFake()
			s := sshGCPServer(t, store, bus, f, keep)
			_, pub := sshdtest.Keygen(t)
			port := sshPortOf(runInstanceWithKeys(t, s, "alice:"+pub))

			s.Shutdown(context.Background())

			var left []string
			for _, c := range f.Containers() {
				if c.Labels[docker.LabelRole] == "instance" {
					left = append(left, c.Name)
				}
			}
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
