package storage

import (
	"crypto/md5"
	"encoding/base64"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Blob is one stored blob: its bytes plus the properties clients can set.
type Blob struct {
	Name         string
	Content      []byte
	ContentType  string
	CacheControl string
	Encoding     string
	Disposition  string
	Language     string
	// ContentMD5 is the content-setting the client supplied, stored verbatim.
	// Azure echoes back exactly what was sent rather than recomputing, and
	// azurerm compares the returned string against what it put in state -- it
	// sends hex, not the base64 of the Content-MD5 response header, so
	// recomputing makes content_md5 look changed and forces a replacement on
	// every plan.
	ContentMD5 string
	Metadata   map[string]string
	// BlobType is BlockBlob, PageBlob or AppendBlob. See blobtypes.go:
	// the last two are not files, and the difference is why they exist.
	BlobType string
	// SequenceNumber is a page blob's own counter. It is reported on
	// every read and it DECIDES: `x-ms-if-sequence-number-le`, `-lt` and
	// `-eq` are honoured on a page write since 2026-12-15, each failing
	// 412 `SequenceNumberConditionNotMet`. The comment here used to call
	// it "reported and never used in a condition", and it was reported on
	// exactly one response -- Put Page's, which no read ever sees -- so
	// the SDK read None and Set Sequence Number was accepted and inert.
	SequenceNumber int64
	// Tags are the blob's index tags, set and read through ?comp=tags.
	// Nil when none are set, which is how a read tells "none" from "this
	// build does not report them": real Azure omits x-ms-tag-count
	// rather than sending a zero.
	Tags map[string]string
	// AccessTier is what Set Blob Tier stored, empty when nobody has set
	// one. Empty rather than a default "Hot", because the listing used to
	// report a hard-coded Hot for every blob -- asserting a tier nobody
	// had chosen, and disagreeing with Get Blob Properties, which
	// reported none at all.
	AccessTier string
	// CommittedBlocks counts an append blob's blocks, which is what
	// `x-ms-blob-committed-block-count` reports.
	CommittedBlocks int
	// Written is a page blob's written spans. TRACKED rather than
	// derived from the bytes, because a client may legitimately write a
	// page of zeros and scanning for non-zero content would report that
	// page as never written -- which a backup tool reading the page list
	// would then skip.
	Written  []pageRange
	ETag     string
	Modified time.Time
	// Lease is the blob's lease, or nil. See lease.go: this is the one
	// feature here whose purpose is to be CONTENDED, and it decides --
	// a write without the lease id is refused.
	Lease *Lease
	// Snapshot is the x-ms-snapshot time of a SNAPSHOT, as sent on the
	// wire; empty for a base blob. snapAt is the same instant, parsed, which
	// is what lookups compare. See snapshot.go.
	Snapshot string
	snapAt   time.Time
	// Created is when a blob was first written under the name. Overwriting it
	// keeps the time, which is Nimbus's reading: no page says either way.
	Created time.Time
	// accessed is when the blob was last read or written, in Unix
	// nanoseconds, 0 for never since tracking began. See access.go.
	accessed *atomic.Int64
	// Version is the blob's version id, "" for a blob that has none, and
	// verAt the same instant. prior is set on a previous version. See
	// versions.go.
	Version string
	verAt   time.Time
	prior   bool
	// ended is when a previous version stopped being the current one, and
	// tierMoves every change of the tier. See restore.go.
	ended     time.Time
	tierMoves []tierMove
	// Deleted is set while this is soft-deleted. See softdelete.go.
	Deleted *deletion
	// The outcome of the Copy Blob that wrote this blob, if one did --
	// reported on Get Blob, where a client looks for it. See copy.go.
	CopyID        string
	CopyStatus    string // success, pending, aborted or failed
	CopyWhy       string // x-ms-copy-status-description of a failed one
	CopySource    string
	CopyProgress  string
	CopyCompleted time.Time
	// copyETag is the source's ETag when a pending copy began.
	copyETag string

	// Uncommitted blocks from Put Block, keyed by block ID. A large upload
	// arrives as many of these and is assembled by Put Block List.
	blocks map[string][]byte
	// uncommitted is a name that has only those: Put Block has been called
	// and Put Block List has not. No operation finds it but the two, a
	// delete, and a listing asked for uncommittedblobs.
	uncommitted bool

	// On an account with a hierarchical namespace (hns.go): dir says this is
	// a directory, dfs that the dfs endpoint made the file, and posix is its
	// owner and ACL. staged is what Path - Update appended and has not
	// flushed, by position.
	dir    bool
	dfs    bool
	posix  *posix
	staged map[int64][]byte
}

// MD5 is the Content-MD5 content setting, which is EMPTY unless the client
// set one with x-ms-blob-content-md5.
//
// Do not be tempted to compute it from the bytes. Content-MD5 is a content
// setting on Azure, not an automatic property, and a blob uploaded without one
// has none. Returning a computed value makes azurerm store it in state on the
// first read, after which the config (which says nothing about content_md5)
// disagrees with state and every plan wants to replace the blob --
// content_md5 is ForceNew.
func (b *Blob) MD5() string { return b.ContentMD5 }

// Digest is the actual MD5 of the stored bytes, for callers that want to
// verify content rather than report a property.
func (b *Blob) Digest() string {
	sum := md5.Sum(b.Content)
	return base64.StdEncoding.EncodeToString(sum[:])
}

// Container holds blobs and its own metadata.
type Container struct {
	Name         string
	Metadata     map[string]string
	PublicAccess string // "", "blob" or "container"
	ETag         string
	Modified     time.Time
	// Lease is the container's own lease, or nil. A container is leased
	// independently of the blobs inside it -- a container lock does not
	// freeze its blobs -- so this is nothing to do with Blob.Lease.
	Lease *Lease

	mu    sync.RWMutex
	blobs map[string]*Blob
	// hns is the account's isHnsEnabled, and root the root directory's
	// owner and ACL, nil until somebody changes them.
	hns  atomic.Bool
	root *posix
	// snaps holds each blob's snapshots, oldest first, keyed by the base
	// blob's name. Kept APART from blobs so that every existing walk over a
	// container's blobs -- listing, counting, persisting, the ARM mirror --
	// sees exactly what it saw before snapshots existed.
	snaps map[string][]*Blob
	// gone holds the soft-deleted blobs, by name. A name is never in both
	// blobs and gone. Deleted snapshots are in snaps, with Deleted set.
	gone  map[string]*Blob
	rules atomic.Pointer[keepRules]
	// versions holds each blob's previous versions, oldest first.
	versions map[string][]*Blob
	// policies are the container's stored access policies, in the order
	// Set Container ACL wrote them. See AccessPolicy.
	policies []AccessPolicy
	// removed is set while the container is soft-deleted. See trash.go.
	removed *removal
}

// AccessPolicy is one stored access policy: a named set of SAS fields kept
// on the CONTAINER rather than in a token, so it can be changed or revoked
// after the token has been handed out. A token names it with si.
//
// Every field is kept as the text the client wrote, because Get Container
// ACL must echo it back and clients compare -- the SDK writes seven
// fractional digits ("2026-01-01T00:00:00.0000000Z") and az writes none.
// Parsing happens when a token uses the policy, not when it is stored.
type AccessPolicy struct {
	ID         string `json:"id"`
	Start      string `json:"start,omitempty"`
	Expiry     string `json:"expiry,omitempty"`
	Permission string `json:"permission,omitempty"`
}

// MaxAccessPolicies is Azure's documented limit per container, and
// MaxAccessPolicyID the longest Id it accepts.
const (
	MaxAccessPolicies = 5
	MaxAccessPolicyID = 64
)

// SetAccess replaces BOTH halves of a container's ACL at once, as Set
// Container ACL does in Azure: the public access level and every stored
// policy. Neither half is merged -- a call that omits the level makes the
// container private, and one that omits a policy deletes it.
func (c *Container) SetAccess(level string, pols []AccessPolicy) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.PublicAccess = level
	c.policies = append([]AccessPolicy(nil), pols...)
}

