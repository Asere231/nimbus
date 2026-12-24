package k3s

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"slices"
	"strings"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Scale brings a cluster to the number of nodes want says, and waits until
// they have joined.
//
// Every pool and node group of a cluster changes the one set of agents, so
// their changes take turns, and want is asked when a turn comes rather than
// when it was joined: whichever is last sees them all. With each passing its
// own number, EKS groups of 2 and 3 made three nodes between them and deleting
// one took the other's (measured 2026-12-12).
func (e *Engine) Scale(ctx context.Context, id string, want func() int) error {
	return e.inTurn(ctx, id, func(ctx context.Context, cl *Cluster) error {
		n := max(want(), 1)
		if err := e.ScaleAgents(ctx, cl, n); err != nil {
			return err
		}
		return e.WaitForNodes(ctx, cl, n)
	})
}

// inTurn changes a cluster's size when the changes asked for before have
// finished.
func (e *Engine) inTurn(ctx context.Context, id string, change func(context.Context, *Cluster) error) error {
	ctx, end, err := e.begin(ctx, id) // a delete calls it off, waiting or not
	if err != nil {
		return err
	}
	defer end()
	ctx, next, err := e.scales.Begin(ctx, id)
	defer next()
	if err != nil {
		return err
	}
	cl := e.clusters.get(id)
	if cl == nil {
		return errDeleted
	}
	return change(ctx, cl)
}

// agentName is the lowest-numbered name no agent of the cluster has. Counting
// the agents instead gave a name already taken once a restart had adopted them
// in Docker's order, newest first: a scale from 4 to 2 then removed the older
// two, and the scale back to 4 failed on agent-3 (measured 2026-12-12).
func (cl *Cluster) agentName() string {
	for n := 1; ; n++ {
		if name := fmt.Sprintf("%s-agent-%d", cl.Container, n); !slices.Contains(cl.Agents, name) {
			return name
		}
	}
}

// sortAgents puts them in the order they were made, so that a scale removes
// the newest first, before a restart and after it.
func sortAgents(names []string) {
	slices.SortFunc(names, func(a, b string) int {
		if c := cmp.Compare(len(a), len(b)); c != 0 { // agent-9, agent-10
			return c
		}
		return cmp.Compare(a, b)
	})
}

// ScaleAgents brings the number of agent containers to want-1: the k3s server
// container is itself a node, so a cluster of N nodes needs N-1 agents.
func (e *Engine) ScaleAgents(ctx context.Context, cl *Cluster, want int) error {
	ctx, end, err := e.begin(ctx, cl.ResourceID)
	if err != nil {
		return err
	}
	defer end()
	if want < 1 {
		want = 1
	}
	target := want - 1

	for len(cl.Agents) > target {
		if err := e.removeAgent(ctx, cl, cl.Agents[len(cl.Agents)-1]); err != nil {
			return err
		}
	}
	for len(cl.Agents) < target {
		if _, err := e.addAgent(ctx, cl, Pool{}); err != nil {
			return err
		}
	}
	// Best-effort: a ghost left by an older Nimbus is not this scale's
	// failure, so it is logged rather than returned.
	if err := e.RemoveGhostNodes(ctx, cl); err != nil {
		log.Printf("nimbus: cluster %s: removing ghost nodes: %v", cl.Name, err)
	}
	return nil
}

