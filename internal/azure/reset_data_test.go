package azure

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/amqp"
	"github.com/Asere231/nimbus/internal/azure/keyvault"
	"github.com/Asere231/nimbus/internal/azure/storage"
	"github.com/Asere231/nimbus/internal/datadir/datadirtest"
	"github.com/Asere231/nimbus/internal/mqtt"
)

const left = "left-from-before"

const resetRG = sub + "/resourceGroups/rg-kept"

func resetID(typ string) string { return resetRG + "/providers/" + typ }

// makeAzureNames makes one of everything that keeps something.
func makeAzureNames(t *testing.T, srv *httptest.Server) (workspace string) {
	t.Helper()
	east := func(props map[string]any) map[string]any {
		return map[string]any{"location": "eastus", "sku": map[string]any{"name": "Standard"}, "properties": props}
	}
	mustPut(t, srv, resetRG, map[string]any{"location": "eastus"})
	acct := east(map[string]any{})
	acct["kind"], acct["sku"] = "StorageV2", map[string]any{"name": "Standard_LRS"}
	mustPut(t, srv, resetID("Microsoft.Storage/storageAccounts/stkept"), acct)
	mustPut(t, srv, resetID("Microsoft.Storage/storageAccounts/stkept/blobServices/default"), map[string]any{"properties": map[string]any{
		"containerDeleteRetentionPolicy": map[string]any{"enabled": true, "days": 7}}})
	mustPut(t, srv, resetID("Microsoft.Storage/storageAccounts/stkept/blobServices/default/containers/docs"), map[string]any{"properties": map[string]any{}})
	mustPut(t, srv, resetID("Microsoft.KeyVault/vaults/kv-kept"), vaultBody())
	mustPut(t, srv, resetID("Microsoft.ServiceBus/namespaces/nskept"), east(map[string]any{}))
	mustPut(t, srv, resetID("Microsoft.ServiceBus/namespaces/nskept/queues/q"), map[string]any{"properties": map[string]any{}})
	mustPut(t, srv, resetID("Microsoft.EventHub/namespaces/nhkept"), east(map[string]any{}))
	mustPut(t, srv, resetID("Microsoft.EventHub/namespaces/nhkept/eventhubs/h"), map[string]any{"properties": map[string]any{}})
	mustPut(t, srv, resetID("Microsoft.App/managedEnvironments/env"), east(map[string]any{}))
	ws := resetID("Microsoft.OperationalInsights/workspaces/law")
	mustPut(t, srv, ws, east(map[string]any{}))
	_, got := do(t, srv, "GET", ws, nil)
	return str(got["properties"].(map[string]any)["customerId"])
}

const (
	keptQueue  = "Microsoft.ServiceBus/namespaces/nskept/queues/q"
	keptHub    = "Microsoft.EventHub/namespaces/nhkept/eventhubs/h"
	keptEvents = "Microsoft.EventGrid/namespaces/evkept/topics/orders/eventSubscriptions/sub1"
	keptMQTT   = "Microsoft.EventGrid/namespaces/evkept"
	keptEnv    = "Microsoft.App/managedEnvironments/env"
)

// fillAzure puts the mark into everything Azure keeps beside its resources.
func fillAzure(t *testing.T, srv *httptest.Server, s *Server) {
	t.Helper()
	workspace := makeAzureNames(t, srv)
	a := s.storage.Store().Account("stkept")
	a.Container("docs").PutBlob(&storage.Blob{Name: "a.txt", Content: []byte(left)})
	gone, _ := a.CreateContainer("gone", nil, "")
	gone.PutBlob(&storage.Blob{Name: "a.txt", Content: []byte(left)})
	s.storage.RemoveContainer(a, "gone")
	q, _ := a.CreateQueue("q", map[string]string{})
	q.Put(left, time.Hour, 0)
	tab, _ := a.CreateTable("t")
	tab.Put(&storage.Entity{PartitionKey: left, RowKey: "1"})
	a.PutShare("files", storage.ShareSettings{Quota: 1})
	s.storage.Store().Save(a)
	v := s.keyvault.Store().Vault("kv-kept")
	v.SetSecret("s", left, "", nil, keyvault.Attributes{})
	s.keyvault.Store().Save(v)

	message := []*amqp.Message{{Body: amqp.DataBody([]byte(left))}}
	if _, aerr := s.busBroker.Send(resetID(keptQueue), message, time.Now()); aerr != nil {
		t.Fatal(aerr)
	}
	if aerr := s.hubs.Send(resetID(keptHub), 0, "", message); aerr != nil {
		t.Fatal(aerr)
	}
	mustPut(t, srv, resetID(keptMQTT), map[string]any{"location": "eastus", "identity": map[string]any{"type": "SystemAssigned"},
		"properties": map[string]any{"topicSpacesConfiguration": map[string]any{"state": "Enabled"}}})
	s.mqttBroker(resetID(keptMQTT)).Publish(&mqtt.Message{Topic: "a", Payload: []byte(left), Retain: true}, "x")
	mustPut(t, srv, resetID("Microsoft.EventGrid/namespaces/evkept/topics/orders"), map[string]any{"properties": map[string]any{}})
	mustPut(t, srv, resetID(keptEvents), map[string]any{"properties": map[string]any{"deliveryConfiguration": map[string]any{
		"deliveryMode": "Queue", "queue": map[string]any{}}}})
	event, _ := json.Marshal(left)
	s.egQueues.add(resetID(keptEvents), []egPublished{{event: event}}, time.Now())
	s.egRetry.add(&egPending{Sub: resetID(keptEvents), Event: event, Next: time.Now().Add(time.Hour)})
	s.logs.append(workspace, logLine{Message: left, Time: "2026-12-24T00:00:00Z"})
	s.systemLog.add(resetID(keptEnv), systemEvent{Msg: left})
}

