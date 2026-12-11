package run

import (
	"context"
	"reflect"
	"testing"
)

// A container's `command` REPLACES the image's ENTRYPOINT and its `args`
// replace the image's CMD, for the main container and every sidecar.
//
// Both clouds this engine serves say so. Cloud Run's v2 Container reference
// (docs.cloud.google.com/run/docs/reference/rest/v2/Container, read
// 2026-12-11): command is the "Entrypoint array. Not executed within a
// shell. The docker image's ENTRYPOINT is used if this is not provided";
// args are the "Arguments to the entrypoint. The docker image's CMD is used
// if this is not provided." Azure Container Apps (recorded in
// docs/HANDOFF-PROMPT-SMALL-MEASUREMENTS.md): command is "Equivalent to
// Docker's entrypoint field". The engine ran `docker run IMAGE command...
// args...`, which replaces only CMD and keeps the image's ENTRYPOINT -- so
// an image whose ENTRYPOINT does not end in `exec "$@"` ran its own program
// with the command as arguments. Docker's --entrypoint takes one string, so
// command[0] goes there and the rest of command leads the arguments.
func TestCommandReplacesTheEntrypointAndArgsTheCmd(t *testing.T) {
	for _, c := range []struct {
		name       string
		command    []string
		args       []string
		entrypoint string
		wantArgs   []string
	}{
		{"command only", []string{"sleep", "3600"}, nil, "sleep", []string{"3600"}},
		{"command and args", []string{"sh", "-c"}, []string{"exec sleep 3600"}, "sh", []string{"-c", "exec sleep 3600"}},
		{"args only: the image's ENTRYPOINT stays", nil, []string{"-g", "daemon off;"}, "", []string{"-g", "daemon off;"}},
		{"neither", nil, nil, "", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, f := newTestEngine(t)
			f.Images["redis:alpine"] = true
			svc := &Service{ResourceID: "svc/" + c.name, Name: "svc", Image: "nginx:alpine",
				Command: c.command, Args: c.args,
				Sidecars: []Sidecar{{Name: "cache", Image: "redis:alpine", Command: c.command, Args: c.args}}}
			_ = e.Start(context.Background(), svc)
			if len(f.Runs) < 2 {
				t.Fatalf("started %d containers, want the main one and its sidecar", len(f.Runs))
			}
			for _, opts := range f.Runs {
				if opts.Entrypoint != c.entrypoint {
					t.Errorf("%s: entrypoint = %q, want %q", opts.Image, opts.Entrypoint, c.entrypoint)
				}
				if len(opts.Args) == 0 && len(c.wantArgs) == 0 {
					continue
				}
				if !reflect.DeepEqual(opts.Args, c.wantArgs) {
					t.Errorf("%s: arguments = %q, want %q", opts.Image, opts.Args, c.wantArgs)
				}
			}
		})
	}
}
