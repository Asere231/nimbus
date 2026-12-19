package storage

import (
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The File service: shares, and the real directories and files in them.
//
// It looks like the blob service with another hostname and is not one. A blob
// container is a flat map of case-sensitive keys; a share is a TREE, as a disk
// is. A file's directory must exist before the file does, names keep the case
// they were made with and are found in any case, and a file's size is declared
// when it is created and filled in afterwards, range by range.
//
// What is real here is the REST interface. There is no SMB or NFS server, so
// nothing can mount a share, and what exists only for a mounted client --
// attributes, security descriptors, owners, open handles -- is refused by name
// when it is set to anything but its default (smbheaders.go).

// Share is one file share, or one snapshot of it.
type Share struct {
	Name     string
	Quota    int64 // GiB
	Tier     string
	TierSet  time.Time // zero: the account's default tier
	Metadata map[string]string
	ETag     string
	Modified time.Time
	Lease    *Lease

	// Snapshot is the wire time of a snapshot, "" for the share itself.
	Snapshot string
	snapAt   time.Time

	// mu guards everything above and below. An operation takes it once, for
	// its whole check and change, and lets go before anything is saved.
	mu       sync.Mutex
	policies []AccessPolicy
	root     *node
	snaps    []*Share // oldest first
	nextID   uint64
}

// node is one directory or file.
type node struct {
	Name     string // as it was created; children are keyed by its lower case
	ID       uint64 // x-ms-file-id: kept by a rename, new for a new file
	Metadata map[string]string
	ETag     string
	Modified time.Time
	// The three times SMB knows. They are the file's own facts, so a client
	// may set them and reads them back.
	Created, LastWrite, Changed time.Time

	children map[string]*node // nil for a file

	Size        int64
	data        sparse
	ContentType string
	ContentMD5  string
	Encoding    string
	Language    string
	Cache       string
	Disposition string
	Lease       *Lease

	CopyID, CopySource string
	CopyCompleted      time.Time
	// Copies counts the copies that replaced this file's content, which is
	// what makes a diff against an older snapshot impossible.
	Copies int

	// file names the bytes on disk; pending and whole say what of them is not
	// there yet. See filepersist.go.
	file    string
	pending []pageRange
	whole   bool
}

func (n *node) dir() bool { return n.children != nil }

// MaxShareQuota and DefaultShareQuota are in GiB. 100 TiB is the largest
// share azurerm and ARM accept; what a share made without a quota gets is on
// no page read, and 5 TiB is Nimbus's choice.
const (
	MaxShareQuota     = 102400
	DefaultShareQuota = 5120
	maxShareSnapshots = 200
	gib               = int64(1) << 30
	// maxFileSize is Microsoft's: "up to 4 tebibytes (TiB)".
	maxFileSize = int64(4) << 40
)

func newShare(name string) *Share {
	now := time.Now().UTC()
	return &Share{
		Name: name, Quota: DefaultShareQuota, ETag: newETag(), Modified: now,
		root: &node{children: map[string]*node{}, ETag: newETag(), Modified: now,
			Created: now, LastWrite: now, Changed: now},
		nextID: 1,
	}
}

// Share finds a share, or nil.
func (a *Account) Share(name string) *Share {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.shares[strings.ToLower(name)]
}

// Shares lists the account's shares by name.
func (a *Account) Shares() []*Share {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]*Share, 0, len(a.shares))
	for _, s := range a.shares {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// addShare stores a new share, or answers false when the name is taken.
func (a *Account) addShare(s *Share) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.shares[strings.ToLower(s.Name)] != nil {
		return false
	}
	if a.shares == nil {
		a.shares = map[string]*Share{}
	}
	a.shares[strings.ToLower(s.Name)] = s
	return true
}

// ShareSettings is what ARM and the data plane both say about a share.
type ShareSettings struct {
	Quota    int64
	Tier     string // "" for the account's default
	Metadata map[string]string
	Policies []AccessPolicy // stored access policies
}

