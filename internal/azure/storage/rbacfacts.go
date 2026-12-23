package storage

import (
	"bytes"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/azure/abac"
)

// What a request looks like to the condition of a role assignment: "this role,
// but only in container docs", "only blobs tagged Project=Cascade".
//
// Which operation has which attribute is Microsoft's table, read 2026-12-23:
// learn.microsoft.com/azure/storage/blobs/storage-auth-abac-attributes and
// /queues/queues-auth-abac-attributes. An operation that does not have the one
// a condition asks about cannot meet it, and is told so.

// The blob operations that act on one blob that is already there, by the
// classifiers' names. The table gives these isCurrentVersion, versionId and
// snapshot.
var aboutOneVersion = map[string]bool{
	"read blob": true, "get page ranges": true, "read path": true, "get path status": true, "get access control": true,
	"get blob tags": true, "set blob tags": true, "set blob tier": true,
	"delete blob": true, "delete path": true, "delete blob version": true, "permanently delete a blob": true,
}

// The ones whose blob's tags a condition may ask about. The table leaves a
// read out and four of Microsoft's examples have it, so it is in.
var readsTagsOf = map[string]bool{
	"read blob": true, "get page ranges": true, "get blob tags": true, "set blob tags": true,
}

func lists(op string) bool { return op == "list blobs" || op == "list paths" }

// facts describes a request to a condition.
func (h *Handler) facts(r *http.Request, a *Account, svc Service, op string) abac.Facts {
	f := abac.Facts{Now: time.Now()}
	if h.now != nil {
		f.Now = h.now()
	}
	holder, path := splitBlobPath(r.URL.Path)
	if svc == ServiceDFS {
		path = strings.Trim(path, "/")
	}
	if svc == ServiceBlob || svc == ServiceDFS {
		f.SubOperations = subOperations(r, op)
	}
	var written *map[string]string // the tags the request sets, read once
	f.Attr = func(attr abac.Attribute) abac.Value {
		none := abac.Value{Missing: attr.String() + ", which " + op + " does not have"}
		switch {
		case attr.Name == abac.AccountName && (svc == ServiceBlob || svc == ServiceDFS || svc == ServiceQueue):
			return abac.Has(a.Name)
		case attr.Name == abac.QueueName && svc == ServiceQueue && holder != "":
			return abac.Has(holder)
		case svc != ServiceBlob && svc != ServiceDFS:
			return none
		}
		hns := h.settings(a).HNS
		q := r.URL.Query()
		switch attr.Name {
		case abac.IsHNSEnabled:
			if hns {
				return abac.Has("true")
			}
			return abac.Has("false")
		case abac.ContainerName:
			if holder != "" && op != "find blobs by tags" {
				return abac.Has(holder)
			}
		case abac.ContainerMeta:
			if op != "find blobs by tags" && holder != "" {
				return containerMeta(a.Container(holder), attr)
			}
		case abac.BlobPath:
			if path != "" {
				return abac.Has(path)
			}
		case abac.BlobPrefix:
			// As the two listings read them: a blob's name may begin with
			// a slash, and a directory's slashes at either end are dropped.
			switch {
			case op == "list paths" && q.Has("directory"):
				return abac.Has(strings.Trim(q.Get("directory"), "/"))
			case op == "list blobs" && q.Has("prefix"):
				return abac.Has(q.Get("prefix"))
			}
		case abac.ListInclude:
			if op == "list blobs" && !hns {
				v := abac.Value{}
				for _, s := range strings.Split(strings.Join(q["include"], ","), ",") {
					if s = strings.TrimSpace(s); s != "" {
						v.Values = append(v.Values, s)
					}
				}
				return v
			}
		case abac.VersionID, abac.Snapshot:
			name := "versionid"
			if attr.Name == abac.Snapshot {
				name = "snapshot"
			}
			if at, ok := parseSnapshotTime(q.Get(name)); ok && aboutOneVersion[op] && !hns {
				return abac.Has(at.Format(snapshotLayout))
			}
		case abac.IsCurrentVersion:
			if !aboutOneVersion[op] {
				return none
			}
			if isCurrent(a.Container(holder), path, q) {
				return abac.Has("true")
			}
			return abac.Has("false")
		case abac.BlobTag, abac.BlobTagKeys:
			if hns {
				return none
			}
			if attr.Source == abac.Resource {
				b := addressed(a.Container(holder), path, q)
				if !readsTagsOf[op] || b == nil {
					return none
				}
				return tagValue(attr, a.Container(holder).tagsOf(b), "the blob")
			}
			if written == nil {
				tags := tagsWritten(r, op)
				written = &tags
			}
			if *written == nil {
				return none
			}
			return tagValue(attr, *written, "the request")
		}
		return none
	}
	return f
}

// subOperations is the documented suboperations a request is.
func subOperations(r *http.Request, op string) []string {
	var out []string
	switch {
	case lists(op):
		out = append(out, "Blob.List")
	case op == "set blob tier":
		out = append(out, "Blob.Write.Tier")
	}
	if writesTags(r) {
		out = append(out, "Blob.Write.WithTagHeaders")
	}
	// Deprecated, and still in the table.
	if r.Header.Get(ifTagsHeader) != "" && (op == "read blob" || op == "get page ranges") {
		out = append(out, "Blob.Read.WithTagConditions")
	}
	return out
}

