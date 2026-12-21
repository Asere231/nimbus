package azure

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// TCP ingress. Microsoft's "Ingress in Azure Container Apps", read 2026-12-20:
// with transport tcp the app is reached on exposedPort, its own targetPort
// when none is given, and HTTP is not spoken for it. Until 2026-12-20 such an
// app had an fqdn that proxied HTTP to a TCP service, and nothing listened.

func tcpIngress(port int) func(map[string]any) {
	return func(props map[string]any) {
		ing := props["configuration"].(map[string]any)["ingress"].(map[string]any)
		ing["transport"], ing["exposedPort"] = "tcp", port
	}
}

func dialTCP(t *testing.T, port int) (string, error) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(conn, "GET / HTTP/1.0\r\nHost: x\r\n\r\n")
	line, err := bufio.NewReader(conn).ReadString('\n')
	return strings.TrimSpace(line), err
}

// refused says nothing takes connections on the port at all.
func refused(port int) bool {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err == nil {
		c.Close()
	}
	return err != nil
}

func TestATCPAppIsReachedOnItsExposedPort(t *testing.T) {
	port := docker.FreeLoopbackPort()
	a := newScaledApp(t, scaleOf(1, 3), tcpIngress(port))
	a.after(time.Second) // the listener follows the app on the next pass
	line, err := dialTCP(t, port)
	if err != nil || !strings.HasPrefix(line, "HTTP/1.") {
		t.Fatalf("a connection to %d: %q %v", port, line, err)
	}
	// HTTP at the fqdn is not how a TCP app is reached.
	if code, body := a.get("/"); code != 400 || !strings.Contains(body, fmt.Sprint(port)) {
		t.Errorf("an HTTP request to a TCP app: %d %s", code, body)
	}
	// Stopped, nothing listens; started, it does again.
	do(t, a.srv, http.MethodPost, appPath("web")+"/stop", nil)
	a.after(time.Second)
	if !refused(port) {
		t.Error("a stopped app still takes connections")
	}
	do(t, a.srv, http.MethodPost, appPath("web")+"/start", nil)
	a.s.waitForProvisions()
	a.after(time.Second)
	if line, err := dialTCP(t, port); err != nil || !strings.HasPrefix(line, "HTTP/1.") {
		t.Errorf("after a start: %q %v", line, err)
	}
	// With its revision deactivated, nothing listens either.
	do(t, a.srv, http.MethodPost, revisionPath(a, "deactivate"), nil)
	a.after(time.Second)
	if !refused(port) {
		t.Error("an app with no active revision still takes connections")
	}
	do(t, a.srv, http.MethodPost, revisionPath(a, "activate"), nil)
	a.s.waitForProvisions()
	a.after(time.Second)
	// Deleted, the port is let go.
	do(t, a.srv, http.MethodDelete, appPath("web"), nil)
	a.s.waitForProvisions()
	a.after(time.Second)
	if !refused(port) {
		t.Error("a deleted app still takes connections")
	}
}

// A tcp rule counts open connections, concurrentConnections to a replica.
func TestATCPRuleCountsConnections(t *testing.T) {
	port := docker.FreeLoopbackPort()
	rule := map[string]any{"name": "t", "tcp": map[string]any{"metadata": map[string]any{"concurrentConnections": "2"}}}
	a := newScaledApp(t, scaleOf(1, 5, rule), tcpIngress(port))
	a.after(time.Second)
	var held []net.Conn
	for range 5 {
		c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
	}
	defer func() {
		for _, c := range held {
			c.Close()
		}
	}()
	time.Sleep(200 * time.Millisecond) // the forwards are accepted
	a.want(3, "five connections at two a replica", 31*time.Second)
}
