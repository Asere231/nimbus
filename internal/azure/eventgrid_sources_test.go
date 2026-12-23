package azure

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/azure/storage"
)

// MORE EVENT GRID SOURCES: storage blob events and resource (ARM) events,
// into the same queue delivery Key Vault events use.
//
// Blob events (event-schema-blob-storage.md, read 2026-12-18): BlobCreated
// on Put Blob, Put Block List and Copy Blob once committed; BlobDeleted on
// Delete Blob; BlobTierChanged on Set Blob Tier; AsyncOperationInitiated for
// an archive rehydration or an unfinished copy, neither of which Nimbus has.
//
// Resource events (event-schema-resource-groups.md, same day): "created for
// PUT, PATCH, POST, and DELETE operations that are sent to
// management.azure.com. GET operations don't create events. Operations sent
// to the data plane ... don't create events."

// blob signs a data-plane blob request with the fixture account's key.
func (f *egFixture) blob(t *testing.T, method, pathAndQuery string, headers map[string]string, body string) int {
	t.Helper()
	const account = "stevents"
	req, _ := http.NewRequest(method, f.srv.URL+pathAndQuery, strings.NewReader(body))
	req.Host = account + ".blob." + f.az.storageSuffix()
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("x-ms-date", time.Now().UTC().Format(http.TimeFormat))
	req.Header.Set("x-ms-version", storage.APIVersion)
	if body != "" {
		req.ContentLength = int64(len(body))
	}
	a := f.az.storage.Store().Account(account)
	sig, err := storage.Sign(a.Keys[0], storage.StringToSign(req, account, storage.ServiceBlob, false))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "SharedKey "+account+":"+sig)
	res, err := f.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	_, _ = io.ReadAll(res.Body)
	return res.StatusCode
}

func (f *egFixture) container(t *testing.T, name string) {
	t.Helper()
	if code, b := do(t, f.srv, http.MethodPut, f.acct+"/blobServices/default/containers/"+name,
		map[string]any{"properties": map[string]any{}}); code >= 300 {
		t.Fatalf("container %s = %d: %v", name, code, b)
	}
}

func eventTypesOf(evs []map[string]any) []string {
	var out []string
	for _, e := range evs {
		out = append(out, str(e["eventType"])+" "+str(e["subject"]))
	}
	return out
}

func wantEvents(t *testing.T, got []map[string]any, exp ...string) {
	t.Helper()
	g := eventTypesOf(got)
	if strings.Join(g, "|") != strings.Join(exp, "|") {
		t.Errorf("events:\n got  %q\n want %q", g, exp)
	}
}

const blobSubj = "/blobServices/default/containers/docs/blobs/"

