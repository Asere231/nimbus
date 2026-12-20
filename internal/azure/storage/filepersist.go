package storage

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Shares on disk.
//
// The tree goes into the account's manifest, and each file's bytes into a file
// of their own, named by a random id. A name from a share never becomes a name
// on this machine's disk, so neither its case nor its characters matter there.
//
// A range is written where it belongs in the file, so a large upload does not
// write everything again for each 4 MiB. The holes are not in the file: the
// manifest says which ranges were written, and only those are read back.

type persistedShare struct {
	Removed  *removal          `json:"removed,omitempty"` // set on a soft-deleted share
	Name     string            `json:"name"`
	Snapshot string            `json:"snapshot,omitempty"`
	Quota    int64             `json:"quota"`
	Tier     string            `json:"accessTier,omitempty"`
	TierSet  *time.Time        `json:"accessTierChanged,omitempty"`
	Metadata map[string]string `json:"metadata,omitempty"`
	ETag     string            `json:"etag"`
	Modified time.Time         `json:"modified"`
	Policies []AccessPolicy    `json:"signedIdentifiers,omitempty"`
	Lease    *Lease            `json:"lease,omitempty"`
	NextID   uint64            `json:"nextFileId,omitempty"`
	Root     persistedNode     `json:"root"`
	Nodes    []persistedNode   `json:"entries,omitempty"`
	Snaps    []persistedShare  `json:"snapshots,omitempty"`
}

type persistedNode struct {
	Path        string            `json:"path,omitempty"`
	Dir         bool              `json:"directory,omitempty"`
	ID          uint64            `json:"id"`
	Metadata    map[string]string `json:"metadata,omitempty"`
	ETag        string            `json:"etag"`
	Modified    time.Time         `json:"modified"`
	Created     time.Time         `json:"created"`
	LastWrite   time.Time         `json:"lastWrite"`
	Changed     time.Time         `json:"changed"`
	Size        int64             `json:"size,omitempty"`
	File        string            `json:"file,omitempty"`
	Written     []pageRange       `json:"written,omitempty"`
	ContentType string            `json:"contentType,omitempty"`
	ContentMD5  string            `json:"contentMD5,omitempty"`
	Encoding    string            `json:"contentEncoding,omitempty"`
	Language    string            `json:"contentLanguage,omitempty"`
	Cache       string            `json:"cacheControl,omitempty"`
	Disposition string            `json:"contentDisposition,omitempty"`
	Lease       *Lease            `json:"lease,omitempty"`
	CopyID      string            `json:"copyId,omitempty"`
	CopySource  string            `json:"copySource,omitempty"`
	CopyDone    *time.Time        `json:"copyCompleted,omitempty"`
	Copies      int               `json:"copies,omitempty"`
}

func timeOrNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// persistShares writes the files' bytes and returns what the manifest says.
// used collects the names of the files on disk that something still needs.
func persistShares(a *Account, dir string, used map[string]bool) []persistedShare {
	var out []persistedShare
	for _, s := range a.withRemovedShares(a.Shares()) {
		s.mu.Lock()
		p := s.persisted(dir, used)
		p.Removed = s.removed.Load()
		for _, sn := range s.snaps {
			p.Snaps = append(p.Snaps, sn.persisted(dir, used))
		}
		s.mu.Unlock()
		out = append(out, p)
	}
	return out
}

func (s *Share) persisted(dir string, used map[string]bool) persistedShare {
	p := persistedShare{Name: s.Name, Snapshot: s.Snapshot, Quota: s.Quota, Tier: s.Tier, TierSet: timeOrNil(s.TierSet),
		Metadata: copyMeta(s.Metadata), ETag: s.ETag, Modified: s.Modified, Policies: s.policies, Lease: s.Lease,
		NextID: s.nextID, Root: s.root.persisted("", dir, used)}
	s.root.walk("", func(path string, n *node) { p.Nodes = append(p.Nodes, n.persisted(path, dir, used)) })
	return p
}

