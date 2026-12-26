package core

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Rebinding: a page at evil.example has its name point to 127.0.0.1, and the
// browser then takes Nimbus for that page's own server. Origin and Host agree,
// so only the name itself tells.
func TestOnlyKnownHostNamesAreAnswered(t *testing.T) {
	reached := false
	h := OnlyHosts(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }),
		"my-host", "my-mac.tail1234.ts.net", " Office.Example. ", "")
	for host, want := range map[string]bool{
		"localhost":                   true,
		"localhost:4700":              true,
		"LOCALHOST:4700":              true,
		"localhost.:4700":             true,
		"web.run.nimbus.localhost:80": true,
		"127.0.0.1:4700":              true,
		"192.168.1.70:4700":           true, // a phone on the same network
		"[::1]:4700":                  true,
		"[::1]":                       true,
		"[fe80::1%25en0]:4700":        true,
		"bryans-mac.local:4700":       true,
		"host.docker.internal:4702":   true, // a container
		"my-host:4700":                true,
		"my-mac.tail1234.ts.net:4700": true,
		"office.example":              true,
		"evil.example:4700":           false,
		"evil.example":                false,
		"localhost.evil.example:4700": false,
		"evillocalhost":               false,
		"127.0.0.1.evil.example":      false,
		"192.168.1.70.nip.io":         false,
		"evillocal":                   false,
		"my-mac.tail1234.ts.net.evil": false,
		"x.my-mac.tail1234.ts.net":    false,
		"metadata.google.internal":    true,
		"":                            false,
		"local":                       false,
	} {
		for _, method := range []string{"GET", "POST"} {
			reached = false
			r := httptest.NewRequest(method, "/api/resources", nil)
			r.Host = host
			r.Header.Set("Origin", "http://"+host)
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if reached != want {
				t.Errorf("%s to %q was let through: %v", method, host, reached)
			}
			if !want && (w.Code != 403 || !strings.Contains(w.Body.String(), "--allow-host") || !strings.Contains(w.Body.String(), strings.TrimSuffix(host, ":4700"))) {
				t.Errorf("%q is refused with %d %q", host, w.Code, w.Body)
			}
		}
	}
}

// The same over a socket: a real client that found "evil.example" at 127.0.0.1.
func TestAReboundNameIsRefusedOverTheNetwork(t *testing.T) {
	srv := httptest.NewServer(OnlyHosts(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "secret") })))
	defer srv.Close()
	for host, want := range map[string]int{"evil.example": 403, "localhost": 200} {
		r, _ := http.NewRequest("GET", srv.URL, nil)
		r.Host = host + srv.URL[strings.LastIndex(srv.URL, ":"):]
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != want || strings.Contains(string(body), "secret") != (want == 200) {
			t.Errorf("%s: %d %s", host, res.StatusCode, body)
		}
	}
}
