package storage

import (
	"context"
	"net/http"
	"strconv"
	"strings"
)

// The queue and table SAS operation classifiers.
//
// One per service, sharing nothing with the blob one, because THE LETTERS
// MEAN DIFFERENT THINGS PER SERVICE. `p` is Process on a queue (get and
// delete messages) and Permissions on a blob; `r` is Query on a table and
// Read on a blob; `d` is Delete on both but of an entity rather than a
// blob. A single table keyed by letter would have to pick one meaning, and
// whichever it picked would be wrong on the other service -- the
// CloudWatch-tag trap, where two vocabularies describe one idea and each
// is invisible to the other's client.
//
// Each mirrors its own router (serveQueue/queueOp/messageOp,
// serveTable/tablesOp/entityOp) and lives beside the classifier they are
// all registered with, for the reason the AWS authorization work wrote
// down: a classifier that disagrees with its router authorizes one thing
// and serves another.
//
// Like the blob classifier these FAIL CLOSED. An operation neither can
// place is refused by authorizeSAS naming the request, never waved
// through.

// sasForbidden marks an operation on Microsoft's "a service SAS can't
// grant access to" list -- see sasOp.serviceCannot for the verbatim quote.
//
// It still carries the letter and the resource type an ACCOUNT SAS needs,
// because the list is about the token's kind and not about its letters.
// Until 2026-12-16 these carried a permission set no token could hold, so
// an account SAS -- which may do every one of them -- was refused by a
// message telling it to use an account SAS.
func sasForbidden(name, perms string, level byte) sasOp {
	return sasOp{name: name, perms: perms, level: level, serviceCannot: true}
}

// queueSASOperation classifies a queue data-plane request.
//
// Microsoft's "Permissions for a queue" table, verbatim:
//
//	Read    r  Read metadata and properties, including message count.
//	           Peek at messages.
//	Add     a  Add messages to the queue.
//	Update  u  Update messages in the queue. Note: Use the Process
//	           permission with Update so that you can first get the
//	           message that you want to update.
//	Process p  Get and delete messages from the queue.
func queueSASOperation(r *http.Request, queue, rest string) (sasOp, bool) {
	q := r.URL.Query()
	comp := q.Get("comp")

	// Account level. "List Queues | Queue (q) | Service (s) | List (l)",
	// and the service-properties document Nimbus serves for all four
	// services -- unclassifiable until 2026-12-16, so it was reachable by
	// no SAS at all, where the blob classifier has had a restype=="service"
	// case since it was written.
	//
	// Get and Set Queue Service Properties are a documented CONFLICT and
	// the choice is stated: the operation's own REST page says only "Only
	// the storage account owner may call this operation" and has no SAS
	// section at all, while create-account-sas's queue table lists "Get
	// Queue Service Properties | Queue (q) | Service (s) | Read (r)" and
	// "Set ... | Write (w)". The queue page carries one sentence where
	// the blob page carries a full Authorization section with RBAC and
	// SAS subsections, so it is read as stale and the page specifically
	// about the account SAS wins -- which is also what the blob
	// classifier already does with the same two sources. Marked
	// serviceCannot, so the owner-only reading still holds for a service
	// or delegation SAS and only an account SAS reaches it.
	if queue == "" {
		switch {
		case r.URL.Query().Get("restype") == "service":
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				return sasForbidden("getting queue service properties", "r", 's'), true
			}
			return sasForbidden("setting queue service properties", "w", 's'), true
		case comp == "list":
			return sasForbidden("listing queues", "l", 's'), true
		}
		return sasOp{}, false
	}

	// The queue itself.
	if rest == "" {
		switch {
		// Get and Set Queue ACL. Both pages name Entra ID and Shared Key
		// only, and create-account-sas has no row for either, so no SAS
		// reaches them, as none reaches a table's.
		case comp == "acl" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
			return sasForbidden("getting a queue ACL", "r", 'c'), true
		case comp == "acl" && r.Method == http.MethodPut:
			return sasForbidden("setting a queue ACL", "w", 'c'), true
		// "Set Queue Metadata | Queue (q) | Container (c) | Write (w)",
		// "Create Queue | ... | Create(c) or Write (w)",
		// "Delete Queue | ... | Delete (d)".
		case r.Method == http.MethodPut && comp == "metadata":
			return sasForbidden("writing queue metadata", "w", 'c'), true
		case r.Method == http.MethodPut && comp == "":
			return sasForbidden("creating a queue", "cw", 'c'), true
		case r.Method == http.MethodDelete:
			return sasForbidden("deleting a queue", "d", 'c'), true
		case r.Method == http.MethodGet || r.Method == http.MethodHead:
			// Get Queue Metadata and Get Queue Properties both answer
			// here, and both are Read -- "Read metadata and properties,
			// including message count".
			return sasOp{name: "read queue metadata", perms: "r", level: 'c'}, true
		}
		return sasOp{}, false
	}

	// The messages. rest is "messages" or "messages/{messageid}".
	head, messageID := splitBlobPath(rest)
	if !strings.EqualFold(head, "messages") {
		return sasOp{}, false
	}
	switch {
	case r.Method == http.MethodPost:
		return sasOp{name: "put message", perms: "a", level: 'o'}, true
	case r.Method == http.MethodGet:
		// A PEEK is Read and a GET is Process, and the difference is one
		// query parameter -- a peek leaves the message visible to
		// everybody else, where a get takes it off the queue for the
		// visibility timeout. Reading them alike would let a token with
		// `r` alone dequeue.
		if strings.EqualFold(q.Get("peekonly"), "true") {
			return sasOp{name: "peek messages", perms: "r", level: 'o'}, true
		}
		return sasOp{name: "get messages", perms: "p", level: 'o'}, true
	// "Clear Messages | Queue (q) | Object (o) | Delete (d)" -- the one
	// queue operation `d` is for, and the only message operation that is
	// not available to a service SAS.
	case r.Method == http.MethodDelete && messageID == "":
		return sasForbidden("clearing a queue", "d", 'o'), true
	case r.Method == http.MethodDelete:
		return sasOp{name: "delete message", perms: "p", level: 'o'}, true
	case r.Method == http.MethodPut:
		// Update Message needs Process as well, which is Microsoft's own
		// note on the Update row: the update carries the pop receipt that
		// only a GET hands out, so a client cannot update a message it was
		// never allowed to receive.
		return sasOp{name: "update message", perms: "u", also: 'p', level: 'o'}, true
	}
	return sasOp{}, false
}

