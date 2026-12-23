package azure

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/azure/storage"
	"github.com/Asere231/nimbus/internal/core"
)

// EVENT GRID SOURCES beyond Key Vault: a storage account's blob events and
// a resource group's or subscription's resource events, delivered by the
// same queue delivery (eventgrid_delivery.go).
//
// Blob events, from event-schema-blob-storage.md (read 2026-12-18):
// BlobCreated on Put Blob, Put Block List and Copy Blob, BlobDeleted on
// Delete Blob, BlobTierChanged on Set Blob Tier. The fourth core type,
// AsyncOperationInitiated, NEVER fires here: it reports an archive
// rehydration or a copy that has not finished, and Nimbus does both at once.
// The subject is `/blobServices/default/containers/{c}/blobs/{name}`, the
// topic the account's id, `dataVersion` empty, as Microsoft's examples are.
// `requestId` and `storageDiagnostics` are left out: the first names a
// response the storage package has already sent, the second is internal to
// Azure.
//
// Resource events, from event-schema-resource-groups.md (same day): "created
// for PUT, PATCH, POST, and DELETE operations that are sent to
// management.azure.com. GET operations don't create events. Operations sent
// to the data plane ... don't create events." So they are raised from the
// client's ARM request -- in ServeHTTP, which knows the status -- and from
// the writes a template deployment makes for it, and from nothing else:
// a data-plane container mirrored into ARM, a provisioning goroutine moving
// a state along, a parent/child mirror are Nimbus's own bookkeeping and no
// client asked ARM for them. Success or Failure is read off the status, a
// 4xx or 5xx being Failure, which is Nimbus's reading: the page says when
// each is raised, not how ARM decides. The Cancel types never fire, as
// nothing here is cancelled. A write answered 201 or 202 while its resource
// is still provisioning is reported then, not when it settles.

const (
	storageTopicType       = "Microsoft.Storage.StorageAccounts"
	resourceGroupTopicType = "Microsoft.Resources.ResourceGroups"
	subscriptionTopicType  = "Microsoft.Resources.Subscriptions"
)

// sourceTopicType is the system topic type of an id Nimbus delivers events
// from, or "" for anything else.
func sourceTopicType(id string) string {
	segs := strings.Split(strings.Trim(id, "/"), "/")
	n := len(segs)
	switch {
	case isVaultID(id):
		return keyVaultTopicType
	case n >= 4 && eq(segs[n-4], "providers") && eq(segs[n-3], "Microsoft.EventGrid") && eq(segs[n-2], "topics"):
		return customTopicType
	case n >= 4 && eq(segs[n-4], "providers") && eq(segs[n-3], "Microsoft.EventGrid") && eq(segs[n-2], "namespaces"):
		return namespaceTopicType
	case isDomainID(id) || isDomainTopicID(id):
		return domainTopicType
	case n == 2 && eq(segs[0], "subscriptions"):
		return subscriptionTopicType
	case n == 4 && eq(segs[0], "subscriptions") && eq(segs[2], "resourceGroups"):
		return resourceGroupTopicType
	case n >= 4 && eq(segs[n-4], "providers") && eq(segs[n-3], "Microsoft.Storage") && eq(segs[n-2], "storageAccounts"):
		return storageTopicType
	}
	return ""
}

// --- blob events -------------------------------------------------------------

// sequencer is the blob event's `sequencer`, which Microsoft calls an
// opaque string "Users can use standard string comparison to understand the
// relative sequence" of. A counter that starts from the clock keeps rising
// across a restart, as long as the clock does.
var sequencer struct {
	sync.Mutex
	last int64
}

func nextSequencer() string {
	sequencer.Lock()
	defer sequencer.Unlock()
	n := time.Now().UnixNano()
	if n <= sequencer.last {
		n = sequencer.last + 1
	}
	sequencer.last = n
	return fmt.Sprintf("%032x", n)
}

// deliverBlobEvent is the storage handler's OnBlobEvent.
func (s *Server) deliverBlobEvent(ev storage.BlobEvent) {
	acct := s.storageAccountID(ev.Account)
	if acct == "" {
		return
	}
	eventType := "Microsoft.Storage." + ev.Type
	subject := "/blobServices/default/containers/" + ev.Container + "/blobs/" + ev.Blob
	at := time.Now().UTC()
	data := map[string]any{
		"api": ev.API, "contentType": ev.ContentType, "blobType": ev.BlobType,
		"url":       "https://" + ev.Account + ".blob." + s.storageSuffix() + "/" + ev.Container + "/" + ev.Blob,
		"sequencer": nextSequencer(),
	}
	// What each type carries follows Microsoft's examples: a deletion has
	// no length and no ETag, a tier change no ETag.
	switch ev.Type {
	case "BlobCreated":
		data["eTag"], data["contentLength"] = ev.ETag, ev.ContentLength
	case "BlobTierChanged":
		data["contentLength"], data["accessTier"] = ev.ContentLength, ev.AccessTier
		if ev.PreviousTier != "" {
			data["previousTier"] = ev.PreviousTier
		}
	}
	s.publish(acct, storageTopicType, eventType, subject, at, func(schema string) []byte {
		return gridEventJSON(schema, acct, subject, eventType, at, "", data)
	})
}

