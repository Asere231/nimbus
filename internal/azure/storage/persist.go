package storage

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Asere231/nimbus/internal/datadir"
	"github.com/Asere231/nimbus/internal/fsname"
)

// Persistence for the storage data plane.
//
// Blob content is arbitrary binary and can be large, so it is NOT folded into
// core.Store's single state.json. Each account gets a directory:
//
//	{dir}/{account}/account.json          keys, service properties, queues, tables
//	{dir}/{account}/blobs/{container}/... one file per blob, content verbatim
//	{dir}/{account}/blobs/{container}/.container.json  container metadata
//
// Blobs stay as plain files so you can look at what an emulated upload
// produced with `cat`, which is most of the point of a local emulator.

// Persist enables saving to dir. Call once, before use. Existing data in dir
// is loaded immediately.
func (s *Store) Persist(dir string) error {
	s.mu.Lock()
	s.dir = dir
	s.mu.Unlock()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return s.load()
}

// accountFile is the JSON shape written per account. Blob CONTENT is excluded
// -- it lives in its own file -- but blob metadata is here so a blob's
// properties survive even if its bytes are read back lazily.
type accountFile struct {
	Name    string               `json:"name"`
	Keys    [2]string            `json:"keys"`
	Created time.Time            `json:"created"`
	Props   map[string][]byte    `json:"serviceProperties,omitempty"`
	Queues  []persistedQueue     `json:"queues,omitempty"`
	Tables  []persistedTable     `json:"tables,omitempty"`
	Blobs   []persistedBlob      `json:"blobs,omitempty"`
	Contain []persistedContainer `json:"containers,omitempty"`
	Shares  []persistedShare     `json:"shares,omitempty"`
	// DelegationSecret is what user delegation keys are derived from (see
	// delegation.go). Persisted so a key handed out before a restart still
	// verifies after it. Absent in a directory written before it existed;
	// load gives such an account one and saves it at once.
	DelegationSecret []byte `json:"delegationSecret,omitempty"`
	// LastRestore is the last point-in-time restore.
	LastRestore *RestoreStatus `json:"lastRestore,omitempty"`
}

type persistedContainer struct {
	// Removed is set on a soft-deleted container.
	Removed  *removal          `json:"removed,omitempty"`
	Name     string            `json:"name"`
	Metadata map[string]string `json:"metadata,omitempty"`
	Access   string            `json:"publicAccess,omitempty"`
	ETag     string            `json:"etag"`
	Modified time.Time         `json:"modified"`
	// Policies are the container's stored access policies. Omitted when
	// there are none, so a data directory written before they existed
	// loads unchanged.
	Policies []AccessPolicy `json:"signedIdentifiers,omitempty"`
	// Root is the root directory's owner and ACL, once somebody set them.
	Root *posix `json:"root,omitempty"`
	// Lease is the container's own lease, and it IS persisted, for the
	// reason a blob's is -- see loadedLease. Omitted when there is none,
	// so a data directory written before container leases existed loads
	// byte-for-byte as it did.
	Lease *Lease `json:"lease,omitempty"`
	// Tags and Tier are the blob's index tags and its access tier.
	// Neither can be recovered from anything else on disk, so losing
	// them would make a restart report a tagged, tiered blob as having
	// neither -- the silent direction. Both omitted when unset, so a
	// manifest written before 2026-12-15 loads unchanged, and an absent
	// tier reads as "nobody set one" rather than as Hot.
	Tags map[string]string `json:"tags,omitempty"`
	Tier string            `json:"accessTier,omitempty"`
}