// tableSASOperation classifies a table data-plane request.
//
// Microsoft's "Permissions for a table" table, verbatim:
//
//	Query  r  Get entities and query entities.
//	Add    a  Add entities. Note: Add and Update permissions are required
//	          for upsert operations.
//	Update u  Update entities. Note: Add and Update permissions are
//	          required for upsert operations.
//	Delete d  Delete entities.
func tableSASOperation(r *http.Request) (sasOp, bool) {
	path := strings.TrimPrefix(r.URL.Path, "/")

	// The service-properties document, which one handler serves for all
	// four services. Unclassifiable until 2026-12-16; see the queue
	// classifier above for the documented conflict and the choice taken --
	// "Get Table Service Properties | Table (t) | Service (s) | Read (r)",
	// "Set ... | Write (w)" on create-account-sas, against "Only the
	// storage account owner" on the operation's own page.
	// $batch, the entity group transaction. The envelope is NOT an operation
	// and grants nothing: `$batch` appears in neither create-account-sas nor
	// create-service-sas, and the entity-group-transactions page says "An
	// individual request within the change set is identical to a request made
	// when that operation is being called by itself" -- so each part is
	// authorized as itself, inside runBatch, which is the only place the
	// change set has been parsed. This gate only asks that the token be good
	// for SOMETHING on the table service, so that a token which can do
	// nothing is refused here rather than per part; the parts are the real
	// decision and are stricter. Without a case here the classifier would
	// fail closed and refuse a transaction to every SAS -- the shape this
	// file already records twice.
	if path == "$batch" {
		return sasOp{name: "entity group transaction", perms: "raud", level: 'o'}, true
	}

	if path == "" && r.URL.Query().Get("restype") == "service" {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			return sasForbidden("getting table service properties", "r", 's'), true
		}
		return sasForbidden("setting table service properties", "w", 's'), true
	}

	// "/Tables" and "/Tables('name')" manage the tables themselves, none
	// of which a service SAS may do.
	//
	// Note "Query Tables | Table (t) | Container (c) | List (l)" -- the
	// listing is CONTAINER level here, where List Queues and List
	// Containers are Service level. The one row on the page a guess gets
	// wrong, and nothing had exercised it because only an account SAS
	// reads the level.
	if name, isTables := tablesPath(path); isTables {
		switch {
		case r.Method == http.MethodPost:
			return sasForbidden("creating a table", "cw", 'c'), true
		case r.Method == http.MethodDelete:
			return sasForbidden("deleting a table", "d", 'c'), true
		case r.Method == http.MethodGet && name == "":
			return sasForbidden("listing tables", "l", 'c'), true
		case r.Method == http.MethodGet:
			// Reading one table's own entry is still a table operation
			// rather than an entity one, and the page's list covers
			// create, delete and list only -- so this is refused as
			// unclassifiable rather than claimed either way.
			return sasOp{}, false
		}
		return sasOp{}, false
	}

	// Get and Set Table ACL. Both pages say "Only the account owner may call
	// this operation", and create-account-sas has no row for either, so no
	// SAS reaches them; the letters and level are the container ACL's,
	// Nimbus's choice, for the refusal to name.
	if strings.EqualFold(r.URL.Query().Get("comp"), "acl") && !strings.ContainsAny(path, "/(") {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			return sasForbidden("getting a table ACL", "r", 'c'), true
		}
		return sasForbidden("setting a table ACL", "w", 'c'), true
	}

	table, _, _ := parseEntityPath(path)
	if table == "" {
		return sasOp{}, false
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		return sasOp{name: "query entities", perms: "r", level: 'o'}, true
	case http.MethodPost:
		return sasOp{name: "insert entity", perms: "a", level: 'o'}, true
	case http.MethodPut:
		// A PUT on an entity is an UPSERT: it creates when the entity is
		// absent and replaces when it is there, so one letter cannot say
		// what it may do. Microsoft says so on both rows -- "Add and
		// Update permissions are required for upsert operations" -- and
		// `also` is what expresses it, the same field x-ms-if-tags needed.
		return sasOp{name: "upsert entity", perms: "u", also: 'a', level: 'o'}, true
	case "MERGE", http.MethodPatch:
		// A merge updates an entity that must already exist, so Update
		// alone is enough.
		return sasOp{name: "merge entity", perms: "u", level: 'o'}, true
	case http.MethodDelete:
		return sasOp{name: "delete entity", perms: "d", level: 'o'}, true
	}
	return sasOp{}, false
}

