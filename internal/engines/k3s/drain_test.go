package k3s

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// drainCall is how the Fake records the drain of node: the command a
// scale-in runs in the server container.
func drainCall(cl *Cluster, node string, timeout time.Duration) string {
	return "exec " + cl.Container + " " + drainCommand(node, timeout)
}

// A scale-in DRAINS the node before it removes it.
//
// Measured on AKS on 2026-12-11, with six nginx pods and a pool scaled
// from 3 to 2: Terraform reported done at +3.4 s and the node was gone at
// +4.1 s, while its two pods read Running and the deployment's
// readyReplicas stayed 6 until +60.4 s -- 56 seconds of a workload
// claiming replicas on a node that no longer existed. Microsoft's
// scale-cluster page (read 2026-12-11) says a scale-in "cordoned and
// drained" its nodes; GKE's resizing page and EKS's managed-node-groups
// page say the same of theirs.
//
// The drain must come BEFORE the container goes: a pod is evicted by its
// kubelet, and once the container is removed there is no kubelet to
// terminate it, which is the 56 seconds above.
func TestScalingDownDrainsTheNodeBeforeRemovingIt(t *testing.T) {
	e, f, cl := scaleEngine(t, 2)
	gone := cl.Agents[1]
	c, _ := f.Inspect(context.Background(), gone)
	f.Calls = nil

	if err := e.ScaleAgents(context.Background(), cl, 2); err != nil {
		t.Fatal(err)
	}
	want := drainCall(cl, c.Hostname, DefaultDrainTimeout)
	drainAt, removeAt := -1, -1
	for i, call := range f.Calls {
		if call == want && drainAt < 0 {
			drainAt = i
		}
		if call == "remove "+gone {
			removeAt = i
		}
	}
	if drainAt < 0 {
		t.Fatalf("the removed node was not drained with %q; calls:\n  %s", want, strings.Join(f.Calls, "\n  "))
	}
	if removeAt < 0 || drainAt > removeAt {
		t.Errorf("the drain did not come before the container was removed; calls:\n  %s", strings.Join(f.Calls, "\n  "))
	}
	for _, call := range f.Calls {
		if strings.Contains(call, "kubectl drain") && call != want {
			t.Errorf("drained something other than the removed node: %s", call)
		}
	}
	// A drain that finished leaves only DaemonSet pods, which it ignores
	// by design: they are force-deleted once the Node is gone -- AFTER, so
	// their controller has no node to put them back on -- and not before,
	// which would bypass a budget that was respected.
	forceAt, nodeAt := -1, -1
	for i, call := range f.Calls {
		if strings.Contains(call, "kubectl delete node "+c.Hostname) && nodeAt < 0 {
			nodeAt = i
		}
		if call == "exec "+cl.Container+" "+forceDeleteCommand(c.Hostname) {
			if forceAt < 0 {
				forceAt = i
			}
		}
	}
	if forceAt < 0 || nodeAt < 0 || forceAt < nodeAt {
		t.Errorf("the pods left on the node were not swept after the node was deleted (and only then); calls:\n  %s",
			strings.Join(f.Calls, "\n  "))
	}
}

// The force-delete takes every pod on the node, in every namespace,
// DaemonSet pods included -- they die with the node too, and one left
// would read Running just the same -- and nothing on any other node.
func TestTheForceDeleteTakesEveryPodOnTheNodeAndNoOther(t *testing.T) {
	got := forceDeleteCommand("n1")
	for _, part := range []string{"kubectl delete pods ", "--all-namespaces", "--field-selector spec.nodeName=n1",
		"--force", "--grace-period=0"} {
		if !strings.Contains(got+" ", part) {
			t.Errorf("force-delete command %q lacks %q", got, part)
		}
	}
}

// The drain's flags are the decisions, each measured against k3s v1.34.12
// on 2026-12-11 and chosen by Bryan the same day:
//
//   - --ignore-daemonsets: without it drain refuses any node running a
//     DaemonSet pod. A DaemonSet pod belongs to its node and dies with it.
//   - --delete-emptydir-data: without it drain refuses any node running a
//     pod with an emptyDir, and k3s's own metrics-server has one -- so
//     almost every drain would be refused.
//   - --force: without it drain refuses a pod no controller owns, so one
//     bare pod would hold every scale-in for the whole timeout. Such a pod
//     is deleted, and nothing recreates it.
//   - --timeout: a PodDisruptionBudget that blocks makes the Eviction API
//     answer 429, and drain retries until this expires.
func TestTheDrainCarriesItsFlagsAndTheConfiguredTimeout(t *testing.T) {
	got := drainCommand("n1", 7*time.Second)
	for _, flag := range []string{"set -o pipefail", "kubectl drain n1 ", "--ignore-daemonsets", "--delete-emptydir-data", "--force", "--timeout=7s"} {
		if !strings.Contains(got+" ", flag) {
			t.Errorf("drain command %q lacks %q", got, flag)
		}
	}
	// The first line of stderr is all the docker client reports, so the
	// DaemonSet warning must not be it, and the drain's status must survive
	// the pipe.
	if !strings.Contains(got, "grep -v '^Warning: ignoring DaemonSet-managed Pods'") {
		t.Errorf("drain command %q lets the DaemonSet warning be the first line of the reported reason", got)
	}
	if strings.Contains(got, "--disable-eviction") {
		t.Errorf("drain command %q bypasses the Eviction API, so a PodDisruptionBudget would not be respected", got)
	}

	e, f, cl := scaleEngine(t, 1)
	e.cfg.DrainTimeout = 7 * time.Second
	c, _ := f.Inspect(context.Background(), cl.Agents[0])
	f.Calls = nil
	if err := e.ScaleAgents(context.Background(), cl, 1); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(f.Calls, "\n"), drainCall(cl, c.Hostname, 7*time.Second)) {
		t.Errorf("the scale did not drain with the configured timeout; calls:\n  %s", strings.Join(f.Calls, "\n  "))
	}
}

