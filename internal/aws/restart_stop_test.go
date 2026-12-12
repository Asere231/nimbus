package aws

import (
	"context"
	"strconv"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// A stop or terminate a restart interrupted is FINISHED, not left in its
// transient state.
//
// Measured 2026-12-11 with aws-cli 1.40.33 against a --persist server: a
// SIGTERM 0.3 s after `aws ec2 stop-instances` answered left the instance
// `stopping` at +3 s and +20 s with its container exited; a SIGTERM the
// instant `terminate-instances` answered left it `shutting-down` with its
// container gone. Only `pending` was settled. The user asked for the stop
// and the cloud accepted it, so the restart completes it -- Bryan's choice
// over reporting a still-running container as running, which would bring
// back a machine somebody deliberately stopped.
func TestARestartFinishesAnInterruptedStopOrTerminate(t *testing.T) {
	for _, tc := range []struct {
		name      string
		state     string
		container string // "", "running" or "exited"
		want      string
		gone      bool // the container must not exist afterwards
	}{
		{"stop, container still running", stateStopping, "running", stateStopped, false},
		{"stop, container exited", stateStopping, "exited", stateStopped, false},
		{"stop, no container", stateStopping, "", stateStopped, true},
		{"terminate, container still running", stateShuttingDown, "running", "terminated", true},
		{"terminate, no container", stateShuttingDown, "", "terminated", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f, store := interruptedServer(t)
			const id = "i-0123456789abcdef0"
			name := "nimbus-ec2-web-01234567"
			store.Put(&core.Resource{
				ID: id, Cloud: "aws", Type: typeInstance, Name: "web",
				Body: []byte(`{"instanceId":"` + id + `","instanceState":{"code":` +
					strconv.Itoa(stateCode(tc.state)) + `,"name":"` + tc.state + `"}}`),
			})
			if tc.container != "" {
				if _, err := f.Run(context.Background(), docker.RunOptions{
					Name: name, Image: "debian:12",
					Labels: map[string]string{
						docker.LabelInstance: "web", docker.LabelResource: id,
						docker.LabelRole: "instance",
					},
				}); err != nil {
					t.Fatal(err)
				}
				f.SetState(name, tc.container == "running", tc.container)
			}

			s.reattach(context.Background())
			s.waitForStarts()

			if got := describedState(t, s, id); got != tc.want {
				t.Errorf("state = %q, want %q", got, tc.want)
			}
			c, err := f.Inspect(context.Background(), name)
			switch {
			case tc.gone && err == nil:
				t.Errorf("the container is still there (%s) after a finished terminate", c.Status)
			case !tc.gone && err == nil && c.Running:
				t.Errorf("the container is still running after a finished stop")
			}
		})
	}
}
