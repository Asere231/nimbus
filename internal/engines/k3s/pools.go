package k3s

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Node pools: a cluster whose nodes are not all alike.
//
// The server container is a node too, and cannot be started or stopped to
// size a pool, so it is lent to one: a pool of three is the server and two
// agents. Its pool changes when the one it was in goes. A pool that says Own
// never gets it, because its nodes are kept for particular pods.
//
// Which pool a node is in is written on the Node, for the server and for
// agents an older Nimbus started, and on an agent's container, for the moment
// between its start and that note.

// Pool is a set of nodes that are alike.
type Pool struct {
	Name   string
	Nodes  int
	Labels map[string]string
	Taints []Taint
	Own    bool
}

// Taint is one, with Kubernetes' own names for the effects.
type Taint struct {
	Key    string `json:"key"`
	Value  string `json:"value,omitempty"`
	Effect string `json:"effect"`
}

const (
	poolAnnotation    = "nimbus.localhost/pool"
	appliedAnnotation = "nimbus.localhost/pool-settings"
)

// agentArgs has an agent register with its taints already on. Set afterwards,
// they would come too late for the pods scheduled in between. Its labels can
// wait, and have to: the kubelet refuses to start with one in kubernetes.io.
func (p Pool) agentArgs() (args []string) {
	for _, t := range p.Taints {
		args = append(args, "--node-taint", t.Key+"="+t.Value+":"+t.Effect)
	}
	return args
}

// ScalePools brings a cluster to the pools want says, asked for when its turn
// comes (see Scale), and waits until every node has joined and carries its
// pool's labels and taints.
func (e *Engine) ScalePools(ctx context.Context, id string, want func() []Pool) error {
	return e.inTurn(ctx, id, func(ctx context.Context, cl *Cluster) error { return e.toPools(ctx, cl, want()) })
}

func (e *Engine) toPools(ctx context.Context, cl *Cluster, pools []Pool) error {
	// An API server that does not answer cannot be told what its nodes are,
	// but the containers that are to go can still go: a deleted pool must not
	// leave any behind.
	nodes, unread := e.nodes(ctx, cl)
	hosts := map[string]string{} // container to Node name
	poolOf := func(container string) (string, error) {
		c, err := e.docker.Inspect(ctx, container)
		if err != nil {
			return "", fmt.Errorf("reading container %s: %w", container, err)
		}
		hosts[container] = c.Hostname
		if noted, ok := nodes[c.Hostname].Metadata.Annotations[poolAnnotation]; ok {
			return noted, nil
		}
		return c.Labels[docker.LabelPool], nil
	}

	// Who has the server: the pool it was in, or else the first that may.
	lent, err := poolOf(cl.Container)
	if err != nil {
		return err
	}
	mayHave := func(p Pool) bool { return !p.Own && p.Nodes > 0 }
	if !slices.ContainsFunc(pools, func(p Pool) bool { return mayHave(p) && p.Name == lent }) {
		lent = ""
		if i := slices.IndexFunc(pools, mayHave); i >= 0 {
			lent = pools[i].Name
		}
	}

	have, spare, gone := map[string][]string{}, []string{}, []string{}
	for _, agent := range cl.Agents {
		name, err := poolOf(agent)
		if err != nil {
			return err
		}
		switch {
		case name == "": // from before a cluster had pools
			spare = append(spare, agent)
		case slices.ContainsFunc(pools, func(p Pool) bool { return p.Name == name }):
			have[name] = append(have[name], agent)
		default:
			gone = append(gone, agent)
		}
	}
	members := map[string]Pool{cl.Container: {}}
	for _, p := range pools {
		need := max(p.Nodes, 0)
		if p.Name == lent {
			members[cl.Container] = p
			need--
		}
		mine := have[p.Name]
		if len(mine) > need {
			gone, mine = append(gone, mine[need:]...), mine[:need]
		}
		for len(mine) < need {
			if len(spare) > 0 && !p.Own {
				mine, spare = append(mine, spare[0]), spare[1:]
				continue
			}
			if unread != nil {
				break
			}
			agent, err := e.addAgent(ctx, cl, p)
			if err != nil {
				return err
			}
			mine = append(mine, agent)
		}
		for _, agent := range mine {
			members[agent] = p
		}
	}
	gone = append(gone, spare...)
	sortAgents(gone)
	remove := func() (failed error) {
		for _, agent := range slices.Backward(gone) { // newest first
			failed = errors.Join(failed, e.removeAgent(ctx, cl, agent))
		}
		return failed
	}
	if unread != nil {
		return errors.Join(remove(), unread)
	}

	for container, pool := range members {
		if hosts[container] == "" {
			c, err := e.docker.Inspect(ctx, container)
			if err != nil {
				return fmt.Errorf("reading container %s: %w", container, err)
			}
			hosts[container] = c.Hostname
		}
		if err := e.settleNode(ctx, cl, hosts[container], pool); err != nil {
			return err
		}
	}
	// Last, so that what is drained has somewhere to go.
	if err := remove(); err != nil {
		return err
	}
	if err := e.RemoveGhostNodes(ctx, cl); err != nil {
		log.Printf("nimbus: cluster %s: removing ghost nodes: %v", cl.Name, err)
	}
	return nil
}