func TestBlobEventsReachAStorageQueue(t *testing.T) {
	f := newEventGridFixture(t)
	f.container(t, "docs")
	f.subscribe(t, f.acct+"/providers/Microsoft.EventGrid/eventSubscriptions/blobs",
		map[string]any{"destination": queueDest(f.acct, "kv")})
	bb := map[string]string{"x-ms-blob-type": "BlockBlob", "Content-Type": "text/plain"}

	if c := f.blob(t, "PUT", "/docs/a.txt", bb, "hello"); c != 201 {
		t.Fatalf("put blob = %d", c)
	}
	// A block alone is not a blob; its commit is.
	if c := f.blob(t, "PUT", "/docs/b.txt?comp=block&blockid=QUFB", nil, "abc"); c != 201 {
		t.Fatalf("put block = %d", c)
	}
	if got := f.messages(t, "kv"); len(got) != 1 {
		t.Fatalf("after put blob and an uncommitted block: %q", eventTypesOf(got))
	}
	if c := f.blob(t, "PUT", "/docs/b.txt?comp=blocklist", nil,
		`<?xml version="1.0" encoding="utf-8"?><BlockList><Latest>QUFB</Latest></BlockList>`); c != 201 {
		t.Fatalf("put block list = %d", c)
	}
	src := "https://stevents.blob." + f.az.storageSuffix() + "/docs/a.txt"
	if c := f.blob(t, "PUT", "/docs/c.txt", map[string]string{"x-ms-copy-source": src}, ""); c != 202 {
		t.Fatalf("copy blob = %d", c)
	}
	// Metadata, a snapshot and a lease change no blob's existence.
	f.blob(t, "PUT", "/docs/a.txt?comp=metadata", map[string]string{"x-ms-meta-k": "v"}, "")
	f.blob(t, "PUT", "/docs/a.txt?comp=snapshot", nil, "")
	f.blob(t, "PUT", "/docs/c.txt?comp=tier", map[string]string{"x-ms-access-tier": "Cool"}, "")
	f.blob(t, "PUT", "/docs/c.txt?comp=tier", map[string]string{"x-ms-access-tier": "Cool"}, "")
	if c := f.blob(t, "DELETE", "/docs/c.txt", nil, ""); c != 202 {
		t.Fatalf("delete = %d", c)
	}

	evs := f.messages(t, "kv")
	wantEvents(t, evs,
		"Microsoft.Storage.BlobCreated "+blobSubj+"b.txt",
		"Microsoft.Storage.BlobCreated "+blobSubj+"c.txt",
		"Microsoft.Storage.BlobTierChanged "+blobSubj+"c.txt",
		"Microsoft.Storage.BlobDeleted "+blobSubj+"c.txt")
	if len(evs) != 4 {
		return
	}
	apis := []string{"PutBlockList", "CopyBlob", "SetBlobTier", "DeleteBlob"}
	var last string
	for i, e := range evs {
		d, _ := e["data"].(map[string]any)
		if str(d["api"]) != apis[i] {
			t.Errorf("event %d api = %v, want %s", i, d["api"], apis[i])
		}
		if !strings.EqualFold(str(e["topic"]), f.acct) {
			t.Errorf("topic %v, want the account %s", e["topic"], f.acct)
		}
		if v, ok := e["dataVersion"]; !ok || v != "" {
			t.Errorf("dataVersion = %v, want \"\" as Microsoft's examples carry", v)
		}
		if str(d["blobType"]) != "BlockBlob" || !strings.HasSuffix(str(d["url"]), "/docs/"+strings.TrimPrefix(str(e["subject"]), blobSubj)) {
			t.Errorf("data %v", d)
		}
		seq := str(d["sequencer"])
		if seq <= last {
			t.Errorf("sequencer %q does not rise after %q", seq, last)
		}
		last = seq
	}
	tier, _ := evs[2]["data"].(map[string]any)
	if str(tier["accessTier"]) != "Cool" {
		t.Errorf("tier event %v", tier)
	}
	created, _ := evs[0]["data"].(map[string]any)
	if n, _ := created["contentLength"].(float64); n != 3 || str(created["eTag"]) == "" {
		t.Errorf("created data %v", created)
	}
}

// The first PUT in the test above is consumed by its own guard; this one
// pins Put Blob's own event and shape.
func TestPutBlobRaisesBlobCreated(t *testing.T) {
	f := newEventGridFixture(t)
	f.container(t, "docs")
	f.subscribe(t, f.acct+"/providers/Microsoft.EventGrid/eventSubscriptions/blobs",
		map[string]any{"destination": queueDest(f.acct, "kv")})
	f.blob(t, "PUT", "/docs/a.txt", map[string]string{"x-ms-blob-type": "BlockBlob", "Content-Type": "text/plain"}, "hello")
	evs := f.messages(t, "kv")
	wantEvents(t, evs, "Microsoft.Storage.BlobCreated "+blobSubj+"a.txt")
	if len(evs) == 1 {
		d, _ := evs[0]["data"].(map[string]any)
		if str(d["api"]) != "PutBlob" || str(d["contentType"]) != "text/plain" {
			t.Errorf("data %v", d)
		}
	}
}