// tableOfPath is the table a request addresses, for the canonical
// resource the signature covers. "/Tables('t1')" names t1, an entity path
// names its own table, and "/t1()" is a query over t1.
func tableOfPath(p string) string {
	p = strings.TrimPrefix(p, "/")
	if name, isTables := tablesPath(p); isTables {
		return name
	}
	table, _, _ := parseEntityPath(p)
	return table
}

// checkTableRange enforces the key range a table SAS carries.
//
// Microsoft: "Table queries return only results that are within the
// range, and attempts to use the shared access signature to add, update,
// or delete entities outside this range will fail." Both halves are
// enforced, and FILTERING THE QUERY is the half that is easy to skip and
// silently wrong: a token scoped to one partition would otherwise read
// the whole table with nothing failing anywhere -- the FilterExpression
// trap on an authorization boundary.
//
// This decides the half about a NAMED entity. The query half is applied
// where the entities are serialised, because a query names no entity to
// refuse: refusing it would answer 403 to a request Microsoft says
// should answer 200 with fewer rows.
//
// The comparison is Microsoft's own constraint table, verbatim:
//
//	startPk           partitionKey >= startPk
//	endPk             partitionKey <= endPk
//	startPk, startRk  (partitionKey > startPk) ||
//	                  (partitionKey == startPk && rowKey >= startRk)
//	endPk, endRk      (partitionKey < endPk) ||
//	                  (partitionKey == endPk && rowKey <= endRk)
//
// So a range naming only the partition keys bounds the partition and says
// nothing about the row, and "Key values are inclusive" at both ends.
func (t *sasToken) checkTableRange(r *http.Request) *accessRefusal {
	if !t.hasTableRange() {
		return nil
	}
	path := strings.TrimPrefix(r.URL.Path, "/")
	_, pk, rk := parseEntityPath(path)
	if pk == "" && rk == "" {
		// A query or an insert. An INSERT names its entity in the body,
		// which is checked by the handler through rangeAllows; a query is
		// filtered as it is served.
		return nil
	}
	if t.rangeAllows(pk, rk) {
		return nil
	}
	return refuse("AuthorizationPermissionMismatch",
		"This SAS is scoped to the table key range "+t.rangeDescription()+
			", and the entity (PartitionKey="+strconv.Quote(pk)+", RowKey="+strconv.Quote(rk)+
			") is outside it.")
}

