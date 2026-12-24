package storage

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Asere231/nimbus/internal/azure/abac"
)

// What a bearer token may do.
//
// Shared Key is the account's whole authority and a SAS carries its own, so
// each decides by itself. A bearer token names a PRINCIPAL, and what that
// principal may do is its role assignments' business -- so a request carrying
// one has two questions to answer, and until 2026-12-19 neither was asked:
// any text after "Bearer " read, wrote and deleted.
//
//	is this a token for storage at all?   Handler.Bearer, always
//	do its roles grant the operation?     Handler.Authorize, under --enforce-iam
//
// The actions are Microsoft's own table, operation by operation:
// learn.microsoft.com/rest/api/storageservices/authorize-with-azure-active-directory,
// "Permissions for calling data operations", read 2026-12-19. Which operation
// a request IS comes from the classifiers a SAS is judged by, so the two
// cannot disagree about that.

const (
	actStorage    = "Microsoft.Storage/storageAccounts/"
	actContainers = actStorage + "blobServices/containers"
	actBlobs      = actContainers + "/blobs/"
	actQueues     = actStorage + "queueServices/queues"
	actMessages   = actQueues + "/messages/"
	actTables     = actStorage + "tableServices/tables"
	actEntities   = actTables + "/entities/"
)

// IsDataAction says which axis of a role grants a storage action. The
// CONTENTS of a container, queue or table are data actions; the thing holding
// them, and its ACL, is a control-plane action even on the data plane.
func IsDataAction(action string) bool {
	a := strings.ToLower(action)
	for _, p := range []string{actBlobs, actMessages, actEntities, actFiles, actFileRead, actFileWrite} {
		if strings.HasPrefix(a, strings.ToLower(p)) {
			return true
		}
	}
	return false
}

// DataActions lists the storage actions on the data axis that Nimbus asks
// for, for the explainer.
func DataActions() []string {
	return []string{
		actBlobs + "read", actBlobs + "write", actBlobs + "add/action", actBlobs + "delete",
		actBlobs + "tags/read", actBlobs + "tags/write", actBlobs + "filter/action",
		actBlobs + "move/action", actBlobs + "manageOwnership/action", actBlobs + "modifyPermissions/action",
		actMessages + "read", actMessages + "write", actMessages + "add/action",
		actMessages + "process/action", actMessages + "delete",
		actEntities + "read", actEntities + "write", actEntities + "add/action",
		actEntities + "update/action", actEntities + "delete",
		actFiles + "read", actFiles + "write", actFiles + "modifypermissions/action", actFileRead, actFileWrite,
	}
}

// need is what an operation asks of a principal: ANY of these sets, and
// within a set every action. Microsoft writes it "X or (Y and Z)".
type need [][]string

func one(actions ...string) need {
	var n need
	for _, a := range actions {
		n = append(n, []string{a})
	}
	return n
}

// and requires one more action whichever set is satisfied.
func (n need) and(action string) need {
	out := make(need, len(n))
	for i, set := range n {
		out[i] = append(append([]string{}, set...), action)
	}
	return out
}

func (n need) String() string {
	var sets []string
	for _, set := range n {
		s := strings.Join(set, " and ")
		if len(set) > 1 && len(n) > 1 {
			s = "(" + s + ")"
		}
		sets = append(sets, s)
	}
	return strings.Join(sets, " or ")
}