type persistedBlob struct {
	// ContainerVersion says which soft-deleted container this is in.
	ContainerVersion string            `json:"containerVersion,omitempty"`
	Container        string            `json:"container"`
	Name             string            `json:"name"`
	ContentType      string            `json:"contentType,omitempty"`
	ContentMD5       string            `json:"contentMD5,omitempty"`
	Cache            string            `json:"cacheControl,omitempty"`
	Encoding         string            `json:"contentEncoding,omitempty"`
	Language         string            `json:"contentLanguage,omitempty"`
	Disposition      string            `json:"contentDisposition,omitempty"`
	Metadata         map[string]string `json:"metadata,omitempty"`
	ETag             string            `json:"etag"`
	Modified         time.Time         `json:"modified"`
	File             string            `json:"file"` // path relative to the account dir, "" for a directory
	// Dir, DFS and Posix are a path's in a hierarchical namespace.
	Dir   bool   `json:"directory,omitempty"`
	DFS   bool   `json:"dfs,omitempty"`
	Posix *posix `json:"posix,omitempty"`
	// Snapshot is set on a SNAPSHOT's entry, to its x-ms-snapshot time.
	// Omitted for a base blob, so a manifest written before snapshots
	// existed loads unchanged.
	Snapshot string `json:"snapshot,omitempty"`
	// Created is when the blob was first written; absent in a manifest from
	// before 2026-12-19, where Modified stands in for it.
	Created *time.Time `json:"created,omitempty"`
	// Accessed is when last access tracking last counted one.
	Accessed *time.Time `json:"lastAccess,omitempty"`
	// Version is a blob's version id, and Prior is set on a previous version.
	Version string `json:"versionId,omitempty"`
	Prior   bool   `json:"previousVersion,omitempty"`
	// Ended is when a previous version stopped being current, and TierMoves
	// each change of the tier: what a point-in-time restore reads.
	Ended     *time.Time `json:"ended,omitempty"`
	TierMoves []tierMove `json:"tierMoves,omitempty"`
	// Deleted is set on what is soft-deleted: a blob, a snapshot or a version.
	Deleted *deletion `json:"deleted,omitempty"`
	// Copy* are the outcome of the Copy Blob that wrote the blob, omitted
	// for a blob no copy wrote.
	CopyID        string     `json:"copyId,omitempty"`
	CopySource    string     `json:"copySource,omitempty"`
	CopyProgress  string     `json:"copyProgress,omitempty"`
	CopyCompleted *time.Time `json:"copyCompleted,omitempty"`
	CopyStatus    string     `json:"copyStatus,omitempty"` // "" is success
	CopyWhy       string     `json:"copyWhy,omitempty"`
	CopyETag      string     `json:"copyETag,omitempty"`
	// BlobType, and the two types' own state. OMITTED for a block blob,
	// so a data directory written before page and append blobs existed
	// loads unchanged -- an absent type reads as BlockBlob, which is
	// what every blob in such a directory is.
	BlobType string `json:"blobType,omitempty"`
	// Written is a page blob's written spans. It cannot be recovered
	// from the bytes: a page of real zeros is written and a sparse page
	// is not, and they are byte-identical on disk. Losing it would make
	// a restart report every page as unwritten, so a backup reading the
	// page list after one would copy nothing.
	Written  []pageRange `json:"written,omitempty"`
	Sequence int64       `json:"sequenceNumber,omitempty"`
	Blocks   int         `json:"committedBlocks,omitempty"`
	// Lease is the blob's lease, and it IS persisted -- see
	// loadedLease for why, and for the probationary term one gets on
	// the way back in. Omitted when there is none, so a data directory
	// written before leases existed loads unchanged.
	Lease *Lease `json:"lease,omitempty"`
	// Tags and Tier are the blob's index tags and its access tier.
	// Neither can be recovered from anything else on disk, so losing
	// them would make a restart report a tagged, tiered blob as having
	// neither -- the silent direction. Both omitted when unset, so a
	// manifest written before 2026-12-15 loads unchanged, and an absent
	// tier reads as "nobody set one" rather than as Hot.
	Tags map[string]string `json:"tags,omitempty"`
	Tier string            `json:"accessTier,omitempty"`
}

