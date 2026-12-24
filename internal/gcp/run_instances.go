package gcp

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/run"
)

// The instances behind a Cloud Run or Cloud Functions URL: how many there are,
// and which of them answers a request.
//
// A request goes to an instance that has room for it, by the revision's
// concurrency. With no room anywhere another instance is started, up to the
// maximum, and the request waits: "Requests will pend for up to 3.5 times
// average startup time of container instances of this service, or 10 seconds,
// whichever is greater" (container contract, read 2026-12-24), and then 429.
// An instance nobody needs goes again, the last one too.
//
// NIMBUS'S CHOICES: the last instance goes after 5 minutes without a request,
// where Cloud Run says at most 15; "average startup time" is the last start's;
// CPU use does not scale, so a cpuUtilization is kept with no effect; and no
// more than run.MaxReplicas run at once, whatever the maximum says.

const idleInstance = 5 * time.Minute

// instances is one revision, or one function.
type instances struct {
	engine *run.Engine
	id     string
	instanceSettings
	// spec reads what to run, when it is about to be run. nil is nothing: it
	// has been deleted.
	spec func() *run.Service
}

// instanceState is what is known about one of them while Nimbus runs.
type instanceState struct {
	used     time.Time // the last request came or ended then
	waiting  int       // requests without an instance
	starting bool
	starts   int   // that have ended
	err      error // the last one's
	startup  time.Duration
	open     []int // requests being answered, one number a second
	checked  time.Time
	health   map[string]*instanceHealth // by container
}

type instanceStates struct {
	sync.Mutex
	m map[string]*instanceState
}

// of is a state to use while holding the lock.
func (all *instanceStates) of(id string) *instanceState {
	if all.m == nil {
		all.m = map[string]*instanceState{}
	}
	st := all.m[id]
	if st == nil {
		st = &instanceState{used: time.Now(), health: map[string]*instanceHealth{}}
		all.m[id] = st
	}
	return st
}

var errNoInstance = errorf(http.StatusTooManyRequests, "rateLimitExceeded", "RESOURCE_EXHAUSTED",
	"The request was aborted because there was no available instance.")

