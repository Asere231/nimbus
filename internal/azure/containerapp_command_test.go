package azure

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// A container app's MAIN container runs the command and args it was given.
//
// Measured 2026-12-05 with azurerm 4.x and four apps on nginx:alpine, each
// of which was meant to write its own page before starting nginx: with
// `command` only, `args` only, both, and neither, every container's
// `docker inspect` Cmd was nginx's own ["nginx","-g","daemon off;"] and
// every app served nginx's default page -- and the plan after the apply
// was clean, so nothing said the configuration had been dropped. Sidecars
// had their command and args from the start (containerAppSidecars); the
// main container was built without them.
//
// Since 2026-12-11 `command` REPLACES the image's ENTRYPOINT, which is
// Microsoft's definition ("Equivalent to Docker's entrypoint field"): the
// engine passes command[0] as --entrypoint and the rest of the command,
// then args, after the image. `args` alone keeps the image's ENTRYPOINT.
// The run is described by what docker would execute: the entrypoint (if
// replaced) followed by the arguments.

const cmdAppID = "/subscriptions/0/resourceGroups/rg/providers/Microsoft.App/containerApps/cmd"

// provisionedRun provisions a container app from a template against the
// Fake and returns the docker run options of the container running image.
// The readiness probe cannot succeed against the Fake, so the provision's
// own error is expected and ignored: what is under test is what was RUN.
func provisionedRun(t *testing.T, containers []any, image string) docker.RunOptions {
	t.Helper()
	bus := core.NewBus(100)
	store, _ := core.NewStore(bus, "")
	s := New(Config{PublicURL: "https://localhost:4701", ClusterTimeout: 100 * time.Millisecond}, store, bus)
	f := docker.NewFakeFor(t)
	f.Images["nginx:alpine"] = true
	f.Images["redis:alpine"] = true
	s.useDocker(f)

	tgt, ok := parseTarget(cmdAppID)
	if !ok {
		t.Fatal("could not parse the app id")
	}
	body := map[string]any{"properties": map[string]any{
		"template":      map[string]any{"containers": containers},
		"configuration": map[string]any{"ingress": map[string]any{"targetPort": float64(80)}},
	}}
	store.Put(&core.Resource{Cloud: "azure", ID: cmdAppID, Body: []byte(`{}`)})
	_ = provisionContainerApp(s, tgt, body)

	for _, c := range f.Containers() {
		if c.Image == image {
			opts, ok := f.LastRunOptionsFor(c.Name)
			if !ok {
				t.Fatalf("no run options for %s", c.Name)
			}
			return opts
		}
	}
	t.Fatalf("no container ran %s: %v", image, f.Containers())
	return docker.RunOptions{}
}

// executed is the command line docker runs in place of the image's own:
// the replaced entrypoint, if any, then the arguments.
func executed(opts docker.RunOptions) []string {
	var out []string
	if opts.Entrypoint != "" {
		out = append(out, opts.Entrypoint)
	}
	return append(out, opts.Args...)
}

func mainContainer(fields map[string]any) []any {
	c := map[string]any{"name": "main", "image": "nginx:alpine"}
	for k, v := range fields {
		c[k] = v
	}
	return []any{c}
}

func TestAContainerAppsMainContainerRunsItsCommandAndArgs(t *testing.T) {
	cases := []struct {
		name   string
		fields map[string]any
		want   []string
	}{
		{"command only", map[string]any{"command": []any{"sleep", "3600"}},
			[]string{"sleep", "3600"}},
		{"args only", map[string]any{"args": []any{"nginx", "-g", "daemon off; error_log stderr;"}},
			[]string{"nginx", "-g", "daemon off; error_log stderr;"}},
		{"command and args", map[string]any{"command": []any{"sh", "-c"}, "args": []any{"exec sleep 3600"}},
			[]string{"sh", "-c", "exec sleep 3600"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := executed(provisionedRun(t, mainContainer(c.fields), "nginx:alpine"))
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("docker run arguments = %q, want %q", got, c.want)
			}
			opts := provisionedRun(t, mainContainer(c.fields), "nginx:alpine")
			if _, hasCommand := c.fields["command"]; !hasCommand && opts.Entrypoint != "" {
				t.Errorf("args alone replaced the image's ENTRYPOINT with %q", opts.Entrypoint)
			} else if hasCommand && opts.Entrypoint == "" {
				t.Errorf("a command did not replace the image's ENTRYPOINT")
			}
		})
	}
}

// With neither, nothing is appended, so the image's own command runs --
// which is what every container app without one has always done.
func TestAContainerAppWithNoCommandRunsTheImagesOwn(t *testing.T) {
	if got := executed(provisionedRun(t, mainContainer(nil), "nginx:alpine")); len(got) != 0 {
		t.Errorf("docker run arguments = %q, want none, so the image's own command runs", got)
	}
}

// A sidecar keeps its OWN command and args, and the main container's do
// not leak into it (or the other way round).
func TestASidecarsCommandIsItsOwn(t *testing.T) {
	containers := []any{
		map[string]any{"name": "main", "image": "nginx:alpine",
			"command": []any{"sh", "-c"}, "args": []any{"exec nginx -g 'daemon off;'"}},
		map[string]any{"name": "cache", "image": "redis:alpine",
			"command": []any{"redis-server"}, "args": []any{"--port", "6380"}},
	}
	side := executed(provisionedRun(t, containers, "redis:alpine"))
	if want := []string{"redis-server", "--port", "6380"}; !reflect.DeepEqual(side, want) {
		t.Errorf("the sidecar ran %q, want %q", side, want)
	}
	main := executed(provisionedRun(t, containers, "nginx:alpine"))
	if strings.Contains(strings.Join(main, " "), "redis") {
		t.Errorf("the sidecar's command reached the main container: %q", main)
	}
}