// writesTags says whether a write sets tags: its own, or the source's, which
// x-ms-copy-source-tag-option asks for. Copy Blob From URL's page (read
// 2026-12-23): "the request must have permission to the Get Blob Tags operation
// on the source blob and the Set Blob Tags operation on the destination blob".
// A condition cannot see what the source's are.
func writesTags(r *http.Request) bool {
	return r.Header.Get(tagsHeader) != "" || r.Header.Get(tagOptionHeader) == "COPY"
}

// tagValue is one tag, or every tag's key.
func tagValue(attr abac.Attribute, tags map[string]string, whose string) abac.Value {
	if attr.Name == abac.BlobTagKeys {
		v := abac.Value{}
		for k := range tags {
			v.Values = append(v.Values, k)
		}
		sort.Strings(v.Values)
		return v
	}
	if v, ok := tags[attr.Key]; ok {
		return abac.Has(v)
	}
	return abac.Value{Missing: attr.String() + ", which " + whose + " does not have"}
}

// maxTagsBody is far more than ten tags take.
const maxTagsBody = 64 << 10

// tagsWritten is the tags a request sets, from the header of a write or the
// body of Set Blob Tags, and nil for one that sets none. The body is put back
// for the handler. A set that cannot be read is nil too: a condition about it
// is not met, and with no such condition the handler says what is wrong.
func tagsWritten(r *http.Request, op string) map[string]string {
	var tags map[string]string
	var err error
	if op == "set blob tags" {
		body, rerr := io.ReadAll(io.LimitReader(r.Body, maxTagsBody))
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(body), r.Body), r.Body}
		if rerr != nil {
			return nil
		}
		if tags, err = parseTags(body); err == nil && tags == nil {
			tags = map[string]string{}
		}
	} else if raw := r.Header.Get(tagsHeader); raw != "" {
		tags, err = parseQueryTags(raw)
	}
	if err != nil {
		return nil
	}
	return tags
}

// addressed is the blob a request is about: the current one, or the version or
// snapshot it names.
func addressed(c *Container, name string, q url.Values) *Blob {
	if c == nil {
		return nil
	}
	if v := q.Get("snapshot"); v != "" {
		at, _ := parseSnapshotTime(v)
		return c.SnapshotOf(name, at)
	}
	if v := q.Get("versionid"); v != "" {
		at, _ := parseSnapshotTime(v)
		return c.Version(name, at)
	}
	return c.Blob(name)
}

// isCurrent is false for a snapshot and for a version that has been replaced.
func isCurrent(c *Container, name string, q url.Values) bool {
	if q.Get("snapshot") != "" {
		return false
	}
	if q.Get("versionid") == "" {
		return true
	}
	b := addressed(c, name, q)
	return b != nil && b == c.Blob(name)
}

// tagsOf reads a blob's tags as setTags writes them.
func (c *Container) tagsOf(b *Blob) map[string]string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return b.Tags
}

// ResourceAttribute answers for an attribute of an action from a resource's ARM
// id alone: an account's, a container's or a queue's, or a container's with
// /blobs/ and a blob's name after it. known is false for what only a request
// could tell. As in facts, only actions on blobs and on queues have any.
func (h *Handler) ResourceAttribute(attr abac.Attribute, action, id string) (v abac.Value, known bool) {
	has := func(part string) bool { _, _, ok := cutFold(action, "/"+part+"/"); return ok }
	ofQueue := attr.Name == abac.QueueName
	if queues := has("queueServices"); !queues && !has("blobServices") || attr.Name != abac.AccountName && queues != ofQueue {
		return abac.Value{Missing: attr.String() + ", which " + action + " does not have"}, true
	}
	_, rest, ok := cutFold(id, "/providers/Microsoft.Storage/storageAccounts/")
	if !ok || attr.Source != abac.Resource {
		return v, false
	}
	account, rest, _ := strings.Cut(rest, "/")
	a := h.store.Account(account)
	if a == nil {
		return v, false
	}
	_, container, _ := cutFold(rest, "blobServices/default/containers/")
	_, queue, _ := cutFold(rest, "queueServices/default/queues/")
	container, blob, _ := cutFold(container, "/blobs/")
	switch attr.Name {
	case abac.AccountName:
		return abac.Has(a.Name), true
	case abac.IsHNSEnabled:
		if h.settings(a).HNS {
			return abac.Has("true"), true
		}
		return abac.Has("false"), true
	case abac.QueueName:
		return abac.Has(queue), queue != ""
	case abac.ContainerName:
		return abac.Has(container), container != ""
	case abac.BlobPath:
		return abac.Has(blob), blob != ""
	case abac.ContainerMeta:
		return containerMeta(a.Container(container), attr), container != ""
	}
	return v, false
}

// cutFold is strings.Cut without regard to ASCII case, as ARM reads an id.
func cutFold(s, sep string) (before, after string, found bool) {
	// Compared a piece at a time: lower-casing the whole of a name that is not
	// ASCII can change its length.
	for i := 0; i+len(sep) <= len(s); i++ {
		if strings.EqualFold(s[i:i+len(sep)], sep) {
			return s[:i], s[i+len(sep):], true
		}
	}
	return s, "", false
}

func containerMeta(c *Container, attr abac.Attribute) abac.Value {
	if c != nil {
		for k, v := range c.Metadata {
			if strings.EqualFold(k, attr.Key) {
				return abac.Has(v)
			}
		}
	}
	return abac.Value{Missing: attr.String() + ", which the container does not have"}
}