// A snapshot-only delete leaves the blob, so it is not a BlobDeleted; a
// delete that takes the blob with its snapshots is.
func TestOnlyTakingTheBaseBlobIsABlobDeleted(t *testing.T) {
	f := newEventGridFixture(t)
	f.container(t, "docs")
	f.blob(t, "PUT", "/docs/a.txt", map[string]string{"x-ms-blob-type": "BlockBlob"}, "x")
	f.blob(t, "PUT", "/docs/a.txt?comp=snapshot", nil, "")
	f.subscribe(t, f.acct+"/providers/Microsoft.EventGrid/eventSubscriptions/blobs",
		map[string]any{"destination": queueDest(f.acct, "kv")})
	f.blob(t, "DELETE", "/docs/a.txt", map[string]string{"x-ms-delete-snapshots": "only"}, "")
	wantEvents(t, f.messages(t, "kv"))
	f.blob(t, "PUT", "/docs/a.txt?comp=snapshot", nil, "")
	f.blob(t, "DELETE", "/docs/a.txt", map[string]string{"x-ms-delete-snapshots": "include"}, "")
	wantEvents(t, f.messages(t, "kv"), "Microsoft.Storage.BlobDeleted "+blobSubj+"a.txt")
}

func TestAStorageSystemTopicDeliversOnlyItsAccount(t *testing.T) {
	f := newEventGridFixture(t)
	f.container(t, "docs")
	other := f.rg + "/providers/Microsoft.Storage/storageAccounts/stother"
	do(t, f.srv, "PUT", other, map[string]any{"location": "eastus", "kind": "StorageV2",
		"sku": map[string]any{"name": "Standard_LRS"}, "properties": map[string]any{}})
	for name, src := range map[string]string{"st-mine": f.acct, "st-other": other} {
		topic := f.rg + "/providers/Microsoft.EventGrid/systemTopics/" + name
		do(t, f.srv, "PUT", topic, map[string]any{"location": "eastus",
			"properties": map[string]any{"source": src, "topicType": "Microsoft.Storage.StorageAccounts"}})
		q := "kv"
		if name == "st-other" {
			q = "kv2"
		}
		f.subscribe(t, topic+"/eventSubscriptions/s", map[string]any{"destination": queueDest(f.acct, q)})
	}
	f.blob(t, "PUT", "/docs/a.txt", map[string]string{"x-ms-blob-type": "BlockBlob"}, "x")
	wantEvents(t, f.messages(t, "kv"), "Microsoft.Storage.BlobCreated "+blobSubj+"a.txt")
	wantEvents(t, f.messages(t, "kv2"))
}

func resourceTypesOf(evs []map[string]any) []string {
	var out []string
	for _, e := range evs {
		d, _ := e["data"].(map[string]any)
		out = append(out, str(e["eventType"])+" "+str(d["operationName"]))
	}
	return out
}

