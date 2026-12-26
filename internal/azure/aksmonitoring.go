package azure

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// The AKS monitoring add-on: the third source that could not reach a Log
// Analytics workspace.
//
// `addonProfiles.omsagent` with a `logAnalyticsWorkspaceResourceID` is how
// every AKS module on the registry turns on Container Insights, and it is
// the reason a workspace is created in the first place for most clusters.
// Nimbus stored the add-on profile, round-tripped it, and collected nothing
// -- so a cluster whose configuration said its logs were being gathered had
// an empty workspace, which reads as "nothing has run yet".
//
// # Where the bytes come from, and the one divergence
//
// The real oms agent runs as a DaemonSet and reads the node's container log
// FILES, which here exist only inside the k3s container and are rotated by
// the kubelet. Nimbus reads the same output through the Kubernetes API --
// `k3s.Engine.PodLogs`, the route `kubectl logs` takes -- so the bytes are
// the ones a client can check for itself. What is NOT modelled is the
// agent's own inventory tables: `KubePodInventory`, `KubeNodeInventory` and
// `Perf` need a metrics pipeline Nimbus has nothing to fill from, so they
// are absent rather than invented. `ContainerLogV2` is the table people
// actually query, and it is the one that is filled.
//
// The add-on's `enabled` flag DECIDES, which is the point of implementing
// it at all: a cluster with the profile present and disabled collects
// nothing, as in Azure.

// typeK8sPod is the type the k3s watcher mirrors a pod under. Spelled here
// rather than imported, because it is the engine's own vocabulary and the
// engine deliberately exports no cloud-facing constants -- a plugin reads
// the mirrored resources, it does not reach into the watcher.
const typeK8sPod = "Nimbus.Kubernetes/pods"

// tableContainerLog is the current Container Insights table for pod output.
// `ContainerLog` is the legacy name; V2 is what a cluster onboarded today
// writes to and what a current query reads.
const tableContainerLog = "ContainerLogV2"

// containerLogColumns is the table's own schema, fixed for the reason every
// built-in table's is: a query against a cluster that has logged nothing yet
// must be answered rather than refused for an unknown column.
var containerLogColumns = []queryColumn{
	{Name: "TimeGenerated", Type: "datetime"},
	{Name: "Computer", Type: "string"},
	{Name: "ContainerName", Type: "string"},
	{Name: "PodName", Type: "string"},
	{Name: "PodNamespace", Type: "string"},
	{Name: "LogSource", Type: "string"},
	{Name: "LogMessage", Type: "string"},
}

// aksLogInterval is how often each cluster's pods are read. The same 3
// seconds the container-app tailer uses, and for the same reason: this is
// something a person is watching.
const aksLogInterval = 3 * time.Second

// tailAKSPods streams every monitored cluster's pod output into the
// workspace its add-on names.
//
// One goroutine for all clusters rather than one each, like
// tailContainerApps: a cluster comes and goes while the server runs, so a
// goroutine per cluster would have to be started and stopped by the hooks,
// and there is nothing to gain from the concurrency when the work is a few
// HTTP reads.
func (s *Server) tailAKSPods(ctx context.Context) {
	if s.k3s == nil {
		return
	}
	// seen is the last line ingested per pod, which is how a poll with no
	// cursor avoids repeating itself. Keyed by the pod's resource id, so a
	// pod replaced under the same name starts again -- which is correct,
	// because it is a different pod with a different log.
	seen := map[string]string{}
	ticker := time.NewTicker(aksLogInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.ingestAKSLogs(ctx, seen)
		}
	}
}

// monitoredPods are the pods whose output is collected. The system namespaces'
// are not: what is asked of a workspace is what somebody's own pods wrote.
func (s *Server) monitoredPods(cluster string) []*core.Resource {
	return s.store.List(func(r *core.Resource) bool {
		return eq(r.Type, typeK8sPod) && eq(r.ParentID, cluster) && !r.System
	})
}

