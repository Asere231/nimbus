package k3s

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// drainCommand is the drain a scale-in runs, in the server container,
// before it removes a node. `kubectl drain` cordons the node, so nothing
// new is scheduled there, then evicts its pods through the Eviction API,
// which is what honours a PodDisruptionBudget: a budget that would be
// violated answers 429 "Cannot evict pod as it would violate the pod's
// disruption budget", and drain retries until --timeout (measured against
// k3s v1.34.12, 2026-12-11). It returns once the evicted pods are GONE,
// not once their replacements are Ready -- no cloud documents waiting for
// that, and a readyReplicas that drops while they start is the truth.
//
// The three other flags each stop drain refusing outright, measured the
// same day: --ignore-daemonsets (a DaemonSet pod belongs to its node and
// dies with it), --delete-emptydir-data (k3s's own metrics-server has an
// emptyDir, so without it almost every node is refused) and --force (a pod
// no controller owns is deleted and not recreated; without it one bare pod
// holds every scale-in for the whole timeout). k3s runs no mirror pods.
// --disable-eviction is deliberately NOT passed: it deletes instead of
// evicting, which ignores a PodDisruptionBudget -- what EKS documents for
// reducing a node group's desired count ("Pod disruption budgets aren't
// respected", managed-node-groups page, read 2026-12-11). Nimbus respects
// the budget on all three clouds, a divergence on EKS (Bryan's choice).
//
// The drain runs inside `sh -c` for one reason: the docker client reports
// only the FIRST line of a failed command's stderr, and with a DaemonSet
// on the node that line is drain's "Warning: ignoring DaemonSet-managed
// Pods" -- measured 2026-12-11, the recorded reason for a drain a budget
// had blocked was that warning, and the 429 was lost. The warning is
// filtered out so the first line is the refusal itself, and pipefail
// keeps drain's own exit status (measured: 1 when blocked, 0 when not).
func drainArgs(node string, timeout time.Duration) []string {
	return []string{"sh", "-c", fmt.Sprintf("set -o pipefail; "+
		"kubectl drain %s --ignore-daemonsets --delete-emptydir-data --force --timeout=%s 2>&1 >/dev/null | "+
		"{ grep -v '^Warning: ignoring DaemonSet-managed Pods' >&2; true; }", node, timeout)}
}

// drainCommand is drainArgs as the docker Fake records it.
func drainCommand(node string, timeout time.Duration) string {
	return strings.Join(drainArgs(node, timeout), " ")
}

// forceDeleteCommand deletes every pod still bound to node, in every
// namespace and DaemonSet pods included, without waiting for a kubelet to
// confirm. It runs only once a drain has run out of time and the node is
// about to be removed anyway: measured on AKS on 2026-12-11 with a
// PodDisruptionBudget of minAvailable 6 over six pods, removing the node
// left its two blocked pods reading Running and readyReplicas back at 6/6
// for as long as Kubernetes' pod garbage collection takes (about 56 s
// before this job) -- the drain's own lie, behind a budget. The pods die
// with the node either way; deleting them makes the record say so at once
// and lets their replacements start straight away (Bryan's choice,
// 2026-12-11). The budget has had its whole window by then, which is what
// GKE and EKS give one too.
func forceDeleteCommand(node string) string {
	return fmt.Sprintf("kubectl delete pods --all-namespaces --field-selector spec.nodeName=%s --force --grace-period=0 --wait=false", node)
}

// drainNode drains the node an agent container registered as, before a
// scale-in removes it. A drain that does not finish in time is NOT an
// error: the node is removed anyway, which is what GKE ("respected for up
// to one hour") and EKS ("the node is terminated regardless") document once
// their window has passed, and what Bryan chose for all three clouds on
// 2026-12-11 -- failing the scale-in would leave a cordoned node and a
// Failed pool. So the pods still on it are force-deleted (forceDeleteCommand)
// and the override is logged and published, naming them, so the record
// does not claim a budget was satisfied when it was not.
func (e *Engine) drainNode(ctx context.Context, cl *Cluster, node string) {
	timeout := e.cfg.DrainTimeout
	// The exec's own deadline sits beyond kubectl's, so kubectl reports
	// its timeout itself and a hung exec still cannot hold the scale.
	dctx, cancel := context.WithTimeout(ctx, timeout+30*time.Second)
	defer cancel()
	out, err := e.docker.Exec(dctx, cl.Container, drainArgs(node, timeout)...)
	if err == nil {
		return
	}
	detail := strings.TrimSpace(err.Error())
	if o := strings.TrimSpace(string(out)); o != "" {
		detail += ": " + o
	}
	// The pods still there go now, not a minute after the node.
	deleted, ferr := e.docker.Exec(ctx, cl.Container, strings.Fields(forceDeleteCommand(node))...)
	gone := strings.TrimSpace(string(deleted))
	switch {
	case ferr != nil:
		gone = "force-deleting the pods left on it failed too: " + ferr.Error()
	case gone == "":
		gone = "no pods were left on it to force-delete"
	default:
		gone = "force-deleted what was left on it: " + strings.Join(strings.Split(gone, "\n"), "; ")
	}
	note := fmt.Sprintf("draining node %s did not finish within %s, so it was removed anyway, its PodDisruptionBudgets overridden: %s; %s",
		node, timeout, detail, gone)
	log.Printf("nimbus: cluster %s: %s", cl.Name, note)
	e.store.Publish(core.Event{
		Kind: "request", Action: "call", Cloud: e.cloud,
		ResourceID: cl.ResourceID, Name: cl.Name,
		Method: "POST", Path: "kubectl drain " + node,
		Status: 504, Note: note,
	})
}

// sweepPods force-deletes whatever is still bound to a node that has just
// been deleted. A drain leaves DaemonSet pods where they are, by design,
// and the DaemonSet controller puts one back on a node that still exists
// when its pod is force-deleted -- measured on AKS on 2026-12-11, a pod
// recreated in the instant between the force-delete and the container's
// removal was left ContainerCreating on the deleted node. Once the Node is
// gone nothing recreates them, so this is what stops a pod reading Running
// on a node that no longer exists until garbage collection gets to it. A
// failure is logged and not returned: the node is already gone, and its
// pods will still be collected, only later.
func (e *Engine) sweepPods(ctx context.Context, cl *Cluster, node string) {
	if _, err := e.docker.Exec(ctx, cl.Container, strings.Fields(forceDeleteCommand(node))...); err != nil {
		log.Printf("nimbus: cluster %s: removing the pods left on deleted node %s: %v", cl.Name, node, err)
	}
}