// instanceFor finds an instance for a request, and waits for one.
func (s *Server) instanceFor(ctx context.Context, g *instances, prefer string) (*run.Slot, *apiError) {
	began := time.Now()
	s.instances.Lock()
	st := s.instances.of(g.id)
	st.used = began
	st.waiting++
	seen := st.starts
	s.instances.Unlock()
	defer func() {
		s.instances.Lock()
		defer s.instances.Unlock()
		st.waiting--
		st.used = time.Now()
	}()
	for {
		slot, n := g.engine.Acquire(g.id, g.concurrency, prefer)
		if slot != nil {
			return slot, nil
		}
		s.instances.Lock()
		starting, failed, startup := st.starting, st.err, st.startup
		if st.starts == seen {
			failed = nil // that was before this request
		}
		s.instances.Unlock()
		if n == 0 && failed != nil {
			return nil, errorf(http.StatusServiceUnavailable, "backendError", "UNAVAILABLE",
				"The request failed because an instance could not start: %v", failed)
		}
		limit := max(10*time.Second, startup*7/2)
		if time.Since(began) > limit && !(starting && startup == 0) {
			return nil, errNoInstance
		}
		if !starting {
			s.addInstances(g, n)
		}
		select {
		case <-ctx.Done():
			return nil, timedOut(ctx)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func timedOut(ctx context.Context) *apiError {
	if errors.Is(ctx.Err(), context.Canceled) {
		return errorf(499, "cancelled", "CANCELLED", "The caller went away.")
	}
	return errorf(http.StatusGatewayTimeout, "deadlineExceeded", "DEADLINE_EXCEEDED",
		"The request has been terminated because it has reached the maximum request timeout.")
}

// addInstances starts as many instances as the requests that wait need, given
// that n run.
func (s *Server) addInstances(g *instances, n int) {
	_, open := g.engine.Replicas(g.id)
	s.instances.Lock()
	waiting := s.instances.of(g.id).waiting
	s.instances.Unlock()
	want := min(g.max, max(n+1, (open+waiting+g.concurrency-1)/g.concurrency))
	if want > n {
		s.scaleTo(g, want)
	}
}

// scaleTo has at least want instances running, in the background, one change
// at a time.
func (s *Server) scaleTo(g *instances, want int) {
	s.instances.Lock()
	defer s.instances.Unlock()
	st := s.instances.of(g.id)
	if st.starting {
		return
	}
	st.starting = true
	s.background(func() {
		ctx, cancel := context.WithTimeout(context.Background(), backgroundTimeout)
		defer cancel()
		began := time.Now()
		count, gone := 0, false
		err := g.engine.Scale(ctx, g.id, func(running *run.Service) (*run.Service, int) {
			count = running.Count()
			spec := g.spec()
			gone = spec == nil
			if running == nil {
				// The first answers before the others are started, so that
				// none is sent a request it cannot answer yet.
				return spec, min(want, 1)
			}
			return spec, max(want, count)
		})
		s.instances.Lock()
		defer s.instances.Unlock()
		st.starting = false
		st.starts++
		if err == nil && gone {
			err = errors.New("it has been deleted")
		}
		st.err = err
		if err == nil && count == 0 {
			st.startup = time.Since(began)
		}
	})
}

// openSeconds is how long the average looks back.
const openSeconds = 60

// tendInstances is once a second: it counts, checks and removes instances, and
// keeps the minimum.
func (s *Server) tendInstances(now time.Time) {
	for _, g := range s.allInstances() {
		all, open := g.engine.Replicas(g.id)
		n := len(all)
		s.instances.Lock()
		st := s.instances.of(g.id)
		st.open = append(st.open, open)
		if len(st.open) > openSeconds {
			st.open = st.open[1:]
		}
		if open > 0 {
			st.used = now
		}
		total := 0
		for _, o := range st.open {
			total += o
		}
		average := float64(total) / float64(len(st.open))
		busy, idle, full := st.starting || st.waiting > 0, now.Sub(st.used) >= idleInstance, len(st.open) == openSeconds
		look := n > 0 && now.Sub(st.checked) >= 10*time.Second
		if look {
			st.checked = now
		}
		s.instances.Unlock()
		if look {
			s.background(func() {
				ctx, cancel := context.WithTimeout(context.Background(), backgroundTimeout)
				defer cancel()
				g.engine.DiscardDead(ctx, g.id)
			})
		}
		s.checkHealth(g, all, now)
		if busy {
			continue
		}
		desired := g.min
		if g.target > 0 && average > 0 {
			desired = max(desired, min(g.max, int(math.Ceil(average/float64(g.concurrency)/g.target))))
		}
		if !idle {
			desired = max(desired, min(n, 1))
		}
		switch {
		case desired > n:
			s.scaleTo(g, desired)
		case desired < n && (full || idle):
			s.removeInstances(g, desired)
		}
	}
}

// removeInstances leaves want instances, once those that go have answered what
// they have.
func (s *Server) removeInstances(g *instances, want int) {
	s.background(func() {
		ctx, cancel := context.WithTimeout(context.Background(), backgroundTimeout)
		defer cancel()
		_ = g.engine.Scale(ctx, g.id, func(running *run.Service) (*run.Service, int) {
			s.instances.Lock()
			waiting := s.instances.of(g.id).waiting
			s.instances.Unlock()
			if running == nil || waiting > 0 || running.Count() < want {
				return nil, 0
			}
			return running, want
		})
	})
}

// allInstances is every revision that has a part in its service, and every
// function, that is not being deployed or deleted.
func (s *Server) allInstances() []*instances {
	var out []*instances
	for _, r := range s.store.List(func(r *core.Resource) bool {
		return (r.Type == TypeRunService || r.Type == TypeFunction) && !r.Deleting
	}) {
		var body map[string]any
		if json.Unmarshal(r.Body, &body) != nil {
			continue
		}
		if r.Type == TypeFunction {
			if body[functionDeployedField] == true {
				out = append(out, s.functionInstances(r, body))
			}
			continue
		}
		if body["reconciling"] == true {
			continue
		}
		seen := map[string]bool{}
		for _, t := range servedTargets(body) {
			if (t.Percent > 0 || t.Tag != "") && !seen[t.Revision] {
				seen[t.Revision] = true
				if g := s.revisionInstances(r, body, t.Revision); g != nil {
					out = append(out, g)
				}
			}
		}
	}
	return out
}

// revisionInstances is one revision of a service, nil if it is not there.
func (s *Server) revisionInstances(r *core.Resource, body map[string]any, revision string) *instances {
	percent := 0
	for _, t := range servedTargets(body) {
		if t.Revision == revision {
			percent += t.Percent
		}
	}
	stored, aerr := s.loadRevisionBody(r.Location, r.Name, revision)
	if aerr != nil {
		return nil
	}
	tmpl := mapOf(stored["template"])
	id := s.revisionName(r.Location, r.Name, revision)
	return &instances{engine: s.services, id: id, instanceSettings: revisionSettings(body, tmpl, percent),
		spec: func() *run.Service {
			if !s.store.Wanted(r.ID) || !s.store.Wanted(id) {
				return nil
			}
			return s.instanceSpec(id, r.Name, revision, tmpl)
		}}
}

// --- health --------------------------------------------------------------------

// instanceHealth is what an instance's probes have said.
type instanceHealth struct {
	since time.Time // the instance was first seen
	alive probeRun
	ready probeRun
}

type probeRun struct {
	next              time.Time
	asking            bool
	failures, success int
}

// checkHealth asks the probes that are due.
func (s *Server) checkHealth(g *instances, all []run.Replica, now time.Time) {
	s.instances.Lock()
	defer s.instances.Unlock()
	st := s.instances.of(g.id)
	kept := map[string]*instanceHealth{}
	for _, rep := range all {
		h := st.health[rep.Container]
		if h == nil {
			h = &instanceHealth{since: now}
		}
		kept[rep.Container] = h
		s.ask(g.liveness, &h.alive, h.since, now, rep, func(failed bool) {
			if failed {
				// "the container is shut down using a SIGKILL signal", and
				// scaling starts another.
				g.engine.Discard(context.Background(), g.id, rep.Container)
			}
		})
		s.ask(g.readiness, &h.ready, h.since, now, rep, func(failed bool) {
			g.engine.SetReady(rep.Container, !failed)
		})
	}
	st.health = kept
}

// ask runs one probe if it is due, and says when it has changed its mind.
func (s *Server) ask(p *run.Probe, r *probeRun, since, now time.Time, rep run.Replica, changed func(failed bool)) {
	if p == nil || r.asking || now.Before(since.Add(p.Delay)) || now.Before(r.next) {
		return
	}
	r.asking, r.next = true, now.Add(p.Period)
	s.background(func() {
		err := p.Check(context.Background(), rep.Port)
		s.instances.Lock()
		r.asking = false
		if err != nil {
			r.failures, r.success = r.failures+1, 0
		} else {
			r.failures, r.success = 0, r.success+1
		}
		failed, passed := r.failures == p.Failures, r.success == p.Successes
		s.instances.Unlock()
		if failed || passed {
			changed(failed)
		}
	})
}

// --- answering -----------------------------------------------------------------

// affinityCookie is what Cloud Run calls its own.
const affinityCookie = "GAESA"

// answer sends a request to one of the instances, and writes back what it
// says. prefix is what this server's own URL adds to the path.
func (s *Server) answer(w http.ResponseWriter, r *http.Request, g *instances, prefix string) string {
	ctx, cancel := context.WithTimeout(r.Context(), g.timeout)
	defer cancel()
	prefer := ""
	if g.affinity {
		if c, err := r.Cookie(affinityCookie); err == nil {
			prefer = c.Value
		}
	}
	slot, aerr := s.instanceFor(ctx, g, prefer)
	if aerr != nil {
		writeError(w, aerr)
		return aerr.Message
	}
	defer func() {
		slot.Done()
		s.instances.Lock()
		defer s.instances.Unlock()
		s.instances.of(g.id).used = time.Now()
	}()
	if g.affinity && prefer != slot.Container {
		http.SetCookie(w, &http.Cookie{Name: affinityCookie, Value: slot.Container, Path: "/", MaxAge: 30 * 24 * 3600, HttpOnly: true})
	}
	out := r.Clone(ctx)
	out.URL.Path = run.StripPrefix(r.URL.Path, prefix)
	if r.URL.RawPath != "" {
		out.URL.RawPath = run.StripPrefix(r.URL.RawPath, prefix)
	}
	out.Header.Del(internalCallerHeader)
	note := ""
	run.Forward(w, out, slot, g.h2, func(w http.ResponseWriter, err error) {
		aerr := s.noAnswer(ctx, g, slot, err)
		note = aerr.Message
		writeError(w, aerr)
	})
	return note
}

// noAnswer says why an instance gave none.
func (s *Server) noAnswer(ctx context.Context, g *instances, slot *run.Slot, err error) *apiError {
	if ctx.Err() != nil {
		return timedOut(ctx)
	}
	look, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, gone := g.engine.Docker().Inspect(look, slot.Container)
	g.engine.DiscardDead(look, g.id)
	if gone == nil && !c.Running && c.ExitCode == 137 {
		// SIGKILL, which is what a container past its memory limit gets, and
		// Cloud Run then answers 500.
		return errorf(http.StatusInternalServerError, "internalError", "INTERNAL",
			"The instance was killed while it answered, which is what happens past its memory limit.")
	}
	return errorf(http.StatusServiceUnavailable, "backendError", "UNAVAILABLE",
		"The request failed because either the HTTP response was malformed or connection to the instance had an error: %v", err)
}

// internalCallerHeader marks a request Nimbus's own Pub/Sub sends, which comes
// from inside the project whatever address it comes from. Its value is this
// process's own secret.
const internalCallerHeader = "X-Nimbus-Internal-Caller"

// isRunURL reports whether an address is a service or a function here, which
// is the only place that secret is sent.
func (s *Server) isRunURL(address string) bool {
	u, err := url.Parse(address)
	own, _ := url.Parse(s.base())
	if err != nil || own == nil || u.Port() != own.Port() || u.Scheme != "http" {
		return false
	}
	return strings.HasSuffix(strings.ToLower(u.Hostname()), runHosts) || u.Hostname() == own.Hostname() &&
		(strings.HasPrefix(u.Path, RunProxyPrefix) || strings.HasPrefix(u.Path, FunctionProxyPrefix))
}

// mayEnter decides by a service's ingress setting, before anybody's identity
// is looked at. Everything is on one machine here, so what is internal is what
// a container calls this machine by, and Nimbus's own Pub/Sub. A blocked
// request gets 404, as Google's troubleshooting page says.
func (s *Server) mayEnter(r *http.Request, ingress string) *apiError {
	switch ingress {
	case "", ingressAll, "INGRESS_TRAFFIC_UNSPECIFIED", "ALLOW_ALL", "INGRESS_SETTINGS_UNSPECIFIED":
		return nil
	case "INGRESS_TRAFFIC_NONE":
	default:
		if hostOf(r) == "host.docker.internal" ||
			subtle.ConstantTimeCompare([]byte(r.Header.Get(internalCallerHeader)), []byte(s.internalCaller)) == 1 {
			return nil
		}
	}
	return notFound("The requested URL was not found on this server: the service's ingress setting (%s) does not let this request in", ingress)
}