func TestResourceEventsFollowARMWrites(t *testing.T) {
	f := newEventGridFixture(t)
	f.subscribe(t, f.rg+"/providers/Microsoft.EventGrid/eventSubscriptions/arm",
		map[string]any{"destination": queueDest(f.acct, "kv2")})
	f.messages(t, "kv2") // the subscription's own write

	vnet := f.rg + "/providers/Microsoft.Network/virtualNetworks/vnet1"
	do(t, f.srv, "PUT", vnet, map[string]any{"location": "eastus",
		"properties": map[string]any{"addressSpace": map[string]any{"addressPrefixes": []any{"10.0.0.0/16"}}}})
	do(t, f.srv, "GET", vnet, nil)
	do(t, f.srv, "POST", f.acct+"/listKeys", nil)
	if code, _ := do(t, f.srv, "PUT", f.rg+"/providers/Microsoft.KeyVault/vaults/x_bad", map[string]any{"location": "eastus", "properties": map[string]any{}}); code != 400 {
		t.Fatalf("the failing write did not fail: %d", code)
	}
	do(t, f.srv, "DELETE", vnet, nil)

	evs := f.messages(t, "kv2")
	got := resourceTypesOf(evs)
	exp := []string{
		"Microsoft.Resources.ResourceWriteSuccess Microsoft.Network/virtualNetworks/write",
		"Microsoft.Resources.ResourceActionSuccess Microsoft.Storage/storageAccounts/listKeys/action",
		"Microsoft.Resources.ResourceWriteFailure Microsoft.KeyVault/vaults/write",
		"Microsoft.Resources.ResourceDeleteSuccess Microsoft.Network/virtualNetworks/delete",
	}
	if strings.Join(got, "|") != strings.Join(exp, "|") {
		t.Fatalf("resource events:\n got  %q\n want %q", got, exp)
	}
	e := evs[0]
	d, _ := e["data"].(map[string]any)
	if !strings.EqualFold(str(e["subject"]), vnet) || !strings.EqualFold(str(e["topic"]), f.rg) ||
		!strings.EqualFold(str(d["resourceUri"]), vnet) || str(d["status"]) != "Succeeded" ||
		str(d["resourceProvider"]) != "Microsoft.Network" || str(d["subscriptionId"]) != DefaultSubscriptionID {
		t.Errorf("write event %v", e)
	}
	if str(evs[2]["data"].(map[string]any)["status"]) != "Failed" {
		t.Errorf("failure event status %v", evs[2]["data"])
	}
}

// A resource-group subscription hears its own group; a subscription-scope
// one hears every group; and neither hears the data plane or Nimbus's own
// bookkeeping -- a container made through the data plane is mirrored into
// ARM, and that mirror is not a client's ARM write.
func TestResourceEventScopesAndWhatIsNotAnEvent(t *testing.T) {
	f := newEventGridFixture(t)
	f.container(t, "docs")
	other := sub + "/resourceGroups/rg-two"
	do(t, f.srv, "PUT", other, map[string]any{"location": "eastus"})
	f.subscribe(t, f.rg+"/providers/Microsoft.EventGrid/eventSubscriptions/rg",
		map[string]any{"destination": queueDest(f.acct, "kv")})
	f.subscribe(t, sub+"/providers/Microsoft.EventGrid/eventSubscriptions/all",
		map[string]any{"destination": queueDest(f.acct, "kv2"),
			"filter": map[string]any{"includedEventTypes": []any{"Microsoft.Resources.ResourceWriteSuccess"},
				"subjectBeginsWith": sub + "/resourceGroups/rg-two/"}})
	f.messages(t, "kv")
	f.messages(t, "kv2")

	do(t, f.srv, "PUT", other+"/providers/Microsoft.Network/virtualNetworks/v2", vnetBody())
	f.blob(t, "PUT", "/docs/a.txt", map[string]string{"x-ms-blob-type": "BlockBlob"}, "x")
	f.blob(t, "PUT", "/fresh?restype=container", nil, "")

	if got := f.messages(t, "kv"); len(got) != 0 {
		t.Errorf("the resource-group subscription heard %q", resourceTypesOf(got))
	}
	got := f.messages(t, "kv2")
	if len(got) != 1 || !strings.HasSuffix(str(got[0]["subject"]), "/virtualNetworks/v2") ||
		!strings.EqualFold(str(got[0]["topic"]), sub) {
		t.Errorf("the subscription-scope subscription heard %v", got)
	}
}