func (n *node) persisted(path, dir string, used map[string]bool) persistedNode {
	if !n.dir() && len(n.data) > 0 {
		n.flush(dir)
		used[n.file] = true
	}
	return persistedNode{Path: path, Dir: n.dir(), ID: n.ID, Metadata: copyMeta(n.Metadata), ETag: n.ETag,
		Modified: n.Modified, Created: n.Created, LastWrite: n.LastWrite, Changed: n.Changed, Size: n.Size,
		File: n.file, Written: n.data.ranges(), ContentType: n.ContentType, ContentMD5: n.ContentMD5,
		Encoding: n.Encoding, Language: n.Language, Cache: n.Cache, Disposition: n.Disposition, Lease: n.Lease,
		CopyID: n.CopyID, CopySource: n.CopySource, CopyDone: timeOrNil(n.CopyCompleted), Copies: n.Copies}
}

// flush writes what the file on disk does not have yet. What fails stays
// pending, so the next save tries it again.
func (n *node) flush(dir string) {
	if n.file == "" {
		n.file, n.whole = newRequestID(), true
	}
	if !n.whole && len(n.pending) == 0 {
		return
	}
	want := n.pending
	if n.whole {
		want = n.data.ranges()
	}
	err := os.MkdirAll(dir, 0o755)
	var f *os.File
	if err == nil {
		f, err = os.OpenFile(filepath.Join(dir, n.file), os.O_CREATE|os.O_WRONLY, 0o644)
	}
	if err == nil {
		for _, r := range want {
			for _, p := range n.data {
				lo, hi := max(p.at, r.Start), min(p.end(), r.End+1)
				if lo < hi && err == nil {
					_, err = f.WriteAt(p.data[lo-p.at:hi-p.at], lo)
				}
			}
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil {
		log.Printf("nimbus: could not persist a file of share content: %v", err)
		return
	}
	n.pending, n.whole = nil, false
}

// sweepShareFiles removes the bytes of files that are gone. Only after the
// manifest is written: until then the old one still names them.
func sweepShareFiles(dir string, used map[string]bool) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !used[e.Name()] {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// loadShare rebuilds a share. lost counts files whose bytes could not be read,
// which are left out rather than served as zeros.
func loadShare(p persistedShare, dir string) (s *Share, lost int) {
	s = &Share{Name: p.Name, Snapshot: p.Snapshot, Quota: p.Quota, Tier: p.Tier, Metadata: p.Metadata, ETag: p.ETag,
		Modified: p.Modified, policies: p.Policies, Lease: loadedLease(p.Lease), nextID: p.NextID, root: p.Root.node()}
	if p.TierSet != nil {
		s.TierSet = *p.TierSet
	}
	s.snapAt, _ = parseSnapshotTime(p.Snapshot)
	s.root.children = map[string]*node{}
	for _, pn := range p.Nodes { // parents first, as they were written
		n := pn.node()
		n.Name = leafOf(pn.Path)
		parent, _ := s.find(pn.Path)
		if parent == nil || (!pn.Dir && !n.load(filepath.Join(dir, pn.File), pn.Written)) {
			lost++
			continue
		}
		parent.children[strings.ToLower(n.Name)] = n
	}
	for _, sn := range p.Snaps {
		one, l := loadShare(sn, dir)
		lost += l
		s.snaps = append(s.snaps, one)
	}
	return s, lost
}

func (p persistedNode) node() *node {
	n := &node{ID: p.ID, Metadata: p.Metadata, ETag: p.ETag, Modified: p.Modified, Created: p.Created,
		LastWrite: p.LastWrite, Changed: p.Changed, Size: p.Size, file: p.File, ContentType: p.ContentType,
		ContentMD5: p.ContentMD5, Encoding: p.Encoding, Language: p.Language, Cache: p.Cache,
		Disposition: p.Disposition, CopyID: p.CopyID, CopySource: p.CopySource, Copies: p.Copies,
		// A file's lease never ends by itself, and the client holding it has
		// nothing to renew, so there is no probation to put it on: it is kept.
		Lease: p.Lease}
	if p.CopyDone != nil {
		n.CopyCompleted = *p.CopyDone
	}
	if p.Dir {
		n.children = map[string]*node{}
	}
	return n
}

func (n *node) load(path string, written []pageRange) bool {
	if len(written) == 0 {
		return true
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	for _, r := range written {
		b := make([]byte, r.End-r.Start+1)
		if _, err := f.ReadAt(b, r.Start); err != nil {
			return false
		}
		n.data = n.data.write(r.Start, b)
	}
	return true
}
