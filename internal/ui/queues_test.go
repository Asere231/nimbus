package ui

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
)

type counting struct {
	Explainer
	list []core.Waiting
}

func (c counting) QueuesNow() []core.Waiting { return c.list }

func TestEveryQueuesNumberIsServed(t *testing.T) {
	bus := core.NewBus(10)
	store, _ := core.NewStore(bus, "")
	ask := func(clouds map[string]Explainer) string {
		rec := httptest.NewRecorder()
		Handler(store, bus, Info{}, nil, nil, nil, clouds).ServeHTTP(rec, httptest.NewRequest("GET", "/api/queues", nil))
		return strings.TrimSpace(rec.Body.String())
	}
	if got := ask(nil); got != "[]" {
		t.Errorf("no cloud: %s", got)
	}
	got := ask(map[string]Explainer{"aws": counting{list: []core.Waiting{{ID: "a", Ready: 3, Held: 1}, {ID: "empty"}}}, "azure": counting{list: []core.Waiting{{ID: "b", Dead: 2}}}})
	var list []map[string]any
	if json.Unmarshal([]byte(got), &list) != nil || len(list) != 3 {
		t.Fatalf("%s", got)
	}
	for _, q := range list {
		// Nought is a number and has to be said: without it the page would
		// not know an empty queue from one nobody counts.
		if _, ok := q["ready"]; !ok {
			t.Errorf("%v has no ready", q)
		}
	}
}