// bearerNeed is what a request asks of the principal calling it: the
// operation's name, its actions, and the container, queue or table they are
// asked at ("" for the account). ok is false for a request nothing here
// recognises, which is refused to a principal whose roles decide.
//
// exists says whether the blob addressed is there already. `add/action`
// permits making a blob and never replacing one, so it depends on that.
func bearerNeed(r *http.Request, svc Service, exists func(container, blob string) bool) (name string, n need, scope string, ok bool) {
	switch svc {
	case ServiceBlob, ServiceDFS:
		container, blob := splitBlobPath(r.URL.Path)
		if svc == ServiceDFS {
			blob = strings.Trim(blob, "/")
		}
		op, known := blobOperation(r, svc, container, blob)
		if !known {
			return "", nil, container, false
		}
		fresh := blob != "" && op.level == 'o' && !exists(container, blob)
		if svc == ServiceDFS {
			return op.name, dfsNeed(r, op, fresh), container, true
		}
		return op.name, blobNeed(r, op, fresh), container, true
	case ServiceQueue:
		queue, rest := splitBlobPath(r.URL.Path)
		op, known := queueSASOperation(r, queue, rest)
		if !known {
			return "", nil, queue, false
		}
		return op.name, queueNeeds[op.name], queue, true
	case ServiceTable:
		name, n, ok = tableNeed(r)
		return name, n, tableOfPath(r.URL.Path), ok
	case ServiceFile:
		share, path := splitBlobPath(r.URL.Path)
		op, known := fileOperation(r, share, strings.Trim(path, "/"), false)
		if !known {
			return "", nil, share, false
		}
		return op.name, fileNeed(r, op), share, true
	}
	return "", nil, "", false
}

// blobNeed is Microsoft's blob table. fresh is true when the blob addressed
// does not exist yet, which is when `add/action` alone is enough.
func blobNeed(r *http.Request, op sasOp, fresh bool) need {
	var n need
	switch op.name {
	case "get service properties":
		n = one(actStorage + "blobServices/read")
	case "set service properties":
		n = one(actStorage + "blobServices/write")
	case "list containers":
		n = one(actContainers + "/read")
	case "find blobs by tags":
		n = one(actBlobs + "filter/action")
	case "delete blob version":
		n = one(actBlobs + "deleteBlobVersion/action")
	case "permanently delete a blob":
		n = one(actBlobs + "permanentDelete/action")
	case "create container", "undelete blob", "restore container", "lease container", "set container metadata":
		n = one(actContainers + "/write")
	case "set container acl":
		n = one(actContainers + "/setAcl/action")
	case "delete container":
		n = one(actContainers + "/delete")
	case "read container properties":
		n = one(actContainers + "/read")
		if strings.EqualFold(r.URL.Query().Get("comp"), "acl") {
			n = one(actContainers + "/getAcl/action")
		}
	case "list blobs", "read blob", "get page ranges":
		n = one(actBlobs + "read")
	case "delete blob":
		n = one(actBlobs + "delete")
	case "get blob tags":
		n = one(actBlobs + "tags/read")
	case "set blob tags":
		n = one(actBlobs + "tags/write")
	case "snapshot blob", "append block", "abort copy blob":
		// The first two cannot replace what is there, so add is always enough.
		// Abort Copy Blob's page names both, as Copy Blob's does.
		n = one(actBlobs+"write", actBlobs+"add/action")
	case "put blob", "copy blob":
		n = one(actBlobs + "write")
		if fresh {
			n = one(actBlobs+"write", actBlobs+"add/action")
		}
	default:
		// Blocks, pages, metadata, properties, tier and leases, every one of
		// which Microsoft lists as write.
		n = one(actBlobs + "write")
	}
	// The same two header rules a SAS's `t` answers: a tag CONDITION reads
	// the tags, and tags sent with a write write them.
	if r.Header.Get(ifTagsHeader) != "" || r.Header.Get(srcIfTagsHeader) != "" {
		n = n.and(actBlobs + "tags/read")
	}
	if writesTags(r) {
		n = n.and(actBlobs + "tags/write")
	}
	return n
}