// removeAgent takes one node out of the cluster: it is drained, its container
// removed, and then its Node.
func (e *Engine) removeAgent(ctx context.Context, cl *Cluster, name string) error {
	// The Node it registered as is named after its hostname, read
	// before the container goes. Inspect rather than exec, because it
	// answers for a stopped container too.
	node, running := "", false
	if c, err := e.docker.Inspect(ctx, name); err == nil {
		node, running = c.Hostname, c.Running
	}
	// Drain it first, while its kubelet is still there to terminate
	// the pods it evicts (drain.go). A STOPPED agent is not drained:
	// no kubelet would ever confirm a termination, so every such scale
	// would sit out the whole timeout for pods that are not running.
	if node != "" && running {
		// A shutdown does not wait out a drain: every pod is going.
		dctx, cancel := e.untilClosing(ctx)
		e.drainNode(dctx, cl, node)
		cancel()
	}
	if err := e.docker.Remove(ctx, name); err != nil {
		return fmt.Errorf("removing agent %s: %w", name, err)
	}
	e.forgetRoutes(name)
	cl.Agents = slices.DeleteFunc(cl.Agents, func(a string) bool { return a == name })
	e.rememberAgents(cl)
	// Then delete its Node. k3s never deletes a Node whose kubelet
	// simply went away, so without this a scale from 5 to 1 left
	// `kubectl get nodes` listing five -- four NotReady, past two
	// minutes (measured on AKS, 2026-12-11) -- and a later wait for
	// N registered nodes would count those ghosts as joined. AFTER
	// the container is gone, because a kubelet still running
	// re-registers a Node deleted under it.
	if node != "" {
		if _, err := e.docker.Exec(ctx, cl.Container,
			"kubectl", "delete", "node", node, "--ignore-not-found", "--wait=false"); err != nil {
			return fmt.Errorf("deleting node %s of removed agent %s: %w", node, name, err)
		}
		e.sweepPods(ctx, cl, node)
	}
	return nil
}

// addAgent starts another agent, of a pool if one is given.
func (e *Engine) addAgent(ctx context.Context, cl *Cluster, pool Pool) (string, error) {
	if e.isClosing() {
		return "", errShuttingDown
	}
	if ctx.Err() != nil { // its cluster is being deleted
		return "", ctx.Err()
	}
	name := cl.agentName()
	token, err := e.docker.Exec(ctx, cl.Container, "cat", "/var/lib/rancher/k3s/server/node-token")
	if err != nil {
		return "", fmt.Errorf("reading the cluster join token: %w", err)
	}
	// Uncancelled, for the reason in start.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.cfg.Timeout)
	_, err = e.docker.Run(rctx, docker.RunOptions{
		Name:       name,
		Image:      e.cfg.Image,
		Privileged: true,
		Network:    cl.Network,
		Labels: map[string]string{
			docker.LabelCluster: cl.Name, docker.LabelResource: cl.ResourceID, docker.LabelRole: "agent",
			docker.LabelPool: pool.Name,
		},
		Env: map[string]string{
			// Agents reach the server by container name on the shared
			// network, so no port publishing is needed.
			"K3S_URL":   fmt.Sprintf("https://%s:6443", cl.Container),
			"K3S_TOKEN": strings.TrimSpace(string(token)),
		},
		Args:  append([]string{"agent"}, pool.agentArgs()...),
		TmpFS: []string{"/run", "/var/run"},
	})
	cancel()
	if err != nil {
		return "", fmt.Errorf("starting agent %s: %w", name, err)
	}
	cl.Agents = append(cl.Agents, name)
	e.rememberAgents(cl)
	return name, nil
}

// adoptAgents takes over the agents a cluster that is already there has, so a
// scale counts them instead of starting others beside them. A stopped one is
// switched back on; one that will not start is removed, and the scale that
// follows makes another.
func (e *Engine) adoptAgents(ctx context.Context, cl *Cluster) error {
	all, err := e.docker.List(ctx, docker.LabelRole+"=agent")
	if err != nil {
		return fmt.Errorf("listing the cluster's agents: %w", err)
	}
	cl.Agents = nil
	for _, a := range all {
		if !strings.EqualFold(a.Labels[docker.LabelResource], cl.ResourceID) {
			continue
		}
		if !a.Running && e.docker.Start(ctx, a.Name) != nil {
			if err := e.docker.Remove(ctx, a.Name); err != nil {
				return fmt.Errorf("removing agent %s: %w", a.Name, err)
			}
			continue
		}
		cl.Agents = append(cl.Agents, a.Name)
	}
	sortAgents(cl.Agents)
	e.rememberAgents(cl)
	return nil
}

// rememberAgents writes the agent list into the registry, which hands out
// copies -- so a scale that only changed the caller's own cluster would be
// invisible to everything that later asks how many nodes there are.
//
// Inside the loops rather than once at the end, because a scale that fails
// half way has really started or removed those containers: the registry
// has to match the world even when the call returns an error.
func (e *Engine) rememberAgents(cl *Cluster) {
	agents := append([]string(nil), cl.Agents...)
	e.clusters.update(cl.ResourceID, func(stored *Cluster) { stored.Agents = agents })
}
