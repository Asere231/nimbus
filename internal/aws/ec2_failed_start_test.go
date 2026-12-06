package aws

import (
	"encoding/xml"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// An instance whose container fails to start says why, and leaves nothing.
//
// Measured 2026-12-05 with aws-cli 1.40.33 against a scratch server, with
// an instance tagged `nimbus:image=nimbus-nosh:test` (an image with no
// shell, so `docker run` fails): `aws ec2 describe-instances --query
// 'Reservations[0].Instances[0].[State.Name,StateReason.Code,StateReason.Message]'`
// answered `stopped None None`, while the server log held the docker
// error; and the container the failed `docker run` created stayed in
// `docker ps -a` as `created` after `terminate-instances` and after
// Nimbus stopped. An image that could not be pulled read `stopped None
// None` too.
//
// The reason uses EC2's own code for a launch that failed on the service
// side, Server.InternalError ("An internal error caused the instance to
// terminate during launch", botocore's StateReason documentation). Real
// EC2 then reports the instance terminated; Nimbus keeps it `stopped`, a
// stated divergence.

type xmlStateReason struct {
	Code    string `xml:"code"`
	Message string `xml:"message"`
}

// describeStateReason reads stateReason, and whether it was there at all.
func describeStateReason(t *testing.T, s *Server, id string) (*xmlStateReason, string) {
	t.Helper()
	body := mustEC2(t, s, "Action=DescribeInstances&InstanceId.1="+id)
	var got struct {
		Reservations []struct {
			Instances []struct {
				State struct {
					Name string `xml:"name"`
				} `xml:"instanceState"`
				StateReason *xmlStateReason `xml:"stateReason"`
			} `xml:"instancesSet>item"`
		} `xml:"reservationSet>item"`
	}
	if err := xml.Unmarshal(body, &got); err != nil {
		t.Fatalf("%v\n%s", err, body)
	}
	if len(got.Reservations) != 1 || len(got.Reservations[0].Instances) != 1 {
		t.Fatalf("describing %s gave %s", id, body)
	}
	inst := got.Reservations[0].Instances[0]
	return inst.StateReason, inst.State.Name
}

func instanceContainers(t *testing.T, s *Server, id string) []string {
	t.Helper()
	var out []string
	for _, c := range s.vms.Docker().(*docker.Fake).Containers() {
		if c.Labels[docker.LabelResource] == id {
			out = append(out, c.Name+"="+c.Status)
		}
	}
	return out
}

func TestAnInstanceWhoseContainerFailsToStartSaysWhyAndLeavesNothing(t *testing.T) {
	s, f := instanceServer(t)
	f.FailRunCreated = errors.New("docker: exec: \"sh\": executable file not found in $PATH")
	id, _, _ := runOneInstance(t, s)
	waitForState(t, s, id, stateStopped)

	// The container the failed run created is gone at once: it never ran,
	// so there is nothing in it to read.
	if got := instanceContainers(t, s, id); len(got) != 0 {
		t.Errorf("the failed start left %v", got)
	}

	reason, _ := describeStateReason(t, s, id)
	switch {
	case reason == nil:
		t.Error("a failed start reports no stateReason")
	case reason.Code != "Server.InternalError":
		t.Errorf("stateReason.code = %q, want Server.InternalError", reason.Code)
	case !strings.Contains(reason.Message, "executable file not found"):
		t.Errorf("stateReason.message = %q, want the docker error in it", reason.Message)
	}

	// And terminating it still finishes, leaving nothing.
	mustEC2(t, s, "Action=TerminateInstances&InstanceId.1="+id)
	waitForState(t, s, id, "terminated")
	if got := instanceContainers(t, s, id); len(got) != 0 {
		t.Errorf("after terminate: %v", got)
	}
}

// A failure that never reaches `docker run` -- the image cannot be had --
// has a reason too.
func TestAnInstanceWhoseImageCannotBePulledSaysWhy(t *testing.T) {
	s, f := instanceServer(t)
	f.FailRun = errors.New("pulling localhost:1/nope:x: connection refused")
	id, _, _ := runOneInstance(t, s)
	waitForState(t, s, id, stateStopped)
	reason, _ := describeStateReason(t, s, id)
	if reason == nil || reason.Code != "Server.InternalError" || !strings.Contains(reason.Message, "connection refused") {
		t.Errorf("stateReason = %+v, want Server.InternalError naming the failure", reason)
	}
}

// A clean start is unchanged: running, a container, and no stateReason.
func TestAnInstanceThatStartsCleanlyHasNoStateReason(t *testing.T) {
	s, _ := instanceServer(t)
	id, _, _ := runOneInstance(t, s)
	waitForState(t, s, id, stateRunning)
	reason, _ := describeStateReason(t, s, id)
	if reason != nil {
		t.Errorf("a running instance reports stateReason %+v", reason)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(instanceContainers(t, s, id)) != 1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got := instanceContainers(t, s, id); len(got) != 1 {
		t.Errorf("a running instance has containers %v, want one", got)
	}
}
