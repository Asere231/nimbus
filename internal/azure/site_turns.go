package azure

import (
	"context"
	"strings"
	"sync"
	"time"
)

// One start of a site at a time, and the newest is the one that counts.
//
// az changes a site in several calls -- a setting, then a startup command,
// then a deploy -- and each starts it again in the background. A code site
// takes half a minute, so they overlap. Two starts of one site must not run
// together, an older one must not run after a newer, and above all the older
// must not write Succeeded while the newer has still to run: a Nimbus killed
// there would restart to a site that reads finished and runs the old settings.

type siteTurns struct {
	mu sync.Mutex
	m  map[string]*siteTurn
}

type siteTurn struct {
	run    sync.Mutex // held while the site is being started or stopped
	deploy sync.Mutex // held for a whole deployment

	mu     sync.Mutex
	latest int
	// ctx is of the start under way. It is held here and not left to the
	// engine, which knows only of a container it is starting: placing the
	// code and starting the app are two of those, and a stop that came
	// between them called off neither.
	ctx    context.Context
	cancel context.CancelFunc
}

// begin gives the n'th turn its context, unless a later one has been taken.
func (t *siteTurn) begin(n int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.latest != n {
		return false
	}
	t.ctx, t.cancel = context.WithCancel(context.Background())
	return true
}

// siteStart is what a start of a site runs under: called off when a
// later turn is taken.
func (s *Server) siteStart(id string, limit time.Duration) (context.Context, context.CancelFunc) {
	t := s.siteTurns.of(id)
	t.mu.Lock()
	defer t.mu.Unlock()
	ctx := t.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, limit)
}

func (g *siteTurns) of(id string) *siteTurn {
	g.mu.Lock()
	defer g.mu.Unlock()
	id = strings.ToLower(id)
	if g.m == nil {
		g.m = map[string]*siteTurn{}
	}
	if g.m[id] == nil {
		g.m[id] = &siteTurn{}
	}
	return g.m[id]
}

// take is called once what is to run has been saved. It calls off the start
// under way, which is older and so of no use any more.
func (s *Server) takeSiteTurn(id string) (*siteTurn, int) {
	t := s.siteTurns.of(id)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.latest++
	if t.cancel != nil {
		t.cancel() // the start is told, and not waited for here
	}
	return t, t.latest
}

// superseded reports that a later turn than n has been taken.
func (t *siteTurn) superseded(n int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.latest != n
}