// SetPublicAccess changes only the public access level, keeping the stored
// policies. It is how an ARM container update reaches the data plane: ARM's
// properties.publicAccess is the same setting as x-ms-blob-public-access,
// and ARM has no stored policies to replace.
func (c *Container) SetPublicAccess(level string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.PublicAccess = level
}

// Access returns the public access level: "", "blob" or "container".
func (c *Container) Access() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.PublicAccess
}

// AccessPolicies returns a copy of the stored policies, in order.
func (c *Container) AccessPolicies() []AccessPolicy {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return append([]AccessPolicy(nil), c.policies...)
}

// AccessPolicy returns the policy with this Id. Ids are compared exactly:
// a token's si is signed, so a case-folded match would honour a policy the
// token does not name.
func (c *Container) AccessPolicy(id string) (AccessPolicy, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, p := range c.policies {
		if p.ID == id {
			return p, true
		}
	}
	return AccessPolicy{}, false
}

// ServiceProperties is the blob service's settings document. azurerm reads
// this immediately after creating an account to decide the data plane is up,
// and writes it back for logging, CORS and static-website settings.
type ServiceProperties struct {
	Raw []byte // the exact XML last written, echoed back verbatim
}

// lastETag is the number in the newest ETag.
var lastETag atomic.Int64

