package aws

import (
	"context"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Settling, after a --persist restart, what a create or a lifecycle call
// left unfinished.
//
// With --persist the containers outlive the process by design, so a
// goroutine in flight is abandoned where it stands and nothing records how
// far it got. Azure settles this (internal/azure/restart_interrupted.go,
// 2026-12-06); AWS and GCP never did, so a transient state stayed for ever.
//
// Measured 2026-12-10, a Lambda whose readiness probe could not succeed
// (ImageUri nginx:alpine, which listens on 80 and not 8080), SIGTERM while
// the start was in flight, then a restart: the function read `Pending`
// with the container running, and 20 seconds later still `Pending`. Worse
// than stuck -- reattach adopts the container, so lambda.Get is NOT nil
// and the Pending gate in the invoke path is bypassed: `aws lambda invoke`
// answered `ServiceException ... EOF` after four retries, having reached
// nginx. Settling the state is the fix for that, not a guard around the
// invoke.
//
// Azure's rule, which Bryan approved for AWS on 2026-12-10: a container
// that is up means the work finished, one that is not means it failed, and
// no container at all means it was interrupted before one was made.

func interruptedServer(t *testing.T) (*Server, *docker.Fake, *core.Store) {
	t.Helper()
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	s := newPersistingServer(t, store, bus)
	f := docker.NewFake()
	s.UseDocker(f)
	return s, f, store
}

func describedState(t *testing.T, s *Server, id string) string {
	t.Helper()
	_, state := describeStateReason(t, s, id)
	return state
}

// A pending instance whose container is up really did come up.
func TestARestartSettlesAPendingInstanceFromItsContainer(t *testing.T) {
	s, f, store := interruptedServer(t)
	for _, tc := range []struct {
		name      string
		container string // "", "running" or "exited"
		want      string
	}{
		{"with a running container", "running", stateRunning},
		{"with a stopped container", "exited", stateStopped},
		// Docker reports a container in a restart loop as Running with
		// Status "restarting", so Running alone would call a crash loop a
		// successful create. Azure's rule records this; an injection that
		// ignored Status passed until this case existed.
		{"with a restarting container", "restarting", stateStopped},
		{"with no container at all", "", stateStopped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := "i-0" + tc.name[5:9] + "0000000000" + string(rune('a'+len(tc.container)))
			store.Put(&core.Resource{
				ID: id, Cloud: "aws", Type: typeInstance, Name: "web",
				Body: []byte(`{"instanceId":"` + id + `","instanceState":{"code":0,"name":"pending"}}`),
			})
			if tc.container != "" {
				if _, err := f.Run(context.Background(), docker.RunOptions{
					Name: "nimbus-ec2-web-" + id[2:10], Image: "debian:12",
					Labels: map[string]string{
						docker.LabelInstance: "web", docker.LabelResource: id,
						docker.LabelRole: "instance",
					},
				}); err != nil {
					t.Fatal(err)
				}
				// Running is TRUE for a restarting container: that is
				// exactly what Docker reports for one in a restart loop,
				// and the whole reason Status has to be consulted. An
				// injection that ignored Status passed while this case set
				// Running false -- the case was there and toothless.
				f.SetState("nimbus-ec2-web-"+id[2:10],
					tc.container == "running" || tc.container == "restarting", tc.container)
			}

			s.reattach(context.Background())

			if got := describedState(t, s, id); got != tc.want {
				t.Errorf("state = %q, want %q", got, tc.want)
			}
			// A settled failure says why: a state with no reason sends
			// somebody looking at Docker for an instance Nimbus knows the
			// fate of.
			if tc.want == stateStopped {
				if reason, _ := describeStateReason(t, s, id); reason == nil {
					t.Error("a settled failure reports no stateReason")
				}
			}
		})
	}
}

// A state that is NOT transient is left alone. A stopped instance somebody
// switched off has no container running, and that is not a failed create.
func TestARestartLeavesASettledInstanceAlone(t *testing.T) {
	s, _, store := interruptedServer(t)
	const id = "i-0aaaaaaaaaaaaaaaa"
	store.Put(&core.Resource{
		ID: id, Cloud: "aws", Type: typeInstance, Name: "web",
		Body: []byte(`{"instanceId":"` + id + `","instanceState":{"code":80,"name":"stopped"}}`),
	})
	s.reattach(context.Background())
	if got := describedState(t, s, id); got != stateStopped {
		t.Errorf("state = %q, want it left at %q", got, stateStopped)
	}
	if reason, _ := describeStateReason(t, s, id); reason != nil {
		t.Errorf("a settled instance gained a stateReason: %+v", reason)
	}
}

// A function left Pending settles the same way, which is what stops the
// invoke path reaching a container that never answered.
func TestARestartSettlesAPendingFunction(t *testing.T) {
	for _, tc := range []struct {
		name      string
		container bool
		want      string
	}{
		{"with a running container", true, "Active"},
		{"with no container at all", false, "Failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f, store := interruptedServer(t)
			const arn = "arn:aws:lambda:us-east-1:000000000000:function:slow"
			store.Put(&core.Resource{
				ID: arn, Cloud: "aws", Type: typeLambdaFunction, Name: "slow",
				Body: []byte(`{"FunctionName":"slow","FunctionArn":"` + arn + `","State":"Pending"}`),
			})
			if tc.container {
				if _, err := f.Run(context.Background(), docker.RunOptions{
					Name: "nimbus-lambda-slow-1234abcd", Image: "nginx:alpine",
					Ports: map[string]string{"127.0.0.1:9191": "8080"},
					Labels: map[string]string{
						docker.LabelFunction: "slow", docker.LabelResource: arn,
						docker.LabelRole: "function",
					},
				}); err != nil {
					t.Fatal(err)
				}
			}

			s.reattach(context.Background())

			fn, aerr := s.loadFunction("slow")
			if aerr != nil {
				t.Fatal(aerr.Message)
			}
			if fn.State != tc.want {
				t.Errorf("State = %q, want %q", fn.State, tc.want)
			}
			if tc.want == "Failed" && fn.StateReason == "" {
				t.Error("a settled failure reports no StateReason")
			}
		})
	}
}

// An Active function is left alone: its container being gone is what
// lambda_invoke.go already explains, not a failed create to rewrite.
func TestARestartLeavesAnActiveFunctionAlone(t *testing.T) {
	s, _, store := interruptedServer(t)
	const arn = "arn:aws:lambda:us-east-1:000000000000:function:live"
	store.Put(&core.Resource{
		ID: arn, Cloud: "aws", Type: typeLambdaFunction, Name: "live",
		Body: []byte(`{"FunctionName":"live","FunctionArn":"` + arn + `","State":"Active"}`),
	})
	s.reattach(context.Background())
	fn, aerr := s.loadFunction("live")
	if aerr != nil {
		t.Fatal(aerr.Message)
	}
	if fn.State != "Active" {
		t.Errorf("State = %q, want it left Active", fn.State)
	}
}
