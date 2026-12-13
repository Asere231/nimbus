package azure

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// `az webapp log tail`: GET /logstream on the deployment site.

type logTail struct {
	t     *testing.T
	lines chan string
	leave context.CancelFunc
}

func tailSite(t *testing.T, s *Server, site, path string) *logTail {
	t.Helper()
	srv := httptest.NewServer(s)
	ctx, leave := context.WithCancel(context.Background())
	t.Cleanup(func() { leave(); srv.Close() })
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+path, nil)
	req.Host = site + "." + s.scmSuffix()
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("%v %v", res, err)
	}
	l := &logTail{t: t, lines: make(chan string, 1000), leave: leave}
	go func() {
		defer close(l.lines)
		for sc := bufio.NewScanner(res.Body); sc.Scan(); {
			l.lines <- sc.Text()
		}
	}()
	return l
}

func (l *logTail) next() string {
	l.t.Helper()
	select {
	case line, ok := <-l.lines:
		if !ok {
			return "(closed)"
		}
		return line
	case <-time.After(10 * time.Second):
		l.t.Fatal("no more lines")
		return ""
	}
}

func (l *logTail) want(lines ...string) {
	l.t.Helper()
	for _, want := range lines {
		if got := l.next(); !strings.Contains(got, want) {
			l.t.Fatalf("got %q, want %q", got, want)
		}
	}
}

func TestTheLogOfEverySiteIsStreamed(t *testing.T) {
	s, f := newCodeSiteServer(t)
	for _, c := range []struct{ name, kind, fx, path string }{
		{"lcode", "app,linux", "PYTHON|3.11", "/logstream"},
		{"lcont", "app,linux,container", "DOCKER|nginx:alpine", "/api/logstream"},
		{"lfn", "functionapp,linux", "PYTHON|3.11", "/logstream/application"},
	} {
		id := webRunSite + c.name
		putResource(t, s, id, `{"location":"eastus","kind":"`+c.kind+`","properties":{"siteConfig":{"linuxFxVersion":"`+c.fx+`"}}}`)
		s.waitForProvisions()
		opts, _ := runFor(t, f, id)
		for i := range 12 {
			f.AppendLog(opts.Name, fmt.Sprintf("line %d\n", i))
		}
		l := tailSite(t, s, c.name, c.path)
		l.want("Welcome, you are now connected to log-streaming service.", "Starting Log Tail -n 10 of existing logs ----")
		for i := 2; i < 12; i++ {
			l.want(fmt.Sprintf("line %d", i))
		}
		f.AppendLog(opts.Name, "live\n")
		l.want("live")
		l.leave()
	}
}

// A deploy makes a new container with a log of its own, and all of that one is
// new to the reader, even where it is longer than the last.
func TestTheLogGoesOnThroughADeploy(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "lgo", "PYTHON|3.11", "")
	opts, _ := runFor(t, f, id)
	f.AppendLog(opts.Name, "old one\n")
	l := tailSite(t, s, "lgo", "/logstream")
	l.want("Welcome", "Starting", "old one")
	f.LogOnRun = func(name string) string { return "new one\nnew two\n" }
	deployTo(t, s, "lgo", map[string]string{"app.py": "1"})
	l.want("new one", "new two")
}

// Nimbus's choice: it says so, and ends.
func TestTheLogOfAStoppedSite(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "lst", "PYTHON|3.11", "")
	opts, _ := runFor(t, f, id)
	f.AppendLog(opts.Name, "one\n")
	l := tailSite(t, s, "lst", "/logstream")
	l.want("Welcome", "Starting", "one")
	doReq(t, s, http.MethodPost, id+"/stop", "")
	l.want("The site is stopped", "(closed)")
	tailSite(t, s, "lst", "/logstream").want("Welcome", "Starting", "The site is stopped", "(closed)")
}

func TestTheLogEndsWithTheSiteAndWithNimbus(t *testing.T) {
	s, _ := newCodeSiteServer(t)
	id := codeSite(t, s, "len", "PYTHON|3.11", "")
	l := tailSite(t, s, "len", "/logstream")
	l.want("Welcome", "Starting")
	doReq(t, s, http.MethodDelete, id, "")
	l.want("deleted", "(closed)")
	codeSite(t, s, "len", "PYTHON|3.11", "")
	l = tailSite(t, s, "len", "/logstream")
	l.want("Welcome", "Starting")
	s.stopStreams()
	l.want("(closed)")
}

// An app that could not start: its last words are what somebody is tailing for.
func TestTheLogOfAnAppThatCrashed(t *testing.T) {
	s, f := newCodeSiteServer(t)
	f.ExitOnRun = appEnds(1)
	f.LogOnRun = func(string) string { return "ModuleNotFoundError\n" }
	codeSite(t, s, "lcr", "PYTHON|3.11", "")
	tailSite(t, s, "lcr", "/logstream").want("Welcome", "Starting", "ModuleNotFoundError")
}

func TestNoLogForASiteThatIsNotThere(t *testing.T) {
	s, _ := newCodeSiteServer(t)
	if rec := toHost(s, "GET", "nosuch."+s.scmSuffix(), "/logstream", nil); rec.Code != 404 {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}