// A bucket made again after a Reset still held its old files (measured
// 2026-12-24 for S3), and so did every other store: only the records went.
func TestAResetEmptiesWhatAzureKeeps(t *testing.T) {
	dir := t.TempDir()
	srv := newPersistedServer(t, dir)
	s := serverOf(t, srv)
	t.Cleanup(s.closeMessaging)
	fillAzure(t, srv, s)
	before := strings.Join(datadirtest.Holding(t, dir, left), "\n")
	for _, store := range []string{"storage", "keyvault", "servicebus", "eventhubs", "mqtt", "eventgrid-queues", "eventgrid-retries", "loganalytics", "containerapp-events"} {
		if !strings.Contains(before, store) {
			t.Errorf("the test left nothing in %s", store)
		}
	}
	// Soft-deleted, so with no record of its own by the time of the Reset.
	mustPut(t, srv, resetID("Microsoft.KeyVault/vaults/kv-soft"), vaultBody())
	s.keyvault.Store().Vault("kv-soft").SetSecret("s", left, "", nil, keyvault.Attributes{})
	s.keyvault.Store().Save(s.keyvault.Store().Vault("kv-soft"))
	do(t, srv, "DELETE", resetID("Microsoft.KeyVault/vaults/kv-soft"), nil)
	putAPIM(t, func(method, path string, body any) (int, map[string]any) { return do(t, srv, method, path, body) })

	s.store.Reset()
	if after := datadirtest.Holding(t, dir, left); len(after) != 0 {
		t.Errorf("still on disk: %v", after)
	}
	if n, m := len(s.vaults.all()), len(s.deletedAPIM.all()); n != 0 || m != 0 {
		t.Errorf("%d vaults and %d API Management services are still soft-deleted, and hold their names", n, m)
	}
	if s.egRetry.len() != 0 {
		t.Error("an event still waits to be sent to a subscription that is gone")
	}

	workspace := makeAzureNames(t, srv)
	if code, body := do(t, srv, "PUT", resetID("Microsoft.KeyVault/vaults/kv-soft"), vaultBody()); code != 201 {
		t.Errorf("the name of a soft-deleted vault is not free: %d %v", code, body)
	}
	a := s.storage.Store().Account("stkept")
	if n := len(a.Container("docs").Blobs("")); n != 0 {
		t.Errorf("the new container has %d old blobs", n)
	}
	if n := len(s.storage.RemovedContainers(a)); n != 0 {
		t.Errorf("the new account has %d old soft-deleted containers", n)
	}
	if len(a.Queues())+len(a.Tables())+len(a.Shares()) != 0 {
		t.Error("the new account has old queues, tables or shares")
	}
	for _, name := range []string{"kv-kept", "kv-soft"} {
		if s.keyvault.Store().Vault(name).Secret("s") != nil {
			t.Errorf("the new %s has an old secret", name)
		}
	}
	if n := s.busBroker.Counts(resetID(keptQueue), time.Now()).Active; n != 0 {
		t.Errorf("the new queue has %d old messages", n)
	}
	if n := s.logs.count(workspace); n != 0 {
		t.Errorf("the new workspace has %d old rows", n)
	}
	if n := len(s.systemLog.after(resetID(keptEnv), "", 0)); n != 0 {
		t.Errorf("the new environment has %d old events", n)
	}
}

// Files whose owner went with an earlier Reset, before a Reset emptied
// anything.
func TestAResetTakesFilesNobodyOwns(t *testing.T) {
	dir := t.TempDir()
	first := newPersistedServer(t, dir)
	fillAzure(t, first, serverOf(t, first))
	serverOf(t, first).closeMessaging()
	serverOf(t, first).waitForProvisions()
	srv, _ := newTestServerWith(t, func(c *Config) { c.DataDir = dir }) // the records are gone, the files are not
	s := serverOf(t, srv)
	t.Cleanup(s.closeMessaging)
	s.store.Reset()
	if after := datadirtest.Holding(t, dir, left); len(after) != 0 {
		t.Errorf("still on disk: %v", after)
	}
}

// What is made while a Reset stops containers is kept, with what is in it.
func TestAResetKeepsTheDataOfWhatWasMadeWhileItRan(t *testing.T) {
	dir := t.TempDir()
	srv := newPersistedServer(t, dir)
	s := serverOf(t, srv)
	t.Cleanup(s.closeMessaging)
	s.store.BeforeReset(func() { fillAzure(t, srv, s) })
	s.store.Reset()
	if b := s.storage.Store().Account("stkept").Container("docs").Blob("a.txt"); b == nil || string(b.Content) != left {
		t.Error("the blob of a new account is gone")
	}
	stores := map[string]bool{}
	for _, f := range datadirtest.Holding(t, dir, left) {
		stores[strings.Split(filepath.ToSlash(f), "/")[0]] = true
	}
	if len(stores) != 9 {
		t.Errorf("only %v are left, of nine stores", stores)
	}
}

// A name made again before the old one's data is dropped is the new one's.
func TestAResetLeavesANameThatIsBackAlone(t *testing.T) {
	srv := newPersistedServer(t, t.TempDir())
	s := serverOf(t, srv)
	t.Cleanup(s.closeMessaging)
	fillAzure(t, srv, s)
	s.emptyForReset(s.store.List(nil)) // all are gone, and all are back
	if b := s.storage.Store().Account("stkept").Container("docs").Blob("a.txt"); b == nil {
		t.Error("the blob is gone")
	}
	if s.keyvault.Store().Vault("kv-kept").Secret("s") == nil {
		t.Error("the secret is gone")
	}
}