func (s *Server) ingestAKSLogs(ctx context.Context, seen map[string]string) {
	for _, cluster := range s.store.List(func(r *core.Resource) bool {
		return eq(r.Type, typeManagedCluster)
	}) {
		customerID := s.aksWorkspace(cluster)
		if customerID == "" {
			continue
		}
		cl := s.k3s.Get(cluster.ID)
		if cl == nil {
			continue
		}
		for _, pod := range s.monitoredPods(cluster.ID) {
			ns, name := podLocation(pod)
			if ns == "" || name == "" {
				continue
			}
			raw, err := s.k3s.PodLogs(ctx, cl, ns, name, aksLogTailLines)
			if err != nil {
				// A pod that has not started has no log yet, which is an
				// ordinary state. Skipped and retried on the next tick
				// rather than reported, or a starting cluster would fill
				// the activity feed with failures that resolve themselves.
				continue
			}
			lines := newLogLines(string(raw), seen, pod.ID)
			if len(lines) == 0 {
				continue
			}
			now := time.Now().UTC().Format(time.RFC3339)
			rows := make([]logLine, 0, len(lines))
			for _, text := range lines {
				rows = append(rows, logLine{
					Time:  now,
					Table: tableContainerLog,
					Fields: map[string]string{
						"Computer":      nodeOf(pod),
						"ContainerName": name,
						"PodName":       name,
						"PodNamespace":  ns,
						"LogSource":     "stdout",
						"LogMessage":    text,
					},
				})
			}
			s.logs.append(customerID, rows...)
		}
	}
}

// aksLogTailLines bounds one read. The API has no cursor, so every poll
// returns the tail and the caller de-duplicates; this is large enough that a
// chatty pod cannot outrun one interval and small enough that a long-running
// pod's whole history is not re-read every three seconds.
const aksLogTailLines = 200

// aksWorkspace reports the customerId a cluster's monitoring add-on names,
// or "" when it has none or the add-on is off.
//
// Azure spells the add-on key `omsagent`, and the newer `azureMonitorProfile`
// is a different mechanism (managed Prometheus, metrics rather than logs),
// so it is deliberately not read here.
func (s *Server) aksWorkspace(cluster *core.Resource) string {
	var body map[string]any
	if json.Unmarshal(cluster.Body, &body) != nil {
		return ""
	}
	props, _ := body["properties"].(map[string]any)
	addons, _ := props["addonProfiles"].(map[string]any)
	if addons == nil {
		return ""
	}
	// The key's casing varies between clients, so it is matched the way
	// ARM resolves everything else here: without regard to it.
	var profile map[string]any
	for key, raw := range addons {
		if strings.EqualFold(key, "omsagent") || strings.EqualFold(key, "omsAgent") {
			profile, _ = raw.(map[string]any)
			break
		}
	}
	if profile == nil {
		return ""
	}
	// Present and disabled collects nothing, which is the whole reason the
	// flag is read rather than the profile's mere existence. Absent is
	// treated as enabled, because azurerm sends the profile only when it
	// means to turn the add-on on.
	if enabled, ok := profile["enabled"].(bool); ok && !enabled {
		return ""
	}
	cfg, _ := profile["config"].(map[string]any)
	var wsID string
	for key, raw := range cfg {
		if strings.EqualFold(key, "logAnalyticsWorkspaceResourceID") {
			wsID = str(raw)
			break
		}
	}
	if wsID == "" {
		return ""
	}
	return s.workspaceCustomerIDFor(wsID)
}

// workspaceCustomerIDFor turns a workspace's ARM id into the customerId the
// log store is keyed by.
func (s *Server) workspaceCustomerIDFor(armID string) string {
	res, err := s.store.Get(armID)
	if err != nil {
		return ""
	}
	var body map[string]any
	if json.Unmarshal(res.Body, &body) != nil {
		return ""
	}
	props, _ := body["properties"].(map[string]any)
	return strings.ToLower(str(props["customerId"]))
}

// podLocation reads a mirrored pod's namespace and name.
func podLocation(pod *core.Resource) (namespace, name string) {
	var body map[string]any
	if json.Unmarshal(pod.Body, &body) != nil {
		return "", ""
	}
	ns := str(body["namespace"])
	if ns == "" {
		props, _ := body["properties"].(map[string]any)
		ns = str(props["namespace"])
	}
	return ns, pod.Name
}

func nodeOf(pod *core.Resource) string {
	var body map[string]any
	if json.Unmarshal(pod.Body, &body) != nil {
		return ""
	}
	props, _ := body["properties"].(map[string]any)
	return str(props["node"])
}

// newLogLines returns the lines after the last one already ingested.
//
// Comparing on the last LINE rather than on a timestamp, which is the rule
// the container-app tailer arrived at the hard way: the API's `sinceTime` is
// second-granular and a busy container writes several lines in one second,
// so a timestamp cursor drops or repeats them.
func newLogLines(text string, seen map[string]string, key string) []string {
	if last := seen[key]; last != "" {
		if i := strings.LastIndex(text, last); i >= 0 {
			text = text[i+len(last):]
		}
	}
	var out []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		out = append(out, line)
	}
	if len(out) > 0 {
		seen[key] = out[len(out)-1]
	}
	return out
}
