package gcp

import (
	"strings"
	"testing"
)

func TestWhatEachSubscriptionHoldsNow(t *testing.T) {
	s := newTestServer(t)
	const at = "/v1/projects/nimbus-local/"
	must(t, s, "PUT", at+"topics/t", `{}`)
	must(t, s, "PUT", at+"subscriptions/a", `{"topic":"projects/nimbus-local/topics/t"}`)
	must(t, s, "PUT", at+"subscriptions/b", `{"topic":"projects/nimbus-local/topics/t"}`)
	is := func(when string, want map[string][2]int) {
		t.Helper()
		got := s.QueuesNow()
		if len(got) != len(want) {
			t.Fatalf("%s: %+v", when, got)
		}
		for _, w := range got {
			if n := want[w.ID[strings.LastIndex(w.ID, "/")+1:]]; n != [2]int{w.Ready, w.Held} || w.Dead != 0 {
				t.Errorf("%s: %+v, want %v", when, w, n)
			}
			if _, err := s.store.Get(w.ID); err != nil {
				t.Errorf("%s is no resource", w.ID)
			}
		}
	}
	is("nothing yet", map[string][2]int{"a": {}, "b": {}})
	must(t, s, "POST", at+"topics/t:publish", `{"messages":[{"data":"MQ=="},{"data":"Mg=="},{"data":"Mw=="}]}`)
	is("each has its own copy", map[string][2]int{"a": {3, 0}, "b": {3, 0}})
	doc := must(t, s, "POST", at+"subscriptions/a:pull", `{"maxMessages":2,"returnImmediately":true}`)
	is("two are out", map[string][2]int{"a": {1, 2}, "b": {3, 0}})
	list, _ := doc["receivedMessages"].([]any)
	must(t, s, "POST", at+"subscriptions/a:acknowledge", `{"ackIds":["`+str(mapOf(list[0])["ackId"])+`"]}`)
	is("one is done", map[string][2]int{"a": {1, 1}, "b": {3, 0}})
}
