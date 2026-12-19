package gcp

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/run"
)

// A Cloud Run service or a Cloud Function still STARTING when Nimbus shuts
// down leaves nothing behind.
//
// Measured 2026-12-05 against a scratch server without --persist:
//   - a google_cloud_run_v2_service running `sleep 3600` (google provider
//     6.x) stays in the readiness probe, and a SIGTERM while it was there
//     left `nimbus-run-slow-...` Up after Nimbus had exited;
//   - `gcloud functions deploy --gen2` (gcloud 592.0.0) of a function whose
//     module sleeps at import left `nimbus-gcf-slowfn-...` Up AND its
//     built image `nimbus-gcf-slowfn-...:latest`.
//
// The run engine registers a service only once it answers, and Shutdown
// stopped registered services one by one, so a start in flight was in
// nobody's list. Both engines now go through the engine's own Shutdown,
// as Azure's function apps already did.

// enteredFake is the Docker Fake, reporting each Run as it is ENTERED --
// before BlockRun holds it -- so a test knows a start is in flight rather
// than guessing from timing.
type enteredFake struct {
	*docker.Fake
	entered chan string
}

func (e enteredFake) Run(ctx context.Context, opts docker.RunOptions) (string, error) {
	select {
	case e.entered <- opts.Name:
	default:
	}
	return e.Fake.Run(ctx, opts)
}

func shutdownServer(t *testing.T, keep bool, d docker.Client) *Server {
	t.Helper()
	bus := core.NewBus(100)
	store, _ := core.NewStore(bus, "")
	s := New(Config{PublicURL: base, KeepClusters: keep, ClusterTimeout: 2 * time.Second}, store, bus)
	s.UseDocker(d)
	return s
}

// engines are the two run engines the GCP server owns, by what they serve.
func engines(s *Server) map[string]*run.Engine {
	return map[string]*run.Engine{"Cloud Run": s.services, "Cloud Functions": s.functions}
}

func TestAServiceStillStartingAtShutdownLeavesNothing(t *testing.T) {
	for _, name := range []string{"Cloud Run", "Cloud Functions"} {
		t.Run(name, func(t *testing.T) {
			f := docker.NewFakeFor(t)
			f.Images["nginx:alpine"] = true
			f.BlockRun = make(chan struct{})
			ef := enteredFake{Fake: f, entered: make(chan string, 8)}
			s := shutdownServer(t, false, ef)
			e := engines(s)[name]

			svc := &run.Service{ResourceID: "projects/nimbus-local/locations/us-central1/x/slow",
				Name: "slow", Image: "nginx:alpine", ContainerPort: 80}
			s.store.Put(&core.Resource{Cloud: "gcp", ID: svc.ResourceID, Body: []byte(`{}`)})
			started := make(chan error, 1)
			go func() { started <- e.Start(context.Background(), svc) }()
			select {
			case <-ef.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("the start never reached docker run")
			}

			shut := make(chan struct{})
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				s.Shutdown(ctx)
				close(shut)
			}()
			select {
			case <-shut:
				t.Fatalf("Shutdown returned while a %s start was still in docker run", name)
			case <-time.After(200 * time.Millisecond):
			}
			close(f.BlockRun)
			select {
			case <-shut:
			case <-time.After(5 * time.Second):
				t.Fatal("Shutdown did not return once the start in flight had finished")
			}

			if err := <-started; err == nil || !strings.Contains(err.Error(), "shutting down") {
				t.Errorf("the interrupted start = %v, want an error saying Nimbus is shutting down", err)
			}
			if left := f.Containers(); len(left) != 0 {
				t.Errorf("containers left when Shutdown returned: %v", left)
			}
		})
	}
}

// A service that had already started is still stopped, with the image
// Nimbus built for it; with --persist it stays, for the next start to
// adopt.
func TestShutdownStopsStartedServicesUnlessPersisting(t *testing.T) {
	for _, keep := range []bool{false, true} {
		t.Run(fmt.Sprintf("persist=%v", keep), func(t *testing.T) {
			ctx := context.Background()
			f := docker.NewFakeFor(t)
			s := shutdownServer(t, keep, f)

			const fnImage = "nimbus-gcf-hello-aaaa:latest"
			if err := f.Build(ctx, t.TempDir(), fnImage); err != nil {
				t.Fatal(err)
			}
			put := func(e *run.Engine, name, image, buildDir string) {
				t.Helper()
				if _, err := f.Run(ctx, docker.RunOptions{Name: name, Image: image,
					Labels: map[string]string{docker.LabelRole: e.Role()}}); err != nil {
					t.Fatal(err)
				}
				e.Put(&run.Service{ResourceID: "projects/p/" + name, Name: name, Image: image,
					BuildDir: buildDir, Container: name})
			}
			put(s.services, "nimbus-run-web-bbbb", "nginx:alpine", "")
			put(s.functions, "nimbus-gcf-hello-aaaa", fnImage, t.TempDir())

			s.Shutdown(ctx)

			left := f.Containers()
			image, _ := f.ImagePresent(ctx, fnImage)
			if !keep {
				if len(left) != 0 {
					t.Errorf("containers left after shutdown: %v", left)
				}
				if image {
					t.Errorf("the function's built image %s was left after shutdown", fnImage)
				}
			} else {
				if len(left) != 2 {
					t.Errorf("with --persist every container must stay; left = %v", left)
				}
				if !image {
					t.Error("with --persist the function's image must stay")
				}
			}
		})
	}
}