// queueNeeds is Microsoft's queue table, by the classifier's names.
//
// One row differs. The table gives Set Queue Service Properties
// `queueServices/read`, which would let a reader change them; Microsoft's own
// permissions list has `queueServices/write`, "Returns the result of setting
// queue service properties", and that is what is asked for here.
var queueNeeds = map[string]need{
	"getting queue service properties": one(actStorage + "queueServices/read"),
	"setting queue service properties": one(actStorage + "queueServices/write"),
	"listing queues":                   one(actQueues + "/read"),
	"writing queue metadata":           one(actQueues + "/write"),
	"getting a queue ACL":              one(actQueues + "/getAcl/action"),
	"setting a queue ACL":              one(actQueues + "/setAcl/action"),
	"creating a queue":                 one(actQueues + "/write"),
	"deleting a queue":                 one(actQueues + "/delete"),
	"read queue metadata":              one(actQueues + "/read"),
	"put message":                      one(actMessages+"add/action", actMessages+"write"),
	"peek messages":                    one(actMessages + "read"),
	"get messages":                     {{actMessages + "process/action"}, {actMessages + "delete", actMessages + "read"}},
	"clearing a queue":                 one(actMessages + "delete"),
	"delete message":                   one(actMessages+"process/action", actMessages+"delete"),
	"update message":                   one(actMessages + "write"),
}

// tableNeed is Microsoft's table rows. A $batch needs nothing for its
// envelope ("Sub-operation authorizes separately"), which authorizeBatchPart
// does.
func tableNeed(r *http.Request) (string, need, bool) {
	path := strings.TrimPrefix(r.URL.Path, "/")
	// Reading one table's own entry, which no SAS table classifies.
	if name, isTables := tablesPath(path); isTables && name != "" && r.Method == http.MethodGet {
		return "reading a table", one(actTables + "/read"), true
	}
	op, known := tableSASOperation(r)
	if !known {
		return "", nil, false
	}
	upsert := need{{actEntities + "write"}, {actEntities + "add/action", actEntities + "update/action"}}
	update := one(actEntities+"write", actEntities+"update/action")
	switch op.name {
	case "entity group transaction":
		return op.name, nil, true
	case "getting table service properties":
		return op.name, one(actStorage + "tableServices/read"), true
	case "setting table service properties":
		return op.name, one(actStorage + "tableServices/write"), true
	case "creating a table":
		return op.name, one(actTables + "/write"), true
	case "deleting a table":
		return op.name, one(actTables + "/delete"), true
	case "listing tables", "getting a table ACL":
		return op.name, one(actTables + "/read"), true
	case "setting a table ACL":
		// No data action names a table ACL; the table's own write is
		// Nimbus's choice.
		return op.name, one(actTables + "/write"), true
	case "query entities":
		return op.name, one(actEntities + "read"), true
	case "insert entity":
		return op.name, one(actEntities+"write", actEntities+"add/action"), true
	case "delete entity":
		return op.name, one(actEntities + "delete"), true
	case "upsert entity", "merge entity":
		// If-Match is what makes it an update of an entity that must be
		// there; without one it also makes the entity.
		if r.Header.Get("If-Match") != "" {
			return op.name, update, true
		}
		return op.name, upsert, true
	}
	return "", nil, false
}

// grants asks the RBAC evaluator for a need, and names what is missing.
func (h *Handler) grants(oid, account, container string, n need, facts abac.Facts) (bool, string) {
	if h.Authorize == nil || len(n) == 0 {
		return true, ""
	}
	why := ""
	for _, set := range n {
		all := true
		for _, action := range set {
			ok, reason := h.Authorize(RBACRequest{ObjectID: oid, Account: account,
				Container: container, Action: action, Data: IsDataAction(action), Facts: facts})
			if !ok {
				all = false
				// Of several ways in, the one a role grants and something
				// else stopped says more than one no role grants.
				if why == "" || strings.HasPrefix(why, "nothing grants ") {
					why = reason
				}
				break
			}
		}
		if all {
			return true, ""
		}
	}
	return false, why
}

