package core

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

// OnlyHosts answers requests that name this machine, and refuses the rest.
//
// A web page may have its own name point to 127.0.0.1 after it is loaded ("DNS
// rebinding"). The browser then sends its requests here and lets the page read
// the answers, since for it nothing has changed: Origin and Host agree. What
// gives it away is the name, which somebody else has registered. So a name is
// answered when nobody can register it: localhost and what is under it, an IP
// address, a .local name, and the two names containers and pods use. Any other
// has to be said: known is --host and --allow-host.
func OnlyHosts(next http.Handler, known ...string) http.Handler {
	names := []string{"localhost", "host.docker.internal", "metadata.google.internal"}
	for _, name := range known {
		if name = bareHost(name); name != "" {
			names = append(names, name)
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := bareHost(r.Host)
		_, notIP := netip.ParseAddr(host)
		if notIP != nil && !slices.Contains(names, host) && !strings.HasSuffix(host, ".localhost") && !strings.HasSuffix(host, ".local") {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprintf(w, "Nimbus does not answer to the name %q, so that a web page cannot reach it under a name of its own. "+
				"If the name is yours, start Nimbus with --allow-host %s\n", host, host)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// bareHost is a host as it is compared: no port, no brackets, no final dot.
func bareHost(host string) string {
	host = strings.TrimSpace(host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	return strings.ToLower(strings.TrimSuffix(host, "."))
}