// storageAccountID is the ARM id of a data-plane account, in the casing it
// was created with, or "" when no ARM resource stands behind it.
func (s *Server) storageAccountID(name string) string {
	found := s.store.List(func(r *core.Resource) bool {
		return r.Cloud == "azure" && eq(r.Type, typeStorageAccount) && strings.EqualFold(r.Name, name)
	})
	if len(found) == 0 {
		return ""
	}
	var b map[string]any
	_ = json.Unmarshal(found[0].Body, &b)
	if id := str(b["id"]); id != "" {
		return id
	}
	return found[0].ID
}

// gridEventJSON is one event in a subscription's schema.
func gridEventJSON(schema, topic, subject, eventType string, at time.Time, dataVersion string, data map[string]any) []byte {
	when := at.UTC().Format(time.RFC3339Nano)
	var out map[string]any
	if eq(schema, "CloudEventSchemaV1_0") {
		out = map[string]any{
			"id": newUUID(), "source": topic, "subject": subject, "type": eventType,
			"time": when, "data": data, "specversion": "1.0",
		}
	} else {
		out = map[string]any{
			"id": newUUID(), "topic": topic, "subject": subject, "eventType": eventType,
			"eventTime": when, "data": data, "dataVersion": dataVersion, "metadataVersion": "1",
		}
	}
	raw, _ := json.Marshal(out)
	return raw
}

// --- resource events ---------------------------------------------------------

// resourceEvent reports one client ARM request to the resource group and
// the subscription it falls in. Called from ServeHTTP once the status is
// known, and for each write a deployment makes on a client's behalf.
func (s *Server) resourceEvent(r *http.Request, status int) {
	t, parsed := parseTarget(r.URL.Path)
	if !parsed || t.ID == "" || t.Type == "" {
		return
	}
	var verb, kind string
	switch r.Method {
	case http.MethodPut, http.MethodPatch:
		verb, kind = "write", "Write"
	case http.MethodDelete:
		verb, kind = "delete", "Delete"
	case http.MethodPost:
		// A POST's verb is already on the end of the Type.
		verb, kind = "action", "Action"
	default:
		return
	}
	outcome, state := "Success", "Succeeded"
	if status >= 400 {
		outcome, state = "Failure", "Failed"
	}
	subID := subscriptionOf(t.ID)
	if subID == "" {
		return
	}
	// For a POST parseTarget's ID is already the resource the action is
	// on, so a listKeys is an event about the account. The stored casing
	// is the one Azure would report.
	resource := t.ID
	if res, err := s.store.Get(resource); err == nil {
		resource = res.ID
		var b map[string]any
		if json.Unmarshal(res.Body, &b) == nil && str(b["id"]) != "" {
			resource = str(b["id"])
		}
	}
	operation := t.Type + "/" + verb
	eventType := "Microsoft.Resources.Resource" + kind + outcome
	provider := t.Type
	if i := strings.Index(provider, "/"); i > 0 {
		provider = provider[:i]
	}
	at := time.Now().UTC()
	data := map[string]any{
		"authorization":    map[string]any{"scope": resource, "action": operation},
		"correlationId":    newUUID(),
		"resourceProvider": provider,
		"resourceUri":      resource,
		"operationName":    operation,
		"status":           state,
		"subscriptionId":   subID,
		"tenantId":         s.cfg.TenantID,
	}
	if oid := objectIDFromToken(r.Header.Get("Authorization")); oid != "" {
		data["claims"] = map[string]any{"http://schemas.microsoft.com/identity/claims/objectidentifier": oid}
	}
	// Microsoft: httpRequest "is only included when updating an existing
	// resource or deleting a resource". A PUT cannot be told apart from a
	// create once it has been answered, so it is given on PATCH, DELETE
	// and POST only.
	if r.Method != http.MethodPut {
		data["httpRequest"] = map[string]any{
			"clientIpAddress": callerIP(r), "method": r.Method, "url": r.URL.String(),
		}
	}
	topics := []struct{ id, topicType string }{{"/subscriptions/" + subID, subscriptionTopicType}}
	if rg := resourceGroupOf(resource); rg != "" {
		topics = append(topics, struct{ id, topicType string }{"/subscriptions/" + subID + "/resourceGroups/" + rg, resourceGroupTopicType})
	}
	for _, tp := range topics {
		topic := tp.id
		s.publish(topic, tp.topicType, eventType, resource, at, func(schema string) []byte {
			return gridEventJSON(schema, topic, resource, eventType, at, "2", data)
		})
	}
}
