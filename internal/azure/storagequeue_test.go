package azure

import "testing"

// azurerm 4.x creates azurerm_storage_queue through ARM when it is given
// storage_account_id, with go-azure-sdk storage/2025-08-01 storagequeues:
// QueueCreate expects exactly 200 and QueueDelete exactly 204. The generic
// 201 failed the NovaBank Batch Queue with "unexpected status 201".
//
// And the queue must then EXIST on the data plane, which is where every
// consumer reads it -- the Functions host's queue trigger above all. The
// same two-way rule containers already follow.
func TestAQueueCreatedThroughARMExistsInTheDataPlane(t *testing.T) {
	srv, _ := newTestServer(t)
	az := serverOf(t, srv)
	rg := sub + "/resourceGroups/rg-q"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	acct := rg + "/providers/Microsoft.Storage/storageAccounts/stnimbusq"
	do(t, srv, "PUT", acct, map[string]any{"location": "eastus", "kind": "StorageV2",
		"sku": map[string]any{"name": "Standard_LRS"}, "properties": map[string]any{}})

	qid := acct + "/queueServices/default/queues/batch-queue"
	if code, body := do(t, srv, "PUT", qid, map[string]any{
		"properties": map[string]any{"metadata": map[string]any{}},
	}); code != 200 {
		t.Fatalf("ARM queue create = %d, want 200: %v", code, body)
	}
	if code, _ := do(t, srv, "GET", qid, nil); code != 200 {
		t.Errorf("ARM queue GET = %d, want 200", code)
	}
	a := az.storage.Store().Account("stnimbusq")
	if a == nil || a.Queue("batch-queue") == nil {
		t.Fatal("a queue created through ARM is not visible to the data plane")
	}

	res := raw(t, srv, "DELETE", qid, "")
	if res.StatusCode != 204 {
		t.Errorf("ARM queue delete = %d, want 204", res.StatusCode)
	}
	if a.Queue("batch-queue") != nil {
		t.Error("a queue deleted through ARM still exists in the data plane")
	}
}