// hasTableRange reports whether any of the four bounds was signed.
func (t *sasToken) hasTableRange() bool {
	return t.startPK != "" || t.startRK != "" || t.endPK != "" || t.endRK != ""
}

// rangeAllows is Microsoft's constraint table. An absent bound is no
// bound: "If they're omitted, there's no lower bound on the table
// entities that can be accessed."
func (t *sasToken) rangeAllows(pk, rk string) bool {
	if t.startPK != "" {
		if t.startRK != "" {
			if !(pk > t.startPK || (pk == t.startPK && rk >= t.startRK)) {
				return false
			}
		} else if pk < t.startPK {
			return false
		}
	}
	if t.endPK != "" {
		if t.endRK != "" {
			if !(pk < t.endPK || (pk == t.endPK && rk <= t.endRK)) {
				return false
			}
		} else if pk > t.endPK {
			return false
		}
	}
	return true
}

func (t *sasToken) rangeDescription() string {
	parts := []string{}
	for _, f := range []struct{ name, val string }{
		{"spk", t.startPK}, {"srk", t.startRK}, {"epk", t.endPK}, {"erk", t.endRK},
	} {
		if f.val != "" {
			parts = append(parts, f.name+"="+f.val)
		}
	}
	return strings.Join(parts, " ")
}

// --- carrying the range to the handler ---------------------------------
//
// Two halves of the key range cannot be decided in authorizeSAS: an INSERT
// names its entity in the BODY, which only the handler has decoded, and a
// QUERY names no entity at all and must answer 200 with fewer rows rather
// than 403. So the range rides on the request's context from the one place
// that has the token to the one place that has the entities -- which is
// also what keeps the table handler from knowing anything about SAS beyond
// "is this entity in reach".

type tableRangeKey struct{}

// withTableRange puts the token's key range on the request, when it has
// one. A token with no range puts nothing there, so every existing path is
// byte-for-byte unchanged.
func withTableRange(r *http.Request, t *sasToken) *http.Request {
	if t == nil || !t.hasTableRange() {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), tableRangeKey{}, t))
}

// tableRangeOf returns the range a request is bound by, or nil.
func tableRangeOf(r *http.Request) *sasToken {
	t, _ := r.Context().Value(tableRangeKey{}).(*sasToken)
	return t
}

// entityInReach reports whether a request may touch this entity. True when
// the request carries no range at all, which is every request that is not
// a ranged table SAS.
func entityInReach(r *http.Request, pk, rk string) bool {
	t := tableRangeOf(r)
	return t == nil || t.rangeAllows(pk, rk)
}

// refuseOutOfRange is the 403 for an entity outside the token's range,
// shared by the handler's insert path and authorizeSAS so the two cannot
// word it differently.
func refuseOutOfRange(w http.ResponseWriter, r *http.Request, pk, rk string) {
	t := tableRangeOf(r)
	desc := ""
	if t != nil {
		desc = t.rangeDescription()
	}
	WriteError(w, 403, "AuthorizationPermissionMismatch",
		"This SAS is scoped to the table key range "+desc+
			", and the entity (PartitionKey="+strconv.Quote(pk)+", RowKey="+strconv.Quote(rk)+
			") is outside it.")
}
