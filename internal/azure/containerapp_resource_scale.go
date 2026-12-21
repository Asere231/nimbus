package azure

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// cpu and memory scale rules (2026-12-20).
//
// KEDA's cpu and memory scalers, read 2026-12-20: metadata type is
// Utilization, "the average of the resource metric across all relevant pods,
// represented as a percentage of the requested value", or AverageValue, "the
// target value of the average of the metric across all relevant pods
// (quantity)"; value is the target. Neither scales to zero. The count is the
// HorizontalPodAutoscaler's: ceil(current replicas * average use / target).
//
// The use is what `docker stats` reads of each replica's main container.
// Container Apps' own example is {"type": "cpu", "metadata": {"type":
// "Utilization", "value": "50"}}.
//
// Nimbus's own readings: what a container requested is its template's
// resources.cpu and resources.memory, 0.5 cores and 1Gi when none is given
// (Container Apps' smallest consumption pair); a sidecar's use is not
// counted, as the rule is about the app's container.

type resourceTarget struct {
	utilization bool
	value       float64 // percent, or cores, or bytes
}

func readResourceTarget(rule appRule) (resourceTarget, error) {
	meta, _ := rule.custom["metadata"].(map[string]any)
	raw := str(meta["value"])
	var out resourceTarget
	switch strings.ToLower(str(meta["type"])) {
	case "utilization":
		out.utilization = true
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || v <= 0 {
			return out, fmt.Errorf("needs a value above 0 for Utilization, a percentage; got %q", raw)
		}
		out.value = v
	case "averagevalue":
		v, err := parseQuantity(raw)
		if err != nil || v <= 0 {
			return out, fmt.Errorf("needs a quantity above 0 for AverageValue, such as 500m or 256Mi; got %q", raw)
		}
		out.value = v
	default:
		return out, fmt.Errorf("needs metadata type Utilization or AverageValue; got %q", str(meta["type"]))
	}
	return out, nil
}

// parseQuantity reads a Kubernetes quantity: 500m, 0.5, 256Mi, 1Gi, 2G.
func parseQuantity(v string) (float64, error) {
	v = strings.TrimSpace(v)
	for _, u := range []struct {
		suffix string
		mult   float64
	}{{"Ki", 1 << 10}, {"Mi", 1 << 20}, {"Gi", 1 << 30}, {"Ti", 1 << 40},
		{"m", 1e-3}, {"k", 1e3}, {"K", 1e3}, {"M", 1e6}, {"G", 1e9}, {"T", 1e12}} {
		if strings.HasSuffix(v, u.suffix) {
			n, err := strconv.ParseFloat(strings.TrimSuffix(v, u.suffix), 64)
			return n * u.mult, err
		}
	}
	return strconv.ParseFloat(v, 64)
}

// requested is what the app's container asked for of a resource.
func requested(props map[string]any, kind string) float64 {
	tpl, _ := props["template"].(map[string]any)
	cs, _ := tpl["containers"].([]any)
	var res map[string]any
	if len(cs) > 0 {
		c, _ := cs[0].(map[string]any)
		res, _ = c["resources"].(map[string]any)
	}
	if kind == "cpu" {
		if n, ok := res["cpu"].(float64); ok && n > 0 {
			return n
		}
		if n, err := parseQuantity(str(res["cpu"])); err == nil && n > 0 {
			return n
		}
		return 0.5
	}
	if n, err := parseQuantity(str(res["memory"])); err == nil && n > 0 {
		return n
	}
	return 1 << 30
}

// resourceAsks is a cpu or memory rule's.
func (s *Server) resourceAsks(app *core.Resource, props map[string]any, rule appRule) (asks, error) {
	target, err := readResourceTarget(rule)
	if err != nil {
		return asks{}, err
	}
	reps := s.containerAppReplicas(app, str(props["latestRevisionName"]))
	if len(reps) == 0 {
		return asks{active: true, want: 1, rule: rule.name}, nil
	}
	total := 0.0
	for _, rep := range reps {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		st, err := s.docker.Stats(ctx, rep.container)
		cancel()
		if err != nil {
			return asks{}, fmt.Errorf("reading %s: %w", rep.name, err)
		}
		if rule.is("cpu") {
			total += st.CPU
		} else {
			total += float64(st.Memory)
		}
	}
	avg := total / float64(len(reps))
	if target.utilization {
		avg = avg / requested(props, rule.kind) * 100
	}
	want := int(math.Ceil(float64(len(reps)) * avg / target.value))
	return asks{active: true, want: max(want, 1), rule: rule.name}, nil
}

// blobAsks is KEDA's azure-blob scaler (keda.sh, read 2026-12-20):
// blobContainerName, blobCount (5) blobs to a replica, activationBlobCount
// (0), blobPrefix, blobDelimiter ("/") and recursive (false), which counts
// only the blobs at the prefix's own level. globPattern is refused by name:
// its matching rules are KEDA's and Nimbus has not read them.
func (s *Server) blobAsks(app *core.Resource, props map[string]any, rule appRule) (asks, error) {
	meta, _ := rule.custom["metadata"].(map[string]any)
	if str(meta["globPattern"]) != "" {
		return asks{}, fmt.Errorf("Nimbus does not read globPattern; use blobPrefix")
	}
	target, err := ruleNumber(meta, "blobCount", 5)
	if err != nil {
		return asks{}, err
	}
	if target < 1 {
		return asks{}, fmt.Errorf("blobCount is %d, and has to be at least 1", target)
	}
	activation, err := ruleNumber(meta, "activationBlobCount", 0)
	if err != nil {
		return asks{}, err
	}
	account, err := s.ruleAccount(app, props, rule.custom, meta)
	if err != nil {
		return asks{}, err
	}
	acct := s.storage.Store().Account(account)
	if acct == nil {
		return asks{}, fmt.Errorf("there is no storage account '%s' here, and Nimbus reads no other", account)
	}
	name := str(meta["blobContainerName"])
	c := acct.Container(name)
	if c == nil {
		return asks{}, fmt.Errorf("the storage account '%s' has no container '%s'", account, name)
	}
	prefix, delim := str(meta["blobPrefix"]), str(meta["blobDelimiter"])
	if delim == "" {
		delim = "/"
	}
	recursive := eq(str(meta["recursive"]), "true")
	n := 0
	for _, b := range c.Blobs(prefix) {
		if recursive || !strings.Contains(strings.TrimPrefix(b.Name, prefix), delim) {
			n++
		}
	}
	if n <= activation {
		return asks{}, nil
	}
	return asks{active: true, want: (n + target - 1) / target, rule: rule.name}, nil
}
