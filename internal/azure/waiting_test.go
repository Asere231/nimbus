package azure

import (
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/amqp/amqptest"
	"github.com/Asere231/nimbus/internal/core"
)

func holds(t *testing.T, az *Server, id string) core.Waiting {
	t.Helper()
	for _, w := range az.QueuesNow() {
		if eq(w.ID, id) {
			w.ID = ""
			return w
		}
	}
	t.Fatalf("%s is not in %+v", id, az.QueuesNow())
	return core.Waiting{}
}

func TestWhatAServiceBusQueueHoldsNow(t *testing.T) {
	f := newBusFixture(t, nil)
	f.put(t, "/queues/q1", map[string]any{"maxDeliveryCount": 2, "lockDuration": "PT30S"})
	az, id := serverOf(t, f.srv), f.ns+"/queues/q1"
	if w := holds(t, az, id); w != (core.Waiting{}) {
		t.Errorf("empty: %+v", w)
	}
	c := f.root(t)
	tx := sender(t, c, "q1")
	for _, m := range []string{"one", "two", "three"} {
		if aerr := tx.Send(busMessage(m)); aerr != nil {
			t.Fatal(aerr)
		}
	}
	if w := holds(t, az, id); w != (core.Waiting{Ready: 3}) {
		t.Errorf("three: %+v", w)
	}
	rx := receiver(t, c, "q1", amqptest.Options{})
	got := rx.Receive(2, 5*time.Second)
	if w := holds(t, az, id); w != (core.Waiting{Ready: 1, Held: 2}) {
		t.Errorf("two are locked: %+v", w)
	}
	if rx.Settle(got[0], 0x25) != nil || rx.Settle(got[1], 0x27, nil, true) != nil {
		t.Fatal("not settled")
	}
	if w := holds(t, az, id); w != (core.Waiting{Ready: 1, Held: 1, Dead: 1}) {
		t.Errorf("one dead, one deferred: %+v", w)
	}
}

func TestWhatAStorageQueueHoldsNow(t *testing.T) {
	srv, _ := newTestServer(t)
	az, rg := serverOf(t, srv), sub+"/resourceGroups/rg-q"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	acct := rg + "/providers/Microsoft.Storage/storageAccounts/stnimbusq"
	do(t, srv, "PUT", acct, map[string]any{"location": "eastus", "kind": "StorageV2", "sku": map[string]any{"name": "Standard_LRS"}, "properties": map[string]any{}})
	id := acct + "/queueServices/default/queues/jobs"
	do(t, srv, "PUT", id, map[string]any{"properties": map[string]any{}})
	q := az.storage.Store().Account("stnimbusq").Queue("jobs")
	if w := holds(t, az, id); w != (core.Waiting{}) {
		t.Errorf("empty: %+v", w)
	}
	q.Put("a", time.Hour, 0)
	q.Put("b", time.Hour, 0)
	q.Put("later", time.Hour, time.Minute)
	q.Put("expired", -time.Second, 0)
	if w := holds(t, az, id); w != (core.Waiting{Ready: 2, Held: 1}) {
		t.Errorf("two to take and one not due: %+v", w)
	}
	// A queue whose messages nobody keeps has no number, and is not empty.
	az.storage.Store().Account("stnimbusq").DeleteQueue("jobs")
	for _, w := range az.QueuesNow() {
		if eq(w.ID, id) {
			t.Errorf("a number for a queue that is gone: %+v", w)
		}
	}
}
