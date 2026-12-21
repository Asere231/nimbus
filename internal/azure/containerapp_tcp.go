package azure

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// TCP ingress (2026-12-20).
//
// Microsoft's "Ingress in Azure Container Apps", read 2026-12-20: with
// transport tcp an app takes connections on exposedPort, and on its
// targetPort when exposedPort is not given; there is no HTTP in between.
// Until 2026-12-20 such an app's fqdn proxied HTTP to it and nothing took a
// connection.
//
// Nimbus listens on that port on the loopback addresses -- the fqdn resolves
// to them -- and copies each connection to a replica, in turn, waking the
// app first when it has none. The listeners follow the stored apps on every
// scaling pass, so a stop, a deactivation, a delete or a restart of Nimbus
// needs nothing of its own. A port something else holds is said once in the
// app's system log and tried again on the next pass. Azure asks for a VNet
// for TCP ingress; Nimbus has none to ask for.
//
// A tcp scale rule counts the connections open at once, concurrentConnections
// to a replica (Nimbus's reading: the page names the setting and no formula).

func isTCPIngress(props map[string]any) bool {
	ing := appIngress(props)
	return ing != nil && eq(str(ing["transport"]), "tcp")
}

func tcpPort(props map[string]any) int {
	ing := appIngress(props)
	for _, k := range []string{"exposedPort", "targetPort"} {
		if n, ok := ing[k].(float64); ok && n > 0 {
			return int(n)
		}
	}
	return 0
}

type tcpIngresses struct {
	mu   sync.Mutex
	open map[string]*tcpListener
}

type tcpListener struct {
	port   int
	lns    []net.Listener
	conns  atomic.Int64
	turn   atomic.Uint64
	failed bool // said once
}

func (t *tcpIngresses) connections(id string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if l := t.open[strings.ToLower(id)]; l != nil {
		return int(l.conns.Load())
	}
	return 0
}

func (t *tcpIngresses) closeAll() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for id, l := range t.open {
		l.close()
		delete(t.open, id)
	}
}

func (l *tcpListener) close() {
	for _, ln := range l.lns {
		_ = ln.Close()
	}
	l.lns = nil
}

// reconcileTCP opens a listener for every settled, active app with TCP
// ingress and closes the rest.
func (s *Server) reconcileTCP() {
	want := map[string]int{}
	apps := map[string]*core.Resource{}
	for _, app := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeContainerApp) && !r.Deleting }) {
		settled, props := s.settledApp(app.ID)
		if settled == nil || !isTCPIngress(props) || tcpPort(props) == 0 {
			continue
		}
		want[strings.ToLower(app.ID)], apps[strings.ToLower(app.ID)] = tcpPort(props), settled
	}
	s.tcp.mu.Lock()
	defer s.tcp.mu.Unlock()
	if s.tcp.open == nil {
		s.tcp.open = map[string]*tcpListener{}
	}
	for id, l := range s.tcp.open {
		if port, ok := want[id]; !ok || port != l.port || len(l.lns) == 0 && !l.failed {
			l.close()
			delete(s.tcp.open, id)
		}
	}
	for id, port := range want {
		l := s.tcp.open[id]
		if l != nil && len(l.lns) > 0 {
			continue
		}
		if l == nil {
			l = &tcpListener{port: port}
			s.tcp.open[id] = l
		}
		for _, host := range []string{"127.0.0.1", "::1"} {
			ln, err := net.Listen("tcp", net.JoinHostPort(host, fmt.Sprint(port)))
			if err != nil {
				continue // ::1 may not exist; 127.0.0.1 failing is said below
			}
			l.lns = append(l.lns, ln)
			go s.acceptTCP(apps[id].ID, l, ln)
		}
		if len(l.lns) == 0 && !l.failed {
			l.failed = true
			s.appEvent(apps[id], "Warning", "TCPIngressFailed", sourceController,
				fmt.Sprintf("Nimbus could not listen on port %d for the app's TCP ingress: something else holds it.", port))
		}
	}
}

func (s *Server) acceptTCP(id string, l *tcpListener, ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return // closed
		}
		go s.forwardTCP(id, l, conn)
	}
}

func (s *Server) forwardTCP(id string, l *tcpListener, conn net.Conn) {
	defer conn.Close()
	l.conns.Add(1)
	defer l.conns.Add(-1)
	ports := s.replicaPorts(id)
	if len(ports) == 0 {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		err := s.wakeApp(ctx, id)
		cancel()
		if err != nil {
			return
		}
		ports = s.replicaPorts(id)
	}
	if len(ports) == 0 {
		return
	}
	port := ports[int(l.turn.Add(1)-1)%len(ports)]
	back, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 5*time.Second)
	if err != nil {
		return
	}
	defer back.Close()
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(back, conn); done <- struct{}{} }()
	go func() { _, _ = io.Copy(conn, back); done <- struct{}{} }()
	<-done
}

// replicaPorts is where each running replica of an app takes connections.
func (s *Server) replicaPorts(id string) []int {
	svc := s.apps.Get(id)
	if svc == nil || svc.Port == 0 {
		return nil
	}
	ports := []int{svc.Port}
	for _, r := range svc.Extra {
		if r.Port != 0 {
			ports = append(ports, r.Port)
		}
	}
	return ports
}