type persistedQueue struct {
	Name     string            `json:"name"`
	Metadata map[string]string `json:"metadata,omitempty"`
	Messages []*QueueMessage   `json:"messages,omitempty"`
	// Policies are the queue's stored access policies.
	Policies []AccessPolicy `json:"policies,omitempty"`
}

type persistedTable struct {
	Name     string    `json:"name"`
	Entities []*Entity `json:"entities,omitempty"`
	// Policies are the table's stored access policies.
	Policies []AccessPolicy `json:"policies,omitempty"`
}

// save writes everything for one account. Called after any mutation; cheap
// enough at emulator scale, and it keeps the on-disk copy always current.
func (s *Store) save(a *Account) { s.write(a, true) }

// write is save, or with no content everything but the blobs' bytes, which
// are then on disk already: a queue changes with every message, and writing
// every blob of the account for that is a lot of nothing.
func (s *Store) write(a *Account, content bool) {
	s.mu.RLock()
	dir := s.dir
	s.mu.RUnlock()
	if dir == "" || a == nil {
		return
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	if s.Account(a.Name) != a {
		return // deleted since, and its directory with it
	}

	acctDir := filepath.Join(dir, strings.ToLower(a.Name))
	if err := os.MkdirAll(acctDir, 0o755); err != nil {
		return
	}

	f := accountFile{Name: a.Name, Keys: a.Keys, Created: a.Created, Props: map[string][]byte{},
		DelegationSecret: a.secret(), LastRestore: a.lastRestore.Load()}
	for svc, raw := range a.ServiceProps {
		f.Props[string(svc)] = raw
	}

	for _, c := range a.containersToList(true) {
		home, version := fsname.Encode(c.Name), ""
		if c.removed != nil {
			version = c.removed.Version
			home += ".gone" + version + "%" // beside a new container of the name
		}
		f.Contain = append(f.Contain, persistedContainer{
			Name: c.Name, Metadata: c.Metadata, Access: c.PublicAccess,
			ETag: c.ETag, Modified: c.Modified, Policies: c.AccessPolicies(),
			Lease: c.Lease, Root: c.root, Removed: c.removed,
		})
		for _, b := range c.everything() {
			// Both names go through fsname.Encode, which is the identity
			// for an ordinary lowercase name and escapes what a filesystem
			// cannot hold. The manifest keeps the REAL name beside this
			// path, so load never has to decode it -- but the path still
			// has to be one every machine can write, and the same one on
			// each, or a persisted account stops being portable.
			rel := filepath.Join("blobs", home,
				filepath.FromSlash(fsname.Encode(b.Name)))
			// A failed write is REPORTED, not swallowed. It used to `continue`
			// in silence, so a blob whose name the filesystem refused served
			// perfectly from memory and was gone after a restart with nothing
			// saying why. With fsname.Encode in front, a failure here means
			// something real rather than an awkward name.
			if b.Snapshot != "" {
				// A snapshot's file sits beside its base's. The suffix ends
				// in '%', which fsname.Encode can never produce, so no
				// blob's own name can collide with it -- the rule the S3
				// store's `.meta%` sidecar already relies on.
				rel += ".snap" + snapshotFileStamp(b.snapAt) + "%"
			}
			if b.prior {
				rel += ".ver" + snapshotFileStamp(b.verAt) + "%"
			}
			if b.dir {
				// A directory has no bytes, and its name is the directory its
				// files are in.
				rel = ""
			}
			if content && !b.dir {
				full := filepath.Join(acctDir, rel)
				if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
					log.Printf("nimbus: could not persist blob %s/%s: %v", c.Name, b.Name, err)
					continue
				}
				if err := os.WriteFile(full, b.Content, 0o644); err != nil {
					log.Printf("nimbus: could not persist blob %s/%s: %v", c.Name, b.Name, err)
					continue
				}
			}
			pb := persistedBlob{
				Container: c.Name, ContainerVersion: version, Name: b.Name, ContentType: b.ContentType,
				ContentMD5: b.ContentMD5, Cache: b.CacheControl, Metadata: b.Metadata,
				ETag: b.ETag, Modified: b.Modified, File: rel,
				Written: b.Written, Sequence: b.SequenceNumber, Blocks: b.CommittedBlocks,
				Lease: b.Lease, Snapshot: b.Snapshot, Created: &b.Created, Deleted: b.Deleted,
				Version: b.Version, Prior: b.prior,
				Tags: b.Tags, Tier: b.AccessTier,
				Dir: b.dir, DFS: b.dfs, Posix: b.posix,
				Encoding: b.Encoding, Language: b.Language, Disposition: b.Disposition,
			}
			pb.TierMoves = b.tierMoves
			if !b.ended.IsZero() {
				pb.Ended = &b.ended
			}
			if b.accessed != nil && b.accessed.Load() != 0 {
				at := time.Unix(0, b.accessed.Load()).UTC()
				pb.Accessed = &at
			}
			if b.CopyID != "" {
				done := b.CopyCompleted
				pb.CopyID, pb.CopySource, pb.CopyProgress, pb.CopyCompleted =
					b.CopyID, b.CopySource, b.CopyProgress, &done
				if b.CopyStatus != "success" {
					pb.CopyStatus, pb.CopyWhy, pb.CopyETag = b.CopyStatus, b.CopyWhy, b.copyETag
				}
			}
			if b.BlobType != "" && b.BlobType != "BlockBlob" {
				// Written only for the types that need it, so the file a
				// previous version wrote and the file this one writes
				// are identical for a block blob.
				pb.BlobType = b.BlobType
			}
			f.Blobs = append(f.Blobs, pb)
		}
	}
	for _, q := range a.Queues() {
		q.mu.Lock()
		msgs := make([]*QueueMessage, len(q.messages)) // copies: the next GET changes these
		for i, m := range q.messages {
			c := *m
			msgs[i] = &c
		}
		meta := q.Metadata
		q.mu.Unlock()
		f.Queues = append(f.Queues, persistedQueue{Name: q.Name, Metadata: meta, Messages: msgs, Policies: q.Policies()})
	}
	for _, t := range a.Tables() {
		t.mu.RLock()
		ents := make([]*Entity, 0, len(t.entities))
		for _, e := range t.entities {
			ents = append(ents, e)
		}
		t.mu.RUnlock()
		f.Tables = append(f.Tables, persistedTable{Name: t.Name, Entities: ents, Policies: t.Policies()})
	}

	shareDir, used := filepath.Join(acctDir, "files"), map[string]bool{}
	f.Shares = persistShares(a, shareDir, used)

	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return
	}
	tmp := filepath.Join(acctDir, "account.json.tmp")
	if os.WriteFile(tmp, data, 0o644) == nil {
		if os.Rename(tmp, filepath.Join(acctDir, "account.json")) == nil {
			sweepShareFiles(shareDir, used)
		}
	}
}

