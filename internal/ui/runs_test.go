package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
)

func postRun(h http.Handler, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(body)))
	return rec
}

// The two calls `nimbus run` makes, and the run they mark.
func TestARunIsMarkedOverHTTP(t *testing.T) {
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	h := Handler(store, bus, Info{}, nil, nil, nil, nil)

	rec := postRun(h, `{"action":"start","run":{"name":"terraform apply"}}`)
	var mark core.RunMark
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &mark) != nil || mark.ID == "" || mark.Start.IsZero() {
		t.Fatalf("start answered %d %s", rec.Code, rec.Body)
	}
	bus.Publish(core.Event{Kind: "resource", Action: "create", ResourceID: "/a", Name: "a"})
	exit := 2
	mark.Exit = &exit
	end, _ := json.Marshal(map[string]any{"action": "end", "run": mark})
	if rec := postRun(h, string(end)); rec.Code != 200 {
		t.Fatalf("end answered %d %s", rec.Code, rec.Body)
	}

	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/runs", nil))
	var runs []core.Run
	if err := json.Unmarshal(get.Body.Bytes(), &runs); err != nil || len(runs) != 1 {
		t.Fatalf("runs: %v %s", err, get.Body)
	}
	if m := runs[0].Marks; len(m) != 1 || m[0].Name != "terraform apply" || m[0].Exit == nil || *m[0].Exit != 2 {
		t.Errorf("marks %+v", m)
	}

	for _, bad := range []string{`{`, `{"action":"start","run":{}}`, `{"action":"end","run":{"name":"x"}}`,
		`{"action":"end","run":{"id":"x","name":"x","start":"2026-12-23T09:00:00Z"}}`,
		`{"action":"stop","run":{"name":"x"}}`,
		`{"action":"start","run":{"name":"` + strings.Repeat("x", 201) + `"}}`} {
		if rec := postRun(h, bad); rec.Code != 400 {
			t.Errorf("%.60s answered %d, want 400", bad, rec.Code)
		}
	}
	del := httptest.NewRecorder()
	h.ServeHTTP(del, httptest.NewRequest(http.MethodDelete, "/api/runs", nil))
	if del.Code != 405 {
		t.Errorf("DELETE answered %d, want 405", del.Code)
	}
}