// newETag is the clock, and one more than the last when the clock has not
// moved. Windows' clock is coarse enough for two writes to share a tick, and a
// write that keeps the ETag lets a stale If-Match through.
func newETag() string { return etagAt(time.Now().UnixNano()) }

func etagAt(n int64) string {
	for {
		last := lastETag.Load()
		if n <= last {
			n = last + 1
		}
		if lastETag.CompareAndSwap(last, n) {
			return fmt.Sprintf("\"0x%X\"", n)
		}
	}
}

// --- container operations on an account ------------------------------------

// CreateContainer adds a container. ok is false if it already exists, which
// Azure reports as ContainerAlreadyExists rather than silently succeeding.
func (a *Account) CreateContainer(name string, meta map[string]string, access string) (*Container, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.containers == nil {
		a.containers = map[string]*Container{}
	}
	if _, exists := a.containers[strings.ToLower(name)]; exists {
		return nil, false
	}
	c := &Container{
		Name: name, Metadata: meta, PublicAccess: access,
		ETag: newETag(), Modified: time.Now().UTC(),
		blobs: map[string]*Blob{},
	}
	a.containers[strings.ToLower(name)] = c
	return c, true
}

// Container returns a container, or nil.
func (a *Account) Container(name string) *Container {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.containers[strings.ToLower(name)]
}

