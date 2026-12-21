package azure

import (
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/azure/storage"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

type storageBlob = storage.Blob

// cpu and memory rules. KEDA's cpu and memory scalers (keda.sh, read
// 2026-12-20) take metadata type Utilization -- a percentage of what each
// container requested -- or AverageValue, a quantity, and the replica count
// is the HPA's: ceil(current * average use / target). Container Apps' own
// example is {"type": "cpu", "metadata": {"type": "Utilization", "value":
// "50"}}. Until 2026-12-20 both were stored and not evaluated.

func resourceRule(kind, metric, value string) any {
	return map[string]any{"name": kind, "custom": map[string]any{"type": kind,
		"metadata": map[string]any{"type": metric, "value": value}}}
}

func withResources(cpu float64, memory string) func(map[string]any) {
	return func(props map[string]any) {
		c := props["template"].(map[string]any)["containers"].([]any)[0].(map[string]any)
		c["resources"] = map[string]any{"cpu": cpu, "memory": memory}
	}
}

// load sets every replica's reading.
func (a *scaledApp) load(st docker.Stats) {
	for _, c := range a.f.Containers() {
		if c.Running && c.Labels[docker.LabelRole] == "service" {
			a.f.SetStats(c.Name, st)
		}
	}
}

func TestACPURuleScalesOnUtilization(t *testing.T) {
	a := newScaledApp(t, scaleOf(1, 6, resourceRule("cpu", "Utilization", "50")), withResources(0.5, "1Gi"))
	// 0.5 cores asked for, 0.5 used: 100% against a target of 50, so twice
	// as many.
	a.load(docker.Stats{CPU: 0.5})
	a.want(2, "at 100% of a 50% target", 31*time.Second)
	a.load(docker.Stats{CPU: 0.25}) // 50%: as it should be
	a.want(2, "on target", 31*time.Second)
	a.load(docker.Stats{CPU: 0.05})
	a.want(2, "idle, before the scale-in window", time.Minute)
	a.want(1, "idle past the window", 5*time.Minute)
}

// With no resources in the template, a container asked for 0.5 cores.
func TestACPURuleWithNoRequestReadsHalfACore(t *testing.T) {
	a := newScaledApp(t, scaleOf(1, 6, resourceRule("cpu", "Utilization", "50")), nil)
	a.load(docker.Stats{CPU: 0.5}) // 100% of half a core
	a.want(2, "a whole half core against a 50% target", 31*time.Second)
}

func TestAMemoryRuleScalesOnAverageValue(t *testing.T) {
	a := newScaledApp(t, scaleOf(1, 6, resourceRule("memory", "AverageValue", "256Mi")), withResources(0.5, "1Gi"))
	a.load(docker.Stats{Memory: 600 << 20}) // 600Mi against 256Mi: 3
	a.want(3, "at 600Mi a replica", 31*time.Second)
}

// A rule Nimbus cannot read is refused when the app is written.
func TestABadResourceRuleIsRefused(t *testing.T) {
	srv, _ := newAppServer(t)
	mustPut(t, srv, rgPath("rg"), map[string]any{"location": "eastus"})
	mustPut(t, srv, envPath, map[string]any{"location": "eastus"})
	for name, rule := range map[string]any{
		"no type":   resourceRule("cpu", "", "50"),
		"bad type":  resourceRule("cpu", "Value", "50"),
		"bad value": resourceRule("memory", "AverageValue", "lots"),
		"zero":      resourceRule("cpu", "Utilization", "0"),
	} {
		body := containerAppBody("nginx:alpine")
		body["properties"].(map[string]any)["template"].(map[string]any)["scale"] = scaleOf(1, 3, rule)
		if code, out := do(t, srv, "PUT", appPath("web"), body); code != 400 {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
}

// An azure-blob rule. KEDA's azure-blob scaler (keda.sh, read 2026-12-20):
// blobContainerName, blobCount (5) to a replica, activationBlobCount (0),
// blobPrefix, blobDelimiter (/), and recursive (false), which counts only the
// blobs at the prefix's own level.
func blobRule(meta map[string]any) any {
	meta["blobContainerName"] = "inbox"
	return map[string]any{"name": "b", "custom": map[string]any{"type": "azure-blob", "metadata": meta,
		"auth": []any{map[string]any{"triggerParameter": "connection", "secretRef": "cs"}}}}
}

func TestABlobRuleCountsBlobs(t *testing.T) {
	a := newScaledApp(t, scaleOf(0, 6, blobRule(map[string]any{"blobCount": "1", "blobPrefix": "in/"})), nil)
	acct := a.s.storage.Store().Account("scacct")
	c, _ := acct.CreateContainer("inbox", nil, "")
	a.want(0, "no blobs", 6*time.Minute)
	for _, n := range []string{"in/1", "in/2", "in/3", "in/deep/4", "other/5"} {
		c.PutBlob(&storageBlob{Name: n, Content: []byte("x")})
	}
	a.want(3, "three at the prefix's own level, one a replica", 31*time.Second)
}

func TestARecursiveBlobRuleCountsEverythingUnderThePrefix(t *testing.T) {
	a := newScaledApp(t, scaleOf(0, 6, blobRule(map[string]any{"blobCount": "1", "blobPrefix": "in/", "recursive": "true"})), nil)
	c, _ := a.s.storage.Store().Account("scacct").CreateContainer("inbox", nil, "")
	for _, n := range []string{"in/1", "in/deep/2", "in/deep/er/3", "other/4"} {
		c.PutBlob(&storageBlob{Name: n, Content: []byte("x")})
	}
	a.want(3, "three under in/", 31*time.Second)
}

func TestABlobRuleWithAGlobIsSaidNotToBeRead(t *testing.T) {
	a := newScaledApp(t, scaleOf(1, 6, blobRule(map[string]any{"globPattern": "*.csv"})), nil)
	a.want(1, "a glob", 31*time.Second)
	if n := a.notes(); !strings.Contains(n, "globPattern") {
		t.Errorf("the glob is not named:\n%s", n)
	}
}