// authorizeBearer decides a request whose only credential is a bearer token.
func (h *Handler) authorizeBearer(r *http.Request, a *Account, svc Service) *accessRefusal {
	if h.Bearer != nil {
		if why := h.Bearer(r, a.Name, string(svc)); why != "" {
			return &accessRefusal{Status: http.StatusUnauthorized, Code: "InvalidAuthenticationInfo", Msg: why}
		}
	}
	if svc == ServiceFile {
		share, path := splitBlobPath(r.URL.Path)
		if op, known := fileOperation(r, share, strings.Trim(path, "/"), false); known {
			if ref := missingIntent(r, op); ref != nil {
				return ref
			}
		}
	}
	if h.Authorize == nil {
		return nil
	}
	// Get User Delegation Key asks for its own action, with its own message.
	if (svc == ServiceBlob || svc == ServiceFile) && r.URL.Query().Get("comp") == "userdelegationkey" {
		return nil
	}
	oid, _, _ := bearerClaims(r.Header.Get("Authorization"))
	name, n, scope, ok := bearerNeed(r, svc, func(container, blob string) bool {
		c := a.Container(container)
		return c != nil && c.Blob(blob) != nil
	})
	if !ok {
		// Asked with no action, so a caller no role governs still reaches the
		// handler and its own answer.
		if allowed, _ := h.Authorize(RBACRequest{ObjectID: oid, Account: a.Name, Container: scope}); allowed {
			return nil
		}
		return refuse("AuthorizationPermissionMismatch", "Nimbus cannot work out which permission this operation "+
			"needs, so it is refused: "+r.Method+" "+strconv.Quote(r.URL.Path)+" "+strconv.Quote(r.URL.RawQuery)+".")
	}
	op, path := sasOp{name: name}, ""
	if svc == ServiceBlob || svc == ServiceDFS {
		_, path = splitBlobPath(r.URL.Path)
	}
	if svc == ServiceDFS {
		path = strings.Trim(path, "/")
		op, _ = dfsOperation(r, scope, path)
		n = h.needFor(r, a, svc, op, scope, path, oid)
	}
	if why, allowed := h.rolesOrACLs(r, a, svc, op, scope, path, oid, n); !allowed {
		return bearerMismatch(oid, name, scope, a.Name, n, why)
	}
	return nil
}

func bearerMismatch(oid, op, scope, account string, n need, why string) *accessRefusal {
	where := "storage account " + account
	if scope != "" {
		where = strconv.Quote(scope) + " in " + where
	}
	return refuse("AuthorizationPermissionMismatch", "This request is not authorized to perform this operation using "+
		"this permission: "+op+" needs "+n.String()+" on "+where+", and the role assignments of principal "+oid+
		" do not grant it: "+why)
}

// mayReadSource decides the SOURCE of a copy for a bearer caller. Microsoft
// gives Copy Blob two rows, and the second is "For source blob in the same
// storage account: .../blobs/read" -- at the source's own container, which
// may be one the caller cannot see.
func (h *Handler) mayReadSource(r *http.Request, a *Account, u *url.URL) *accessRefusal {
	oid, _, _ := bearerClaims(r.Header.Get("Authorization"))
	container, path := splitBlobPath(u.Path)
	n, op := one(actBlobs+"read"), "read blob"
	if u.Query().Get("comp") == "tags" { // copyTags asks this second question
		n, op = one(actBlobs+"tags/read"), "get blob tags"
	} else if h.sourceService(u) == ServiceFile {
		n = one(actFiles + "read").and(actFileRead)
	}
	if r.Header.Get(srcIfTagsHeader) != "" {
		n = n.and(actBlobs + "tags/read")
	}
	// The source as a request of its own, which is how a condition sees it.
	read := &http.Request{Method: http.MethodGet, URL: u, Header: http.Header{}}
	if v := r.Header.Get(srcIfTagsHeader); v != "" {
		read.Header.Set(ifTagsHeader, v)
	}
	if why, ok := h.rolesOrACLs(read, a, h.sourceService(u), sasOp{name: op}, container, path, oid, n); !ok {
		return bearerMismatch(oid, "reading the copy source", container, a.Name, n, why)
	}
	return nil
}

// BearerActions is what a request asks of a bearer token's principal, as
// Microsoft writes it ("X or (Y and Z)"), or "" for one nothing here maps.
// For the checked table.
func BearerActions(r *http.Request, svc Service, exists func(container, blob string) bool) string {
	_, n, _, _ := bearerNeed(r, svc, exists)
	return n.String()
}
