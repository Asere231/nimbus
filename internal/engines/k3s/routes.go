package k3s

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

// A cloud's metadata server is at 169.254.169.254 port 80, and what a pod is
// told there depends on which pod asks. Real GKE has a server on every node
// that catches the connection. Here each node's own packet filter does: k3s
// brings iptables, and a pod is known to it by its address. The connection
// goes to a port of this machine, one for each identity, so whoever listens
// there knows who asks, whatever Docker does to the address on the way.
//
// Measured 2026-12-24 on k3s v1.34.12 in Docker Desktop.

const metadataChain = "NIMBUS-METADATA"

// RouteMetadata sends what the pods of a cluster ask of the metadata address
// to ports of this machine, each pod by its address. A pod with no port is not
// answered at all: a new pod may ask before its address is known here, and TCP
// asks again a second later, where Google's Python library takes any answer
// that is not a metadata server's for there being none. A nil byPod turns it
// off. A node that has these routes already is left alone.
func (e *Engine) RouteMetadata(ctx context.Context, id string, byPod map[string]int) error {
	script := metadataRoutes(byPod)
	var errs []error
	for _, node := range e.NodeContainers(id) {
		e.routesMu.Lock()
		same := e.routes[node] == script
		e.routesMu.Unlock()
		if same {
			continue
		}
		if out, err := e.docker.Exec(ctx, node, "sh", "-c", script); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w %s", node, err, strings.TrimSpace(string(out))))
			continue
		}
		e.routesMu.Lock()
		if e.routes == nil {
			e.routes = map[string]string{}
		}
		e.routes[node] = script
		e.routesMu.Unlock()
	}
	return errors.Join(errs...)
}

// forgetRoutes is for a container that is gone: the next one of its name has no
// routes yet.
func (e *Engine) forgetRoutes(node string) {
	e.routesMu.Lock()
	defer e.routesMu.Unlock()
	delete(e.routes, node)
}

// NodeContainers is a cluster's nodes, the server first. There are none while
// they change: nothing may run in one that starts (waitReady).
func (e *Engine) NodeContainers(id string) []string {
	cl := e.Get(id)
	if cl == nil || e.Changing(id) {
		return nil
	}
	return append([]string{cl.Container}, cl.Agents...)
}

// metadataRoutes is the script a node runs. The rules are replaced in one
// step, so there is no moment without them. The address of this machine is the
// one Docker gave the node for host.docker.internal. What is to be dropped is
// dropped in mangle's FORWARD, which is after nat's PREROUTING has sent the
// known pods elsewhere and before k3s's own rules accept anything.
func metadataRoutes(byPod map[string]int) string {
	pods := make([]string, 0, len(byPod))
	for ip := range byPod {
		pods = append(pods, ip)
	}
	sort.Strings(pods)
	const to = "-d 169.254.169.254/32 -p tcp --dport 80"
	var b strings.Builder
	b.WriteString(`IP=$(awk '$2=="host.docker.internal" && $1!~/:/{print $1;exit}' /etc/hosts)
[ -n "$IP" ] || { echo "no address for host.docker.internal"; exit 1; }
chain() {
  iptables -w -t $1 -N ` + metadataChain + ` 2>/dev/null
  iptables -w -t $1 -C $2 ` + to + ` -j ` + metadataChain + ` 2>/dev/null || iptables -w -t $1 -I $2 1 ` + to + ` -j ` + metadataChain + ` || exit 1
}
chain nat PREROUTING
chain mangle FORWARD
iptables-restore -w --noflush <<END
*nat
-F ` + metadataChain + "\n")
	for _, ip := range pods {
		fmt.Fprintf(&b, "-A %s -s %s/32 -p tcp -j DNAT --to-destination $IP:%d\n", metadataChain, ip, byPod[ip])
	}
	b.WriteString("COMMIT\n*mangle\n-F " + metadataChain + "\n")
	if byPod != nil {
		b.WriteString("-A " + metadataChain + " -j DROP\n")
	}
	b.WriteString("COMMIT\nEND\n")
	return b.String()
}

// NameMetadata has the cluster's DNS answer names with the metadata address.
// It does so once: k3s's CoreDNS reads the ConfigMap when it starts, and
// otherwise up to minutes later, so it is started again.
func (e *Engine) NameMetadata(ctx context.Context, id string, names ...string) error {
	cl := e.Get(id)
	if cl == nil {
		return nil
	}
	hosts := ""
	for _, name := range names {
		hosts += "    169.254.169.254 " + name + "\n"
	}
	err := e.Call(ctx, cl, http.MethodPost, "/api/v1/namespaces/kube-system/configmaps", map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": "coredns-custom"},
		"data": map[string]any{"nimbus-metadata.server": strings.Join(names, " ") + " {\n  hosts {\n" + hosts + "  }\n}\n"},
	}, nil)
	var said *APIError
	if errors.As(err, &said) && said.Status == http.StatusConflict {
		return nil
	}
	if err != nil {
		return err
	}
	return e.Call(ctx, cl, http.MethodDelete, "/api/v1/namespaces/kube-system/pods?labelSelector=k8s-app%3Dkube-dns", nil, nil)
}

// LabelNodes puts a label on every node that does not have it.
func (e *Engine) LabelNodes(ctx context.Context, id, key, value string) error {
	cl := e.Get(id)
	if cl == nil {
		return nil
	}
	var list struct {
		Items []struct {
			Metadata struct {
				Name   string            `json:"name"`
				Labels map[string]string `json:"labels"`
			} `json:"metadata"`
		} `json:"items"`
	}
	if err := e.Call(ctx, cl, http.MethodGet, "/api/v1/nodes", nil, &list); err != nil {
		return err
	}
	var errs []error
	for _, n := range list.Items {
		if n.Metadata.Labels[key] != value {
			errs = append(errs, e.Call(ctx, cl, http.MethodPatch, "/api/v1/nodes/"+n.Metadata.Name,
				map[string]any{"metadata": map[string]any{"labels": map[string]any{key: value}}}, nil))
		}
	}
	return errors.Join(errs...)
}

// PodIdentity is which service account a pod is.
type PodIdentity struct {
	IP, Namespace, ServiceAccount string
}

// PodIdentities lists the pods of a cluster that have an address of their own
// and have not ended.
func (e *Engine) PodIdentities(ctx context.Context, id string) ([]PodIdentity, error) {
	cl := e.Get(id)
	if cl == nil {
		return nil, fmt.Errorf("cluster %s is not here", id)
	}
	var list struct {
		Items []struct {
			Metadata struct {
				Namespace string `json:"namespace"`
			} `json:"metadata"`
			Spec struct {
				ServiceAccountName string `json:"serviceAccountName"`
				HostNetwork        bool   `json:"hostNetwork"`
			} `json:"spec"`
			Status struct {
				Phase string `json:"phase"`
				PodIP string `json:"podIP"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := e.Call(ctx, cl, http.MethodGet, "/api/v1/pods", nil, &list); err != nil {
		return nil, err
	}
	var out []PodIdentity
	for _, p := range list.Items {
		if p.Status.PodIP == "" || p.Spec.HostNetwork || p.Status.Phase == "Succeeded" || p.Status.Phase == "Failed" {
			continue
		}
		out = append(out, PodIdentity{IP: p.Status.PodIP, Namespace: p.Metadata.Namespace, ServiceAccount: p.Spec.ServiceAccountName})
	}
	return out, nil
}
