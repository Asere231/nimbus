package run

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

func serverPort(t *testing.T, h http.Handler) int {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetHTTP1(true)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	n, _ := strconv.Atoi(port)
	return n
}

func TestAProbeAsksWhatItSays(t *testing.T) {
	var asked *http.Request
	status := 200
	port := serverPort(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r
		if status == 302 {
			w.Header().Set("Location", "/nowhere")
		}
		w.WriteHeader(status)
	}))
	p := &Probe{Kind: "http", Path: "/ready", Headers: http.Header{"X-A": {"1"}, "Host": {"app.example"}}, Timeout: time.Second}
	for code, good := range map[int]bool{200: true, 204: true, 302: true, 399: true, 400: false, 404: false, 503: false} {
		status = code
		if err := p.Check(context.Background(), port); (err == nil) != good {
			t.Errorf("%d: %v", code, err)
		}
	}
	if asked.URL.Path != "/ready" || asked.Method != "GET" || asked.Header.Get("X-A") != "1" || asked.Host != "app.example" {
		t.Errorf("asked %s %s, host %s, %v", asked.Method, asked.URL, asked.Host, asked.Header)
	}
}

func TestAProbeOfAPortWantsSomebodyBehindIt(t *testing.T) {
	p := &Probe{Kind: "tcp", Timeout: time.Second}
	if err := p.Check(context.Background(), serverPort(t, http.NotFoundHandler())); err != nil {
		t.Errorf("a server listens: %v", err)
	}
	// What Docker's own forwarder does with nobody behind it.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	port := l.Addr().(*net.TCPAddr).Port
	if err := p.Check(context.Background(), port); err == nil {
		t.Error("a connection that is closed at once counts as listening")
	}
	l.Close()
	if err := p.Check(context.Background(), port); err == nil {
		t.Error("a refused connection counts as listening")
	}
}

func TestAProbeSpeaksGRPC(t *testing.T) {
	var service, kind string
	grpcStatus, answer := "0", "\x00\x00\x00\x00\x02\x08\x01"
	port := serverPort(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		kind = r.Proto + " " + r.Header.Get("Content-Type") + " " + r.URL.Path
		service = string(body)
		w.Header().Set("Trailer", "Grpc-Status")
		w.Header().Set("Content-Type", "application/grpc")
		_, _ = io.WriteString(w, answer)
		w.Header().Set("Grpc-Status", grpcStatus)
	}))
	p := &Probe{Kind: "grpc", Service: "db", Timeout: time.Second}
	if err := p.Check(context.Background(), port); err != nil {
		t.Errorf("serving: %v", err)
	}
	if kind != "HTTP/2.0 application/grpc /grpc.health.v1.Health/Check" || service != "\x00\x00\x00\x00\x04\x0a\x02db" {
		t.Errorf("asked %s with %q", kind, service)
	}
	answer = "\x00\x00\x00\x00\x02\x08\x02"
	if err := p.Check(context.Background(), port); err == nil {
		t.Error("NOT_SERVING passes")
	}
	answer, grpcStatus = "", "12"
	if err := p.Check(context.Background(), port); err == nil || !strings.Contains(err.Error(), `"12"`) {
		t.Errorf("a server without the service: %v", err)
	}
	p.Service = ""
	_ = p.Check(context.Background(), port)
	if service != "\x00\x00\x00\x00\x00" {
		t.Errorf("no service: asked with %q", service)
	}
}

func answering(t *testing.T, h func(string) http.Handler) (*Engine, *docker.Fake) {
	t.Helper()
	e, f := newScaleEngine(t)
	f.Handler = h
	return e, f
}

func TestAStartupProbeDecidesWhenAServiceIsReady(t *testing.T) {
	var asked atomic.Int32
	e, f := answering(t, func(string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/up" || asked.Add(1) < 3 {
				w.WriteHeader(500)
			}
		})
	})
	svc := &Service{ResourceID: "a", Name: "a", Image: "nginx", Startup: &Probe{Kind: "http", Path: "/up",
		Delay: 50 * time.Millisecond, Timeout: time.Second, Period: 20 * time.Millisecond, Failures: 3}}
	f.Images["nginx"] = true
	began := time.Now()
	if err := e.Start(context.Background(), svc); err != nil || asked.Load() != 3 {
		t.Fatalf("asked %d times: %v", asked.Load(), err)
	}
	if took := time.Since(began); took < 90*time.Millisecond {
		t.Errorf("ready after %s, before its delay and two periods", took)
	}
	asked.Store(-10)
	svc = &Service{ResourceID: "b", Name: "b", Image: "nginx", Startup: svc.Startup}
	if err := e.Start(context.Background(), svc); err == nil || !strings.Contains(err.Error(), "failed 3 time") || asked.Load() != -7 {
		t.Errorf("a probe that fails: asked %d times, %v", asked.Load()+10, err)
	}
	// A container that ends is not waited for.
	f.SetExitOnRun(func(docker.RunOptions) (int, bool) { return 7, true })
	began = time.Now()
	err := e.Start(context.Background(), &Service{ResourceID: "c", Name: "c", Image: "nginx",
		Startup: &Probe{Kind: "tcp", Timeout: time.Second, Period: 20 * time.Second, Failures: 1}})
	if err == nil || time.Since(began) > 5*time.Second {
		t.Errorf("a container that ended: %v after %s", err, time.Since(began))
	}
}

// The default probe of a port has one period of 240 seconds, and is not that
// late to notice.
func TestAPortIsNoticedAsSoonAsItListens(t *testing.T) {
	e, f := newScaleEngine(t)
	port := docker.FreeLoopbackPort()
	e.cfg.PortBase = port
	f.Answer = false
	f.Images["nginx"] = true
	addr := "127.0.0.1:" + strconv.Itoa(port)
	f.Serve(addr)
	go func() {
		time.Sleep(300 * time.Millisecond)
		l, err := net.Listen("tcp", addr)
		if err == nil {
			_ = http.Serve(l, http.NotFoundHandler())
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := e.Start(ctx, &Service{ResourceID: "a", Name: "a", Image: "nginx",
		Startup: &Probe{Kind: "tcp", Timeout: 240 * time.Second, Period: 240 * time.Second, Failures: 1}}); err != nil {
		t.Errorf("%v", err)
	}
}

// A wait for a slow probe ends when its container does, and when Nimbus does.
func TestAWaitForAProbeCanEndEarly(t *testing.T) {
	slow := &Probe{Kind: "tcp", Timeout: time.Second, Period: 20 * time.Second, Failures: 1}
	for what, end := range map[string]func(e *Engine, f *docker.Fake, name string){
		"the container ended": func(_ *Engine, f *docker.Fake, name string) { f.Exit(name, 3) },
		"Nimbus stops":        func(e *Engine, _ *docker.Fake, _ string) { e.Shutdown(context.Background()) },
	} {
		e, f := newScaleEngine(t)
		f.Answer = false
		f.Images["nginx"] = true
		done := make(chan error, 1)
		go func() {
			done <- e.Start(context.Background(), &Service{ResourceID: "a", Name: "a", Image: "nginx", Startup: slow})
		}()
		for len(f.Containers()) == 0 {
			time.Sleep(time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
		end(e, f, f.Containers()[0].Name)
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s, and it started", what)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s, and it is still waited for", what)
		}
	}
}
