package gcp

import (
	"context"
	"strings"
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

// A start or a reset a restart interrupted is FINISHED: the instance boots
// again and reads RUNNING, and with nothing to boot it reads TERMINATED
// with a reason.
//
// Measured 2026-12-11 against a --persist server: a SIGTERM 0.2 s after
// `POST .../instances/gs1/reset` answered left the instance STAGING at +5 s
// and +10 s after the restart, with its container exited. (A start, the
// other verb that writes STAGING, was already RUNNING 0.2 s after its call,
// so its window was not hit; it takes the same path.) Bryan's rule for the
// stop applies: an action the cloud accepted completes across a restart.
func TestARestartFinishesAnInterruptedStartOrReset(t *testing.T) {
	for _, container := range []string{"running", "exited", ""} {
		t.Run("container "+container, func(t *testing.T) {
			s, f, store := interruptedServer(t)
			id := putInstance(t, s, f, store, "vm-boot", "STAGING", container)
			// The image the stand-in runs, so a boot resumes this container
			// rather than replacing it on a different image.
			_ = store.Update(id, func(body map[string]any) error {
				body["metadata"] = map[string]any{"items": []any{
					map[string]any{"key": instanceImageKey, "value": "debian:12"}}}
				return nil
			})
			f.Calls = nil

			s.reattach(context.Background())

			// A container still RUNNING must be stopped and started again,
			// not merely started. Measured live 2026-12-11: the settle's
			// `docker start` was a no-op on the running container, and the
			// OLD process's orphaned `docker stop` (the reset it had begun)
			// finished 10 s later and left it Exited under RUNNING.
			stopped := false
			for _, call := range f.Calls {
				if strings.HasPrefix(call, "stop nimbus-gce-vm-boot") {
					stopped = true
				}
			}
			if container == "running" && !stopped {
				t.Errorf("a running container was not stopped and started again; calls:\n  %s", strings.Join(f.Calls, "\n  "))
			}

			want := "RUNNING"
			if container == "" {
				want = "TERMINATED"
			}
			if got := storedField(t, store, id, "status"); got != want {
				t.Errorf("status = %q, want %q", got, want)
			}
			reason := storedField(t, store, id, "nimbusStateReason")
			if want == "TERMINATED" && reason == "" {
				t.Error("an instance that could not be booted records no nimbusStateReason")
			}
			if want == "RUNNING" {
				if reason != "" {
					t.Errorf("a finished boot carries a reason: %q", reason)
				}
				// The container the instance now records: a boot may replace
				// the stand-in (its image is not the one the body implies).
				name := storedField(t, store, id, "nimbusContainer")
				if c, err := f.Inspect(context.Background(), name); err != nil || !c.Running {
					t.Errorf("container %q is not running after the boot was finished (%v)", name, err)
				}
			}
		})
	}
}
