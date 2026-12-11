package gcp

import (
	"context"
	"testing"
)

// A stop a restart interrupted is FINISHED, not left STOPPING.
//
// Measured 2026-12-11 against a --persist server through the Compute API:
// a SIGTERM 0.3 s after `POST .../instances/gi1/stop` answered left the
// instance STOPPING at +3 s and +20 s with its container exited. The user
// asked for the stop and the cloud accepted it, so the restart completes
// it -- Bryan's choice, as for EC2. A container still running is stopped;
// one already exited, or none at all, is recorded TERMINATED.
func TestARestartFinishesAnInterruptedStop(t *testing.T) {
	for _, container := range []string{"running", "exited", ""} {
		t.Run("container "+container, func(t *testing.T) {
			s, f, store := interruptedServer(t)
			id := putInstance(t, s, f, store, "vm-stop", "STOPPING", container)

			s.reattach(context.Background())

			if got := storedField(t, store, id, "status"); got != "TERMINATED" {
				t.Errorf("status = %q, want TERMINATED", got)
			}
			if container != "" {
				if c, err := f.Inspect(context.Background(), "nimbus-gce-vm-stop-deadbeef"); err == nil && c.Running {
					t.Error("the container is still running after the stop was finished")
				}
			}
		})
	}
}
