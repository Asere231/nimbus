package main

import (
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTheAllowedHostsList(t *testing.T) {
	if got, err := parseHosts(" a.example, ,b.ts.net "); err != nil || !slices.Equal(got, []string{"a.example", "b.ts.net"}) {
		t.Errorf("%v %v", got, err)
	}
	for _, bad := range []string{"http://a.example", "a.example:4700", "*.ts.net", "a b"} {
		if _, err := parseHosts(bad); err == nil {
			t.Errorf("%q was taken, and would never match", bad)
		}
	}
}

// Every port of the real binary, since a server that is not wrapped answers
// any name and nothing would say so.
func TestEveryPortRefusesAReboundName(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the nimbus binary")
	}
	bin, work := buildNimbus(t), workDir(t)
	var ports map[string]int
	for attempt := 1; ; attempt++ {
		var info map[string]any
		var busy bool
		var err error
		if ports, busy, err = startServer(t, bin, work, "aws,azure,gcp", &info, "--allow-host", "my-mac.tail1234.ts.net"); err == nil {
			break
		}
		if !busy || attempt == 5 {
			t.Fatal(err)
		}
	}
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	for name, port := range ports {
		scheme := "http"
		if name == "azure-port" || name == "aws-tls-port" {
			scheme = "https"
		}
		for host, refused := range map[string]bool{"evil.example": true, "localhost": false, "192.168.1.70": false, "my-mac.tail1234.ts.net": false} {
			r, _ := http.NewRequest("GET", fmt.Sprintf("%s://127.0.0.1:%d/", scheme, port), nil)
			r.Host = fmt.Sprintf("%s:%d", host, port)
			res, err := client.Do(r)
			if err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			body, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if got := strings.Contains(string(body), "--allow-host"); got != refused {
				t.Errorf("%s as %s: %d, refused %v", name, host, res.StatusCode, got)
			}
		}
	}
}