// Containers lists containers by name.
func (a *Account) Containers() []*Container {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]*Container, 0, len(a.containers))
	for _, c := range a.containers {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// --- blob operations on a container ----------------------------------------

// PutBlob stores a blob, replacing any existing one of the same name.
func (c *Container) PutBlob(b *Blob) *Blob {
	c.mu.Lock()
	defer c.mu.Unlock()
	b.ETag = newETag()
	b.Modified = time.Now().UTC()
	if b.Metadata == nil {
		b.Metadata = map[string]string{}
	}
	if b.BlobType == "" {
		b.BlobType = "BlockBlob"
	}
	// A write by the lease HOLDER keeps the lease, as Azure does. Every
	// write path builds a fresh Blob -- a block blob's PUT, a page or
	// append create, a metadata or properties write -- so carrying it
	// here is what stops a holder's own write silently releasing its own
	// lock. Only the holder can get this far: checkLeaseForWrite has
	// already refused a write that did not present the id.
	if b.Lease == nil {
		if existing, ok := c.blobs[b.Name]; ok {
			b.Lease = existing.Lease
		}
	}
	c.hold(b)
	old := c.blobs[b.Name]
	if b.Created.IsZero() {
		b.Created = b.Modified
		if old != nil && !old.Created.IsZero() {
			b.Created = old.Created
		}
	}
	// Metadata, properties, pages and appends change the blob that is there
	// and hand it back, and nothing is kept of what it was.
	if old != b {
		c.displace(b.Name, b.BlobType)
		c.stamp(b)
	}
	c.written(b)
	c.blobs[b.Name] = b
	return b
}

// Blob returns a blob, or nil. Blob names ARE case-sensitive, unlike account
// and container names.
func (c *Container) Blob(name string) *Blob {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if b := c.blobs[name]; b != nil && !b.uncommitted {
		return b
	}
	return nil
}

// DeleteBlob removes a blob.
func (c *Container) DeleteBlob(name string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.blobs[name]; !ok {
		return false
	}
	delete(c.blobs, name)
	return true
}

// Blobs lists blobs whose names start with prefix, sorted. Listing is always
// in name order, which is what the delimiter-based directory walk relies on.
func (c *Container) Blobs(prefix string) []*Blob {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := []*Blob{}
	for _, b := range c.blobs {
		if strings.HasPrefix(b.Name, prefix) && !b.uncommitted {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Count returns how many blobs the container holds, and their total size.
func (c *Container) Count() (n int, bytes int64) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, b := range c.blobs {
		if b.dir || b.uncommitted {
			continue
		}
		n++
		bytes += int64(len(b.Content))
	}
	return n, bytes
}

// StageBlock holds one uncommitted block for a later Put Block List.
func (c *Container) StageBlock(blobName, blockID string, data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.blobs[blobName]
	if b == nil {
		if c.gone[blobName] != nil {
			c.displace(blobName, "BlockBlob")
		}
		b = &Blob{Name: blobName, BlobType: "BlockBlob", Metadata: map[string]string{}, uncommitted: true}
		c.hold(b)
		c.blobs[blobName] = b
	}
	if b.blocks == nil {
		b.blocks = map[string][]byte{}
	}
	b.blocks[blockID] = data
}

// CommitBlocks assembles a blob from previously staged blocks, in the order
// the client listed them. Unlisted blocks are discarded, as Azure does.
func (c *Container) CommitBlocks(blobName string, ids []string) (*Blob, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.blobs[blobName]
	if b == nil || b.blocks == nil {
		return nil, false
	}
	var content []byte
	for _, id := range ids {
		data, ok := b.blocks[id]
		if !ok {
			return nil, false
		}
		content = append(content, data...)
	}
	if !b.uncommitted {
		c.displace(blobName, b.BlobType)
	}
	c.stamp(b)
	b.Content = content
	b.blocks, b.uncommitted = nil, false
	b.ETag = newETag()
	b.Modified = time.Now().UTC()
	if b.Created.IsZero() {
		b.Created = b.Modified
	}
	if b.Metadata == nil {
		b.Metadata = map[string]string{}
	}
	c.written(b)
	return b, true
}

// SetLease stores a blob's lease under the container's lock.
//
// Deliberately NOT PutBlob: that regenerates the ETag and Last-Modified,
// and taking a lease does not modify the blob -- a client holding an ETag
// from before the lease would find its If-Match failing because somebody
// else took a lock. Going through the container rather than mutating the
// pointer a caller already holds is what keeps it off the race detector,
// which CI runs.
func (c *Container) SetLease(name string, l *Lease) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if b, ok := c.blobs[name]; ok {
		b.Lease = l
	}
}

// SetOwnLease writes the CONTAINER's own lease, under the same lock and for
// the same reason: a lease is the one field here whose whole purpose is to
// be contended.
//
// Unlike a blob's, a container's writes mutate the container in place rather
// than building a fresh one, so there is no PutBlob-style carry needed to
// stop a holder's own write releasing its own lock.
func (c *Container) SetOwnLease(l *Lease) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Lease = l
}
