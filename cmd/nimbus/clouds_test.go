package main

import (
	"fmt"
	"net"
	"reflect"
	"sort"
	"testing"
	"time"
)

// The visualizer makes one tab per entry in /api/info's clouds, and the two
// listeners that stand beside a cloud were in it: "azure-http", the plain HTTP
// port Docker fetches a registry token from, and "aws-tls", where an EKS
// cluster's OIDC issuer answers. Each drew a tab with nothing in it (seen
// 2026-12-23). They are parts of a cloud, so they are not listed -- and they
// still answer, which is what the second half is about.
func TestOnlyCloudsAreListedAndEveryListenerAnswers(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the nimbus binary")
	}
	bin, work := buildNimbus(t), workDir(t)
	var info struct {
		Clouds map[string]string `json:"clouds"`
	}
	var ports map[string]int
	for attempt := 1; ; attempt++ {
		var busy bool
		var err error
		if ports, busy, err = startServer(t, bin, work, "azure,aws,gcp", &info); err == nil {
			break
		}
		if !busy || attempt == 5 {
			t.Fatal(err)
		}
	}
	var names []string
	for name := range info.Clouds {
		names = append(names, name)
	}
	sort.Strings(names)
	if want := []string{"aws", "azure", "gcp"}; !reflect.DeepEqual(names, want) {
		t.Errorf("/api/info lists %v, want %v", names, want)
	}
	for flag, port := range ports {
		c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 5*time.Second)
		if err != nil {
			t.Errorf("nothing listens on --%s: %v", flag, err)
			continue
		}
		c.Close()
	}
}
