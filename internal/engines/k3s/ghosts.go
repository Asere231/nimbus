package k3s

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// RemoveGhostNodes deletes every Node no container of the cluster stands
// behind.
//
// Every node of a Nimbus cluster is registered by one of its containers --
// the server or an agent -- under that container's hostname (Docker's
// default, the ID's first 12 characters). A node whose name matches none
// of them is a GHOST: before 2026-12-11 a scale-down removed the agent
// container and left its Node, which k3s never deletes, so `kubectl get
// nodes` listed it NotReady for good (measured on AKS, 2026-12-11), and a
// later wait for N registered nodes counted it as joined.
//
// A STOPPED container still counts as standing behind its node: it is
// still the cluster's, and a delete or a scale removes the two together.
// A container that has gone entirely is what makes a node a ghost. Any
// other failure to read a container's hostname abandons the cleanup,
// because a hostname missing from the set would make that container's own
// live node look like a ghost.
//
// The one node this would delete wrongly is one registered by something
// other than a Nimbus container -- an agent somebody joined by hand with
// the cluster's token -- which a local lab has no reason to do. Recorded,
// not guarded against (Bryan's choice, 2026-12-11).
func (e *Engine) RemoveGhostNodes(ctx context.Context, cl *Cluster) error {
	behind := map[string]bool{}
	for _, name := range append([]string{cl.Container}, cl.Agents...) {
		c, err := e.docker.Inspect(ctx, name)
		var nf *docker.NotFoundError
		switch {
		case errors.As(err, &nf):
			continue
		case err != nil:
			return fmt.Errorf("reading container %s: %w", name, err)
		case c.Hostname == "":
			return fmt.Errorf("container %s reports no hostname, so its node cannot be told from a ghost", name)
		}
		behind[c.Hostname] = true
	}
	out, err := e.docker.Exec(ctx, cl.Container, "kubectl", "get", "nodes", "-o", "name")
	if err != nil {
		return fmt.Errorf("listing nodes: %w", err)
	}
	for _, line := range strings.Fields(string(out)) {
		node := strings.TrimPrefix(line, "node/")
		if node == "" || behind[node] {
			continue
		}
		if _, err := e.docker.Exec(ctx, cl.Container,
			"kubectl", "delete", "node", node, "--ignore-not-found", "--wait=false"); err != nil {
			return fmt.Errorf("deleting ghost node %s: %w", node, err)
		}
	}
	return nil
}
