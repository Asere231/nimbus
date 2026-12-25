package ui

import (
	"net/http/httptest"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
)

// A web page from anywhere can make a browser POST to localhost. Since a
// Reset stops containers, it must not be able to.
func TestAnotherSiteCannotWrite(t *testing.T) {
	for _, c := range []struct {
		name, method, path, host, site, origin string
		want                                   int
	}{
		{"another site", "POST", "/api/reset", "localhost:4700", "cross-site", "https://evil.example", 403},
		{"another port of this machine", "POST", "/api/reset", "localhost:4700", "same-site", "http://localhost:3000", 403},
		{"a browser that says only the origin", "POST", "/api/reset", "localhost:4700", "", "http://localhost:3000", 403},
		{"a browser that says only the site", "POST", "/api/reset", "localhost:4700", "cross-site", "", 403},
		{"a sandboxed page", "POST", "/api/reset", "localhost:4700", "", "null", 403},
		{"the plan as well", "DELETE", "/api/plan", "localhost:4700", "cross-site", "https://evil.example", 403},
		{"the page itself", "POST", "/api/reset", "localhost:4700", "same-origin", "http://localhost:4700", 200},
		{"the page on a phone", "POST", "/api/reset", "192.168.1.7:4700", "", "http://192.168.1.7:4700", 200},
		{"curl and the nimbus commands", "POST", "/api/reset", "localhost:4700", "", "", 200},
		{"a link to the page", "GET", "/", "localhost:4700", "cross-site", "", 200},
	} {
		t.Run(c.name, func(t *testing.T) {
			bus := core.NewBus(10)
			store, err := core.NewStore(bus, "")
			if err != nil {
				t.Fatal(err)
			}
			store.Put(&core.Resource{ID: "/a", Cloud: "azure", Type: "t", Name: "a"})
			r := httptest.NewRequest(c.method, c.path, nil)
			r.Host = c.host
			if c.site != "" {
				r.Header.Set("Sec-Fetch-Site", c.site)
			}
			if c.origin != "" {
				r.Header.Set("Origin", c.origin)
			}
			w := httptest.NewRecorder()
			Handler(store, bus, Info{}, nil, nil, nil, nil).ServeHTTP(w, r)
			if w.Code != c.want {
				t.Errorf("answered %d, want %d: %s", w.Code, c.want, w.Body)
			}
			if c.want == 403 && !store.Exists("/a") {
				t.Error("the resource is gone")
			}
		})
	}
}