// load reads every account back.
func (s *Store) load() error {
	entries, err := os.ReadDir(s.dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	ignored := 0
	var upgraded []*Account
	for _, e := range entries {
		if !e.IsDir() {
			ignored++
			continue
		}
		acctDir := filepath.Join(s.dir, e.Name())
		data, err := os.ReadFile(filepath.Join(acctDir, "account.json"))
		if err != nil {
			ignored++
			continue // a directory without a manifest is not ours
		}
		var f accountFile
		if json.Unmarshal(data, &f) != nil {
			ignored++
			continue
		}
		a := &Account{
			Name: f.Name, Keys: f.Keys, Created: f.Created,
			containers: map[string]*Container{}, queues: map[string]*Queue{},
			tables: map[string]*Table{}, shares: map[string]*Share{}, ServiceProps: map[Service][]byte{},
			delegationSecret: f.DelegationSecret,
		}
		a.lastRestore.Store(f.LastRestore)
		if len(a.delegationSecret) == 0 {
			// Written before delegation keys existed. Give it a secret and
			// SAVE it below, or every restart would mint a new one and every
			// key issued since the last would stop verifying.
			a.delegationSecret = newDelegationSecret()
			upgraded = append(upgraded, a)
		}
		for svc, raw := range f.Props {
			a.ServiceProps[Service(svc)] = raw
		}
		removed := map[string]*Container{}
		for _, pc := range f.Contain {
			c := &Container{
				Name: pc.Name, Metadata: pc.Metadata, PublicAccess: pc.Access,
				ETag: pc.ETag, Modified: pc.Modified, blobs: map[string]*Blob{},
				policies: pc.Policies, root: pc.Root, removed: pc.Removed,
				// On PROBATION, exactly as a blob's is: a container
				// that outlived the process may still have a live
				// holder renewing, and one whose holder died must be
				// reclaimable. See loadedLease.
				Lease: loadedLease(pc.Lease),
			}
			if c.removed != nil {
				a.goneContainers = append(a.goneContainers, c)
				removed[c.Name+"/"+c.removed.Version] = c
				continue
			}
			a.containers[strings.ToLower(pc.Name)] = c
		}
		for _, pb := range f.Blobs {
			// A blob the manifest names and the disk cannot produce is the
			// one case here that is worth hearing about: unlike S3, the name
			// came from a manifest rather than from the path, so this is the
			// manifest and the directory disagreeing with each other.
			c := a.containers[strings.ToLower(pb.Container)]
			if pb.ContainerVersion != "" {
				c = removed[pb.Container+"/"+pb.ContainerVersion]
			}
			if c == nil {
				ignored++
				continue
			}
			var content []byte
			var err error
			if !pb.Dir {
				content, err = os.ReadFile(filepath.Join(acctDir, pb.File))
			}
			if err != nil {
				ignored++
				continue
			}
			blobType := pb.BlobType
			if blobType == "" {
				blobType = "BlockBlob"
			}
			b := &Blob{
				Name: pb.Name, Content: content, ContentType: pb.ContentType,
				ContentMD5: pb.ContentMD5, CacheControl: pb.Cache, Metadata: pb.Metadata,
				BlobType: blobType, ETag: pb.ETag, Modified: pb.Modified,
				Written: pb.Written, SequenceNumber: pb.Sequence,
				CommittedBlocks: pb.Blocks, Lease: loadedLease(pb.Lease),
				Tags: pb.Tags, AccessTier: pb.Tier,
				dir: pb.Dir, dfs: pb.DFS, posix: pb.Posix,
				Encoding: pb.Encoding, Language: pb.Language, Disposition: pb.Disposition,
			}
			if pb.CopyID != "" {
				b.CopyID, b.CopyStatus, b.CopySource, b.CopyProgress =
					pb.CopyID, "success", pb.CopySource, pb.CopyProgress
				if pb.CopyStatus != "" {
					// A pending one is carried out again by ResumeCopies.
					b.CopyStatus, b.CopyWhy, b.copyETag = pb.CopyStatus, pb.CopyWhy, pb.CopyETag
				}
				if pb.CopyCompleted != nil {
					b.CopyCompleted = *pb.CopyCompleted
				}
			}
			b.Created, b.Deleted = b.Modified, pb.Deleted
			b.tierMoves = pb.TierMoves
			if pb.Ended != nil {
				b.ended = *pb.Ended
			}
			if pb.Created != nil {
				b.Created = *pb.Created
			}
			if b.accessed = new(atomic.Int64); pb.Accessed != nil {
				b.accessed.Store(pb.Accessed.UnixNano())
			}
			if pb.Version != "" {
				b.Version, b.prior = pb.Version, pb.Prior
				b.verAt, _ = parseSnapshotTime(pb.Version)
			}
			if b.prior {
				b.Lease = nil
				c.addVersion(b)
				continue
			}
			if pb.Snapshot != "" {
				at, ok := parseSnapshotTime(pb.Snapshot)
				if !ok {
					ignored++
					continue
				}
				b.Snapshot, b.snapAt, b.Lease = pb.Snapshot, at, nil
				c.addSnapshot(b)
				continue
			}
			if b.Deleted != nil {
				if c.gone == nil {
					c.gone = map[string]*Blob{}
				}
				c.gone[pb.Name] = b
				continue
			}
			c.blobs[pb.Name] = b
		}
		for _, ps := range f.Shares {
			share, lost := loadShare(ps, filepath.Join(acctDir, "files"))
			if ps.Removed != nil {
				share.removed.Store(ps.Removed)
				a.goneShares = append(a.goneShares, share)
			} else {
				a.shares[strings.ToLower(ps.Name)] = share
			}
			ignored += lost
		}
		for _, pq := range f.Queues {
			a.queues[strings.ToLower(pq.Name)] = &Queue{
				Name: pq.Name, Metadata: pq.Metadata, messages: pq.Messages, policies: pq.Policies,
			}
		}
		for _, pt := range f.Tables {
			tbl := &Table{Name: pt.Name, entities: map[string]*Entity{}, policies: pt.Policies}
			for _, ent := range pt.Entities {
				tbl.entities[entityKey(ent.PartitionKey, ent.RowKey)] = ent
			}
			a.tables[strings.ToLower(pt.Name)] = tbl
		}
		s.accounts[key(a.Name)] = a
	}
	for _, a := range upgraded {
		s.save(a)
	}
	datadir.ReportIgnored("azure storage", s.dir, ignored)
	return nil
}

// removeAccountDir deletes an account's data from disk.
func (s *Store) removeAccountDir(name string) {
	s.mu.RLock()
	dir := s.dir
	s.mu.RUnlock()
	if dir == "" {
		return
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	_ = os.RemoveAll(filepath.Join(dir, strings.ToLower(name)))
}

// Save persists one account, if persistence is on. Handlers call this after a
// mutation.
func (s *Store) Save(a *Account) { s.save(a) }

// SaveQueues is Save for a change to a queue. Until 2026-12-12 none was made,
// and a restart lost every queue that no later blob write had saved.
func (s *Store) SaveQueues(a *Account) { s.write(a, false) }

// SaveTables is Save for a change to a table or one of its entities. Until
// 2026-12-15 none was made, and a restart lost every table that no later blob
// write had saved: measured with az 2.90.0, a table and an entity written
// after the last blob were both gone, `az storage table list` came back empty
// and `az storage entity show` answered TableNotFound. No blob content is
// written, because an entity insert must not rewrite every blob of the
// account; the bytes are on disk already, since every blob write path saves.
func (s *Store) SaveTables(a *Account) { s.write(a, false) }

// SaveBlobs writes the account after blobs were only removed: no bytes
// changed.
func (s *Store) SaveBlobs(a *Account) { s.write(a, false) }

// everything is all a container holds, as it is written to disk: snapshots,
// then blobs, deleted ones included, in name order.
func (c *Container) everything() []*Blob {
	var out []*Blob
	for _, name := range c.names("") {
		for _, e := range c.entries(name, listWant{snapshots: true, deleted: true, versions: true, inside: true}) {
			out = append(out, e.blob)
		}
	}
	return out
}

// SaveShares writes the account after a change to a share. The blobs on disk
// are left as they are.
func (s *Store) SaveShares(a *Account) { s.write(a, false) }

// SaveServiceProps is Save for a change to a service's settings document. Like
// the tables, none was made until 2026-12-15: measured with az 2.90.0, logging
// set to rwd with seven days' retention read back correctly and was off again
// after a restart. One handler serves the document for all four services, so
// all four were lost. No blob content, for SaveTables' reason.
func (s *Store) SaveServiceProps(a *Account) { s.write(a, false) }

// snapshotFileStamp renders a snapshot time with digits only, so the file
// name holds no colon (which NTFS refuses) and sorts in time order.
func snapshotFileStamp(t time.Time) string {
	return t.UTC().Format("20060102T150405.0000000")
}