func TestResourceSystemTopicsDeliver(t *testing.T) {
	f := newEventGridFixture(t)
	for name, tt := range map[string][2]string{
		"st-rg":  {"Microsoft.Resources.ResourceGroups", f.rg},
		"st-sub": {"Microsoft.Resources.Subscriptions", sub},
	} {
		topic := f.rg + "/providers/Microsoft.EventGrid/systemTopics/" + name
		do(t, f.srv, "PUT", topic, map[string]any{"location": "global",
			"properties": map[string]any{"source": tt[1], "topicType": tt[0]}})
		q := "kv"
		if name == "st-sub" {
			q = "kv2"
		}
		f.subscribe(t, topic+"/eventSubscriptions/s", map[string]any{"destination": queueDest(f.acct, q),
			"filter": map[string]any{"subjectEndsWith": "/vnet9"}})
	}
	do(t, f.srv, "PUT", f.rg+"/providers/Microsoft.Network/virtualNetworks/vnet9", vnetBody())
	for _, q := range []string{"kv", "kv2"} {
		if got := f.messages(t, q); len(got) != 1 {
			t.Errorf("queue %s got %q", q, resourceTypesOf(got))
		}
	}
}

// A template deployment's inner writes are ARM writes too ("writing a new
// entry in the deployment history" is one of Microsoft's examples), though
// Nimbus makes them without going back through ServeHTTP.
func TestADeploymentsResourcesRaiseWriteEvents(t *testing.T) {
	f := newEventGridFixture(t)
	f.subscribe(t, f.rg+"/providers/Microsoft.EventGrid/eventSubscriptions/arm",
		map[string]any{"destination": queueDest(f.acct, "kv"),
			"filter": map[string]any{"subjectEndsWith": "/vnet-deployed"}})
	deploy(t, f.az, "rg-eg", "d1", `{
  "$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
  "contentVersion": "1.0.0.0",
  "resources": [{"type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-09-01",
    "name": "vnet-deployed", "location": "eastus",
    "properties": {"addressSpace": {"addressPrefixes": ["10.1.0.0/16"]}}}]
}`, nil)
	got := f.messages(t, "kv")
	if len(got) != 1 || str(got[0]["eventType"]) != "Microsoft.Resources.ResourceWriteSuccess" {
		t.Errorf("the deployed vnet raised %q", resourceTypesOf(got))
	}
}

// Sources Nimbus does not deliver from are still refused.
func TestOtherSourcesAreStillRefused(t *testing.T) {
	f := newEventGridFixture(t)
	vnet := f.rg + "/providers/Microsoft.Network/virtualNetworks/vnet1"
	do(t, f.srv, "PUT", vnet, vnetBody())
	web := f.rg + "/providers/Microsoft.EventGrid/systemTopics/st-web"
	do(t, f.srv, "PUT", web, map[string]any{"location": "eastus",
		"properties": map[string]any{"source": vnet, "topicType": "Microsoft.Web.Sites"}})
	// A topic whose type does not name its source's kind: a storage topic
	// type over a resource group would deliver nothing it promises.
	wrong := f.rg + "/providers/Microsoft.EventGrid/systemTopics/st-wrong"
	do(t, f.srv, "PUT", wrong, map[string]any{"location": "global",
		"properties": map[string]any{"source": f.rg, "topicType": "Microsoft.Storage.StorageAccounts"}})
	for _, id := range []string{vnet + "/providers/Microsoft.EventGrid/eventSubscriptions/s", web + "/eventSubscriptions/s", wrong + "/eventSubscriptions/s"} {
		code, body := do(t, f.srv, "PUT", id, map[string]any{"properties": map[string]any{"destination": queueDest(f.acct, "kv")}})
		if code != 400 || !strings.Contains(string(mustJSON(body)), "Key Vault, a storage account, an Event Grid namespace, a resource group or a subscription") {
			t.Errorf("PUT %s = %d %v", id, code, body)
		}
	}
}