// A drain that does not finish -- a PodDisruptionBudget that never allows
// the eviction, say -- does not fail the scale-in: once the timeout has
// passed the node is removed anyway, as GKE ("respected for up to one
// hour") and EKS ("the node is terminated regardless") document for theirs,
// and the removal is reported on the bus so the record says the budget was
// not satisfied (Bryan's choice, 2026-12-11). Failing the scale instead
// would leave a cordoned node and a Failed pool behind.
func TestADrainThatDoesNotFinishStillRemovesTheNodeAndSaysSo(t *testing.T) {
	e, f, cl, bus := scaleEngineWithBus(t, 1)
	gone := cl.Agents[0]
	c, _ := f.Inspect(context.Background(), gone)
	f.ExecErr[drainCommand(c.Hostname, DefaultDrainTimeout)] = errors.New(
		`error when evicting pods/"web-1" -n "default": global timeout reached: 1m0s`)
	f.ExecOutput[forceDeleteCommand(c.Hostname)] = []byte("pod \"web-1\" force deleted\npod \"ds-x\" force deleted\n")
	f.Calls = nil

	if err := e.ScaleAgents(context.Background(), cl, 1); err != nil {
		t.Fatalf("a drain that ran out of time failed the scale: %v", err)
	}
	if len(cl.Agents) != 0 {
		t.Errorf("agents left: %v", cl.Agents)
	}
	joined := strings.Join(f.Calls, "\n")
	if !strings.Contains(joined, "remove "+gone) {
		t.Errorf("the container was not removed after the drain failed; calls:\n  %s", strings.Join(f.Calls, "\n  "))
	}
	if !strings.Contains(joined, "kubectl delete node "+c.Hostname) {
		t.Errorf("the node was not deleted after the drain failed; calls:\n  %s", strings.Join(f.Calls, "\n  "))
	}
	// The pods still on it are force-deleted BEFORE the container goes.
	// Measured live on AKS on 2026-12-11 with a PodDisruptionBudget of
	// minAvailable 6 over six pods: the drain timed out, the node was
	// removed, and its two blocked pods read Running with readyReplicas
	// back at 6/6 -- the very lie the drain exists to remove, behind a
	// budget. They die with the node either way; deleting them makes the
	// record say so at once and lets replacements start (Bryan's choice).
	forceAt, removeAt := -1, -1
	for i, call := range f.Calls {
		if call == "exec "+cl.Container+" "+forceDeleteCommand(c.Hostname) && forceAt < 0 {
			forceAt = i
		}
		if call == "remove "+gone {
			removeAt = i
		}
	}
	if forceAt < 0 || forceAt > removeAt {
		t.Errorf("the pods left on the node were not force-deleted before the container was removed; calls:\n  %s",
			strings.Join(f.Calls, "\n  "))
	}
	var found bool
	for _, ev := range bus.History() {
		if ev.ResourceID == cl.ResourceID && strings.Contains(ev.Note, c.Hostname) &&
			strings.Contains(ev.Note, "removed anyway") && strings.Contains(ev.Note, "global timeout reached") &&
			strings.Contains(ev.Note, `pod "web-1" force deleted`) && strings.Contains(ev.Note, `pod "ds-x" force deleted`) {
			found = true
			if ev.Status < 400 {
				t.Errorf("the event reports status %d, which the feed does not show as a failure", ev.Status)
			}
		}
	}
	if !found {
		t.Errorf("no event says the drain of %s did not finish and the node went anyway; events: %+v", c.Hostname, bus.History())
	}
}

// A STOPPED agent is not drained: its kubelet is not running, so an
// eviction would wait for a termination that never comes and every such
// scale would sit out the whole timeout. Its pods are already not running.
func TestAStoppedAgentIsRemovedWithoutADrain(t *testing.T) {
	e, f, cl := scaleEngine(t, 1)
	f.SetState(cl.Agents[0], false, "exited")
	f.Calls = nil
	if err := e.ScaleAgents(context.Background(), cl, 1); err != nil {
		t.Fatal(err)
	}
	for _, call := range f.Calls {
		if strings.Contains(call, "kubectl drain") {
			t.Errorf("drained a stopped agent: %s", call)
		}
	}
	if len(cl.Agents) != 0 {
		t.Errorf("agents left: %v", cl.Agents)
	}
}
