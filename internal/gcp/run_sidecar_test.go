package gcp

import (
	"testing"
)

// Cloud Run runs every container in the template too.
//
// The engine gained sidecars for Azure Container Apps, and Cloud Run
// shares that engine -- so leaving GCP unwired would mean one cloud had
// the feature and the other did not, for no reason but the wiring. Cloud
// Run's own shape differs from Azure's only in spelling: the containers
// live under template.containers either way, and its env is the same list
// of {name, value}.
func TestCloudRunReadsEveryContainerAsASidecar(t *testing.T) {
	s := newTestServer(t)
	spec := s.instanceSpec("id", "web", "web-1", asRead(map[string]any{"containers": []any{
		map[string]any{"name": "shipper", "image": "busybox", "command": []any{"/bin/sh"}, "args": []any{"-c", "sleep 1"}, "dependsOn": []any{"cache"}},
		map[string]any{"name": "main", "image": "gcr.io/x/web", "ports": []any{map[string]any{"containerPort": 81}}},
		map[string]any{"name": "cache", "image": "redis:alpine", "env": []any{map[string]any{"name": "REDIS_PORT", "value": "6379"}}},
	}}))
	if spec.Image != "gcr.io/x/web" || spec.ContainerPort != 81 {
		t.Errorf("the container with the port gets the requests, and not %q on %d", spec.Image, spec.ContainerPort)
	}
	if len(spec.Sidecars) != 2 {
		t.Fatalf("expected two sidecars, got %+v", spec.Sidecars)
	}
	first, second := spec.Sidecars[0], spec.Sidecars[1]
	if first.Name != "cache" || first.Image != "redis:alpine" || first.Env["REDIS_PORT"] != "6379" || first.Env["K_SERVICE"] != "web" {
		t.Errorf("the one the other depends on comes first: %+v", first)
	}
	if len(second.Command) != 1 || second.Args[1] != "sleep 1" {
		t.Errorf("a sidecar's command or args were dropped: %+v", second)
	}
	if _, has := spec.Env["REDIS_PORT"]; has {
		t.Error("the main container has a sidecar's environment")
	}
}

// A one-container service has no sidecars, and a template with no containers
// yields nothing rather than panicking.
func TestASingleContainerServiceHasNoSidecars(t *testing.T) {
	s := newTestServer(t)
	for _, tmpl := range []map[string]any{nil, {"containers": []any{map[string]any{"image": "gcr.io/x/web"}}}} {
		if got := s.instanceSpec("id", "web", "web-1", tmpl); len(got.Sidecars) != 0 {
			t.Errorf("expected no sidecars, got %+v", got.Sidecars)
		}
	}
}