// Put Blob creates a page or an append blob too, and that is the event; the
// page writes and appends after it raise nothing.
func TestPageAndAppendBlobsRaiseBlobCreatedOnlyAtCreate(t *testing.T) {
	f := newEventGridFixture(t)
	f.container(t, "docs")
	f.subscribe(t, f.acct+"/providers/Microsoft.EventGrid/eventSubscriptions/blobs",
		map[string]any{"destination": queueDest(f.acct, "kv")})
	if c := f.blob(t, "PUT", "/docs/p.vhd", map[string]string{"x-ms-blob-type": "PageBlob", "x-ms-blob-content-length": "512"}, ""); c != 201 {
		t.Fatalf("create page blob = %d", c)
	}
	if c := f.blob(t, "PUT", "/docs/p.vhd?comp=page", map[string]string{"x-ms-page-write": "update", "x-ms-range": "bytes=0-511"}, strings.Repeat("x", 512)); c != 201 {
		t.Fatalf("put page = %d", c)
	}
	if c := f.blob(t, "PUT", "/docs/l.log", map[string]string{"x-ms-blob-type": "AppendBlob"}, ""); c != 201 {
		t.Fatalf("create append blob = %d", c)
	}
	if c := f.blob(t, "PUT", "/docs/l.log?comp=appendblock", nil, "line"); c != 201 {
		t.Fatalf("append = %d", c)
	}
	evs := f.messages(t, "kv")
	wantEvents(t, evs, "Microsoft.Storage.BlobCreated "+blobSubj+"p.vhd", "Microsoft.Storage.BlobCreated "+blobSubj+"l.log")
	if len(evs) == 2 {
		for i, want := range []string{"PageBlob", "AppendBlob"} {
			if d, _ := evs[i]["data"].(map[string]any); str(d["blobType"]) != want {
				t.Errorf("event %d blobType %v, want %s", i, d["blobType"], want)
			}
		}
	}
}

// A snapshot's tier is its own, and the event's subject has no place for a
// snapshot's time, so re-tiering one raises nothing (Nimbus's reading).
func TestReTieringASnapshotRaisesNothing(t *testing.T) {
	f := newEventGridFixture(t)
	f.container(t, "docs")
	f.blob(t, "PUT", "/docs/a.txt", map[string]string{"x-ms-blob-type": "BlockBlob"}, "x")
	f.blob(t, "PUT", "/docs/a.txt?comp=snapshot", nil, "")
	snaps := f.az.storage.Store().Account("stevents").Container("docs").Snapshots("a.txt")
	if len(snaps) != 1 {
		t.Fatalf("snapshots: %d", len(snaps))
	}
	f.subscribe(t, f.acct+"/providers/Microsoft.EventGrid/eventSubscriptions/blobs",
		map[string]any{"destination": queueDest(f.acct, "kv")})
	if c := f.blob(t, "PUT", "/docs/a.txt?snapshot="+snaps[0].Snapshot+"&comp=tier", map[string]string{"x-ms-access-tier": "Cool"}, ""); c != 200 {
		t.Fatalf("snapshot set tier = %d", c)
	}
	wantEvents(t, f.messages(t, "kv"))
	// The control: the base blob re-tiered is an event.
	f.blob(t, "PUT", "/docs/a.txt?comp=tier", map[string]string{"x-ms-access-tier": "Cool"}, "")
	wantEvents(t, f.messages(t, "kv"), "Microsoft.Storage.BlobTierChanged "+blobSubj+"a.txt")
}

// The sequencer must rise even when the clock does not: two events in one
// tick, or a clock that has stepped back, would otherwise compare equal or
// backwards. Set the last value ahead of the clock and ask for the next.
func TestTheSequencerRisesWhenTheClockDoesNot(t *testing.T) {
	sequencer.Lock()
	saved := sequencer.last
	sequencer.last = time.Now().Add(time.Hour).UnixNano()
	ahead := fmt.Sprintf("%032x", sequencer.last)
	sequencer.Unlock()
	defer func() { sequencer.Lock(); sequencer.last = saved; sequencer.Unlock() }()
	if got := nextSequencer(); got <= ahead {
		t.Errorf("sequencer %s does not rise past %s", got, ahead)
	}
}