// PutShare makes a share or changes one, for ARM. A zero quota, an empty tier
// and nil metadata leave what is there.
func (a *Account) PutShare(name string, set ShareSettings) {
	s := newShare(strings.ToLower(name))
	if !a.addShare(s) {
		s = a.Share(name)
	}
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apply(set)
}

func (s *Share) apply(set ShareSettings) {
	if set.Quota > 0 {
		s.Quota = set.Quota
	}
	if set.Tier != "" && set.Tier != s.Tier {
		s.Tier, s.TierSet = set.Tier, time.Now().UTC()
	}
	if set.Metadata != nil {
		s.Metadata = set.Metadata
	}
	if set.Policies != nil {
		s.policies = set.Policies
	}
	s.touch()
}

// ShareSettings reads them back, for ARM's copy. ok is false for no share.
func (a *Account) ShareSettings(name string) (ShareSettings, bool) {
	s := a.Share(name)
	if s == nil {
		return ShareSettings{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings(), true
}

func (s *Share) settings() ShareSettings {
	return ShareSettings{Quota: s.Quota, Tier: s.Tier, Metadata: copyMeta(s.Metadata), Policies: s.policies}
}

// ShareSnapshot is a snapshot as ARM reports it.
type ShareSnapshot struct {
	ShareSettings
	Time     string
	Modified time.Time
}

// Is says whether a time a client sent names this snapshot.
func (s ShareSnapshot) Is(at string) bool {
	want, ok := parseSnapshotTime(at)
	got, _ := parseSnapshotTime(s.Time)
	return ok && got.Equal(want)
}

// ShareSnapshots lists a share's snapshots, oldest first.
func (a *Account) ShareSnapshots(name string) []ShareSnapshot {
	s := a.Share(name)
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []ShareSnapshot
	for _, sn := range s.snaps {
		out = append(out, ShareSnapshot{sn.settings(), sn.Snapshot, sn.Modified})
	}
	return out
}

// SnapshotShare takes one. why is the error code when it may not.
func (a *Account) SnapshotShare(name string, meta map[string]string) (snap ShareSnapshot, why string) {
	s := a.Share(name)
	if s == nil {
		return snap, "ShareNotFound"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.snaps) >= maxShareSnapshots {
		return snap, "ShareSnapshotCountExceeded"
	}
	sn := s.snapshot(meta, time.Now())
	return ShareSnapshot{sn.settings(), sn.Snapshot, sn.Modified}, ""
}

// DeleteShareSnapshot removes one, unless it is leased.
func (a *Account) DeleteShareSnapshot(name, at string) (why string) {
	s := a.Share(name)
	t, ok := parseSnapshotTime(at)
	if s == nil || !ok {
		return "ShareSnapshotNotFound"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sn := s.at(t)
	if sn == nil {
		return "ShareSnapshotNotFound"
	}
	if sn.Lease.held(time.Now().UTC()) {
		return "LeaseIdMissingWithFileShareOperation"
	}
	s.drop(sn)
	return ""
}

func (s *Share) drop(gone *Share) {
	for i, sn := range s.snaps {
		if sn == gone {
			s.snaps = append(s.snaps[:i:i], s.snaps[i+1:]...)
			return
		}
	}
}

// ShareDeleteRefusal is the error code that stops ARM deleting a share, or "".
// include is what goes with it: snapshots (the default), leased-snapshots or
// none.
func (a *Account) ShareDeleteRefusal(name, include string) string {
	s := a.Share(name)
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	if s.Lease.held(now) {
		return "LeaseIdMissingWithFileShareOperation"
	}
	if include == "none" && len(s.snaps) > 0 {
		return "ShareHasSnapshots"
	}
	for _, sn := range s.snaps {
		if include != "leased-snapshots" && sn.Lease.held(now) {
			return "DeleteShareWhenSnapshotLeased"
		}
	}
	return ""
}

// ShareUsage is the bytes of the files in a share.
func (a *Account) ShareUsage(name string) int64 {
	s := a.Share(name)
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.root.usage()
}

// DeleteShare removes a share with its snapshots.
func (a *Account) DeleteShare(name string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	k := strings.ToLower(name)
	if a.shares[k] == nil {
		return false
	}
	delete(a.shares, k)
	return true
}

func (s *Share) touch() { s.ETag, s.Modified = newETag(), time.Now().UTC() }

// at finds a snapshot by its instant.
func (s *Share) at(t time.Time) *Share {
	for _, sn := range s.snaps {
		if sn.snapAt.Equal(t) {
			return sn
		}
	}
	return nil
}

// snapshot copies the share as it is now. The copy shares the files' bytes:
// nothing ever writes into bytes already stored, so neither can change the
// other's.
func (s *Share) snapshot(meta map[string]string, now time.Time) *Share {
	now = now.UTC().Truncate(snapshotTick)
	if n := len(s.snaps); n > 0 && !now.After(s.snaps[n-1].snapAt) {
		now = s.snaps[n-1].snapAt.Add(snapshotTick)
	}
	if len(meta) == 0 {
		meta = copyMeta(s.Metadata)
	}
	sn := &Share{
		Name: s.Name, Quota: s.Quota, Tier: s.Tier, TierSet: s.TierSet, Metadata: meta,
		ETag: s.ETag, Modified: s.Modified, Snapshot: now.Format(snapshotLayout), snapAt: now,
		root: s.root.clone(),
	}
	s.snaps = append(s.snaps, sn)
	return sn
}

func copyMeta(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// clone copies a directory or a file. A lease is not copied: a snapshot and a
// copy are not what was leased.
func (n *node) clone() *node {
	c := *n
	c.Metadata, c.Lease = copyMeta(n.Metadata), nil
	c.data, c.file, c.pending, c.whole = n.data.clone(), "", nil, true
	if n.dir() {
		c.children = make(map[string]*node, len(n.children))
		for k, v := range n.children {
			c.children[k] = v.clone()
		}
	}
	return &c
}

func (n *node) usage() int64 {
	total := n.Size
	for _, c := range n.children {
		total += c.usage()
	}
	return total
}

// walk visits every node under n, with its path, parents first.
func (n *node) walk(prefix string, visit func(path string, n *node)) {
	for _, c := range n.list() {
		p := strings.TrimPrefix(prefix+"/"+c.Name, "/")
		visit(p, c)
		c.walk(p, visit)
	}
}

// list is the children in the order a listing gives them, by name.
func (n *node) list() []*node {
	out := make([]*node, 0, len(n.children))
	for _, c := range n.children {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// find walks a path from the root. parent is nil when a directory on the way
// is missing, and n is nil when the last part is; the root has no parent.
func (s *Share) find(path string) (parent, n *node) {
	if path == "" {
		return nil, s.root
	}
	parts := strings.Split(path, "/")
	at := s.root
	for _, p := range parts[:len(parts)-1] {
		at = at.children[strings.ToLower(p)]
		if at == nil || !at.dir() {
			return nil, nil
		}
	}
	return at, at.children[strings.ToLower(parts[len(parts)-1])]
}

// add makes a new directory or file under parent.
func (s *Share) add(parent *node, name string, dir bool) *node {
	now := time.Now().UTC()
	n := &node{Name: name, ID: s.newID(), ETag: newETag(), Modified: now,
		Created: now, LastWrite: now, Changed: now}
	if dir {
		n.children = map[string]*node{}
	}
	parent.children[strings.ToLower(name)] = n
	return n
}

func (s *Share) newID() uint64 {
	id := s.nextID
	s.nextID++
	return id
}

// touch marks a change of anything about the node.
func (n *node) touch() {
	n.ETag, n.Modified = newETag(), time.Now().UTC()
	n.Changed = n.Modified
}

func leafOf(path string) string { return path[strings.LastIndex(path, "/")+1:] }

// fits says whether the share has room for a file to grow by this much. The
// quota counts declared sizes, as the share's own usage does.
func (s *Share) fits(grow int64) bool {
	return grow <= 0 || s.root.usage()+grow <= s.Quota*gib
}

func (n *node) fileID() string { return strconv.FormatUint(n.ID, 10) }