type node struct {
	Metadata struct {
		Name            string            `json:"name"`
		ResourceVersion string            `json:"resourceVersion"`
		Labels          map[string]string `json:"labels"`
		Annotations     map[string]string `json:"annotations"`
	} `json:"metadata"`
	Spec struct {
		Taints []Taint `json:"taints"`
	} `json:"spec"`
}

func (e *Engine) nodes(ctx context.Context, cl *Cluster) (map[string]node, error) {
	var list struct {
		Items []node `json:"items"`
	}
	if err := e.Call(ctx, cl, "GET", "/api/v1/nodes", nil, &list); err != nil {
		return nil, fmt.Errorf("listing nodes: %w", err)
	}
	out := map[string]node{}
	for _, n := range list.Items {
		out[n.Metadata.Name] = n
	}
	return out, nil
}

// settings is what a pool put on a node, kept on it so that a change takes off
// only what the pool put there and leaves what somebody added with kubectl.
type settings struct {
	Labels map[string]string `json:"labels,omitempty"`
	Taints []Taint           `json:"taints,omitempty"`
}

// settleNode waits for a node to join, and gives it its pool's labels and
// taints in place of any other's.
func (e *Engine) settleNode(ctx context.Context, cl *Cluster, name string, p Pool) error {
	ctx, cancel := e.untilClosing(ctx)
	defer cancel()
	deadline := time.Now().Add(e.cfg.Timeout)
	for {
		nodes, err := e.nodes(ctx, cl)
		if n, ok := nodes[name]; err == nil && ok {
			patch := n.settle(p)
			if patch == nil {
				return nil
			}
			err = e.Call(ctx, cl, "PATCH", "/api/v1/nodes/"+name, patch, nil)
			var refused *APIError
			switch {
			case err == nil:
				return nil
			case errors.As(err, &refused) && refused.Status != http.StatusConflict && refused.Status < 500:
				return fmt.Errorf("setting the labels and taints of node %s: %w", name, err)
			}
		}
		if err := e.ended(ctx, cl); err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("node %s of %s did not join within %s; check `docker logs %s`", name, cl.Name, e.cfg.Timeout, cl.Container)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// settle is the change that puts a node in a pool, or nil when there is none.
// It names the version it was worked out from: a taint list is replaced whole,
// and Kubernetes itself takes its not-ready taint off about now.
func (n node) settle(p Pool) map[string]any {
	var old settings
	_ = json.Unmarshal([]byte(n.Metadata.Annotations[appliedAnnotation]), &old)
	labels := map[string]any{}
	for k := range old.Labels {
		if _, still := p.Labels[k]; !still {
			labels[k] = nil
		}
	}
	for k, v := range p.Labels {
		if have, ok := n.Metadata.Labels[k]; !ok || have != v {
			labels[k] = v
		}
	}
	same := func(a Taint) func(Taint) bool {
		return func(b Taint) bool { return a.Key == b.Key && a.Effect == b.Effect }
	}
	taints := []Taint{}
	for _, t := range n.Spec.Taints {
		if !slices.ContainsFunc(old.Taints, same(t)) && !slices.ContainsFunc(p.Taints, same(t)) {
			taints = append(taints, t)
		}
	}
	taints = append(taints, p.Taints...)
	noted, _ := json.Marshal(settings{Labels: p.Labels, Taints: p.Taints})
	if len(labels) == 0 && n.Metadata.Annotations[poolAnnotation] == p.Name && maps.Equal(old.Labels, p.Labels) && slices.Equal(old.Taints, p.Taints) &&
		len(taints) == len(n.Spec.Taints) {
		return nil
	}
	return map[string]any{
		"metadata": map[string]any{
			"resourceVersion": n.Metadata.ResourceVersion, "labels": labels,
			"annotations": map[string]any{poolAnnotation: p.Name, appliedAnnotation: string(noted)},
		},
		"spec": map[string]any{"taints": taints},
	}
}

// APIError is a refusal by a cluster's API server.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return e.Message }

// Call makes one request of a cluster's API server. A PATCH is a merge patch,
// unless the path names another kind in "?patch=".
func (e *Engine) Call(ctx context.Context, cl *Cluster, method, path string, body, out any) error {
	client := e.APIClient(cl)
	if client == nil {
		return fmt.Errorf("cluster %s is not ready", cl.Name)
	}
	kind := "application/json"
	if method == "PATCH" {
		kind = "application/merge-patch+json"
	}
	if p, ok := strings.CutSuffix(path, "?patch=strategic"); ok {
		path, kind = p, "application/strategic-merge-patch+json"
	}
	var send io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		send = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, fmt.Sprintf("https://127.0.0.1:%d%s", cl.Port, path), send)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", kind)
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	if res.StatusCode >= 300 {
		var said struct{ Message string }
		_ = json.Unmarshal(raw, &said)
		if said.Message == "" {
			said.Message = res.Status
		}
		return &APIError{Status: res.StatusCode, Message: said.Message}
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}
