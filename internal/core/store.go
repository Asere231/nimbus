// Package core holds the cloud-agnostic engine: the resource store, the event
// bus, certificates and persistence. Every cloud plugin (azure, aws, gcp)
// writes resources here, and the visualizer reads from here.
package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Resource is the cloud-agnostic record of one emulated resource.
// Body is the exact JSON the cloud API returns for it (for Azure, the ARM
// representation), so plugins can echo it back unchanged.
type Resource struct {
	Cloud     string          `json:"cloud"`     // "azure", "aws", "gcp"
	ID        string          `json:"id"`        // canonical cloud ID (ARM ID, ARN, GCP self link)
	Type      string          `json:"type"`      // e.g. "Microsoft.Network/virtualNetworks"
	Name      string          `json:"name"`      // short name
	ParentID  string          `json:"parentId"`  // containing resource: RG, VNet, subscription, account...
	Location  string          `json:"location"`  // region, if any
	Backing   string          `json:"backing"`   // "state" (accepted only), "modelled" (shape known) or "real" (a local engine runs it)
	Body      json.RawMessage `json:"body"`      // the API representation
	CreatedAt time.Time       `json:"createdAt"` //
	UpdatedAt time.Time       `json:"updatedAt"` //
	// Deleting says the resource's delete has been accepted and what runs
	// behind it is still being removed. It is kept on the record rather than
	// in Body, so a client never sees it, and it is saved, so a restart
	// finishes what a stop cut short. See MarkDeleting.
	Deleting bool `json:"deleting,omitempty"`
	// Secrets are values the API accepts and never reads back in Body, by
	// name. They are saved with the resource and Redacted takes them out, so
	// anything that shows a whole Resource must go through that.
	Secrets map[string]string `json:"secrets,omitempty"`
	// System says this is machinery a cluster runs for itself, such as
	// kube-system's pods. It is in the store like anything else, and the
	// visualizer leaves it out unless asked.
	System bool `json:"system,omitempty"`
}

// Redacted is the resource without its Secrets.
func (r *Resource) Redacted() *Resource {
	c := *r
	c.Secrets = nil
	return &c
}

// ErrNotFound is returned when a resource does not exist.
var ErrNotFound = errors.New("resource not found")

// Store is a thread-safe, in-memory resource store with optional JSON
// persistence. Keys are case-insensitive, because Azure resource IDs are.
type Store struct {
	mu        sync.RWMutex
	resources map[string]*Resource
	bus       *Bus
	file      string // empty = memory only
	saveMu    sync.Mutex
	onReset   []func(gone []*Resource)
	atReset   []func()
	resetMu   sync.Mutex
}

// NewStore creates a store. If dataDir is not empty, state is loaded from and
// saved to dataDir/state.json so it survives restarts.
func NewStore(bus *Bus, dataDir string) (*Store, error) {
	s := &Store{resources: map[string]*Resource{}, bus: bus}
	if dataDir != "" {
		if err := os.MkdirAll(dataDir, 0o755); err != nil {
			return nil, err
		}
		s.file = filepath.Join(dataDir, "state.json")
		if err := s.load(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func key(id string) string { return strings.ToLower(strings.TrimRight(id, "/")) }

// Get returns a copy of the resource with the given ID.
func (s *Store) Get(id string) (*Resource, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.resources[key(id)]
	if !ok {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

// Exists reports whether a resource exists.
func (s *Store) Exists(id string) bool {
	_, err := s.Get(id)
	return err == nil
}

// OwnedBy returns a test for "this resource exists AND belongs to cloud".
//
// One store serves every cloud, and one Docker daemon runs every cloud's
// containers, so an engine's labels cannot say whose a container is: the
// resource's Cloud can. A reattach that kept anything the store held made
// each cloud adopt the other two's instances after a --persist restart,
// serve SSH for each again and rewrite the port and user they recorded.
func (s *Store) OwnedBy(cloud string) func(id string) bool {
	return func(id string) bool {
		r, err := s.Get(id)
		return err == nil && r.Cloud == cloud
	}
}

// OwnedNow is OwnedBy as things stand at this moment: it goes on answering
// for what existed when it was called. A resource deleted since, or being
// deleted, is out.
//
// It is for a restart's adoption, which runs while requests are already being
// served. Asking the live store there made it settle resources created a
// moment earlier by this very process: measured 2026-12-12, a create sent as
// soon as Nimbus answered read Failed, and then Succeeded, on every type but
// EKS and GKE clusters.
func (s *Store) OwnedNow(cloud string) func(id string) bool {
	then := map[string]bool{}
	for _, r := range s.List(func(r *Resource) bool { return r.Cloud == cloud }) {
		then[key(r.ID)] = true
	}
	return func(id string) bool { return then[key(id)] && s.Wanted(id) }
}

// Put creates or replaces a resource and publishes a create/update event.
// It returns true if the resource was newly created.
func (s *Store) Put(r *Resource) bool {
	now := time.Now().UTC()
	s.mu.Lock()
	existing, found := s.resources[key(r.ID)]
	if found {
		r.CreatedAt = existing.CreatedAt
		// A write that overlaps a delete does not call it off.
		r.Deleting = r.Deleting || existing.Deleting
		// Nor does one that says nothing of the secrets drop them. No
		// secrets left is an empty map.
		if r.Secrets == nil {
			r.Secrets = existing.Secrets
		}
	} else {
		r.CreatedAt = now
	}
	r.UpdatedAt = now
	c := *r
	s.resources[key(r.ID)] = &c
	s.mu.Unlock()

	action := "create"
	if found {
		action = "update"
	}
	s.bus.Publish(Event{Kind: "resource", Action: action, Cloud: r.Cloud, ResourceID: r.ID, ResourceType: r.Type, Name: r.Name, ParentID: r.ParentID, System: r.System})
	s.save()
	return !found
}

// Update applies fn to a resource's body and stores the result, with the
// read, the change and the write all under one lock.
//
// Read-modify-write on a stored resource is everywhere in this codebase: a
// hook mirrors a child into its parent, a background Provision records an
// endpoint, an operation moves a provisioning state along. Each of those
// used to Get, change the body and Put, which re-reads and therefore LOOKS
// safe. It is not. Two of them overlapping both read the same copy, and
// whichever writes second silently restores what the other had just
// changed.
//
// That is not theoretical. It is why scaling an AKS node pool lost the new
// count on a loaded machine: the pool's AfterPut wrote the count into the
// cluster while the cluster's own Provision was writing its endpoint into
// the same body, and the loser's change vanished. A real apply can lose a
// scale this way, not just a test.
//
// fn must not call back into the store -- the lock is held while it runs.
// It is given the decoded body to change in place, and may return an error
// to abandon the write.
func (s *Store) Update(id string, fn func(body map[string]any) error) error {
	s.mu.Lock()
	r, ok := s.resources[key(id)]
	if !ok {
		s.mu.Unlock()
		return ErrNotFound
	}
	var body map[string]any
	if err := json.Unmarshal(r.Body, &body); err != nil {
		s.mu.Unlock()
		return err
	}
	if body == nil {
		body = map[string]any{}
	}
	if err := fn(body); err != nil {
		s.mu.Unlock()
		return err
	}
	raw, err := json.Marshal(body)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	c := *r
	c.Body = raw
	c.UpdatedAt = time.Now().UTC()
	s.resources[key(id)] = &c
	s.mu.Unlock()

	s.bus.Publish(Event{Kind: "resource", Action: "update", Cloud: c.Cloud, ResourceID: c.ID, ResourceType: c.Type, Name: c.Name, ParentID: c.ParentID, System: c.System})
	s.save()
	return nil
}

// Delete removes a resource and everything nested under it (children first),
// publishing a delete event for each. It returns ErrNotFound if absent.
//
// The resources it removed are returned, deepest first, so a caller can run
// per-type cleanup for every one of them -- a type whose hook stops a real
// engine must get the chance to stop it when an ANCESTOR is deleted, not only
// when it is deleted directly.
func (s *Store) Delete(id string) ([]*Resource, error) {
	return s.DeleteIf(id, nil)
}

// DeleteIf is Delete, refused when check returns an error; nothing is
// removed then, and the error comes back unchanged.
//
// check is given every resource in the store, sorted by ID, and runs under
// the same lock as the removal. Looking first and deleting after would leave
// a gap: a resource created inside it was not there to refuse the delete and
// is there to be taken by the cascade. Like Update's fn, check must not call
// back into the store, and it must not change what it is handed.
func (s *Store) DeleteIf(id string, check func(all []*Resource) error) ([]*Resource, error) {
	return s.remove(id, check, nil)
}

// DeleteKeeping is Delete, except that keep may let a resource nested under id
// outlive it: it is given a copy of each and returns true after giving that
// copy a ParentID outside id, and whatever else has changed. Under the same
// lock as the removal, so nobody sees the one without the other. Like
// Update's fn, keep must not call back into the store.
func (s *Store) DeleteKeeping(id string, keep func(r *Resource) bool) ([]*Resource, error) {
	return s.remove(id, nil, keep)
}

func (s *Store) remove(id string, check func(all []*Resource) error, keep func(r *Resource) bool) ([]*Resource, error) {
	s.mu.Lock()
	if _, ok := s.resources[key(id)]; !ok {
		s.mu.Unlock()
		return nil, ErrNotFound
	}
	if check != nil {
		all := make([]*Resource, 0, len(s.resources))
		for _, r := range s.resources {
			all = append(all, r)
		}
		sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
		if err := check(all); err != nil {
			s.mu.Unlock()
			return nil, err
		}
	}
	// Collect the resource and its descendants by ID prefix.
	prefix := key(id) + "/"
	var doomed, kept []*Resource
	for k, r := range s.resources {
		if k == key(id) || strings.HasPrefix(k, prefix) || s.isDescendantLocked(r, key(id)) {
			if c := *r; keep != nil && k != key(id) && keep(&c) {
				c.UpdatedAt = time.Now().UTC()
				kept = append(kept, &c)
				continue
			}
			doomed = append(doomed, r)
		}
	}
	for _, r := range kept {
		s.resources[key(r.ID)] = r
	}
	// Deepest first, so the visualizer removes leaves before parents.
	sort.Slice(doomed, func(i, j int) bool { return len(doomed[i].ID) > len(doomed[j].ID) })
	for _, r := range doomed {
		delete(s.resources, key(r.ID))
	}
	s.mu.Unlock()

	// What stays has moved before its old parent goes.
	for _, r := range kept {
		s.bus.Publish(Event{Kind: "resource", Action: "update", Cloud: r.Cloud, ResourceID: r.ID, ResourceType: r.Type, Name: r.Name, ParentID: r.ParentID, System: r.System})
	}
	for _, r := range doomed {
		s.bus.Publish(Event{Kind: "resource", Action: "delete", Cloud: r.Cloud, ResourceID: r.ID, ResourceType: r.Type, Name: r.Name, ParentID: r.ParentID, System: r.System})
	}
	s.save()
	return doomed, nil
}

// MarkDeleting records that a resource, and everything Delete would take with
// it, is being deleted. Call it before removing what runs behind a resource
// and Delete after: a process that dies in between leaves a record a restart
// can finish from, rather than containers no record accounts for or a record
// of something that is no longer running.
func (s *Store) MarkDeleting(id string) {
	s.mu.Lock()
	prefix := key(id) + "/"
	for k, r := range s.resources {
		if k == key(id) || strings.HasPrefix(k, prefix) || s.isDescendantLocked(r, key(id)) {
			c := *r
			c.Deleting = true
			s.resources[k] = &c
		}
	}
	s.mu.Unlock()
	s.save()
}

// Wanted reports whether a resource exists and is not being deleted, which
// is what an engine asks before starting something for it.
func (s *Store) Wanted(id string) bool {
	r, err := s.Get(id)
	return err == nil && !r.Deleting
}

// isDescendantLocked follows ParentID links (for resources whose IDs are not
// nested by path, such as a resource group's members). Caller holds the lock.
func (s *Store) isDescendantLocked(r *Resource, ancestor string) bool {
	seen := 0
	for p := r.ParentID; p != "" && seen < 32; seen++ {
		if key(p) == ancestor {
			return true
		}
		next, ok := s.resources[key(p)]
		if !ok {
			return false
		}
		p = next.ParentID
	}
	return false
}

// List returns resources matching the filter, sorted by ID.
func (s *Store) List(filter func(*Resource) bool) []*Resource {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Resource, 0, len(s.resources))
	for _, r := range s.resources {
		if filter == nil || filter(r) {
			c := *r
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Children returns the direct children of a resource.
func (s *Store) Children(parentID string) []*Resource {
	return s.List(func(r *Resource) bool { return key(r.ParentID) == key(parentID) })
}

// Publish puts an event on the store's bus, for an engine that has
// something to report that is not a change to a resource -- a node
// drain that ran out of time, say -- and holds the store but not the bus.
func (s *Store) Publish(e Event) { s.bus.Publish(e) }

// OnReset registers what one cloud does once the records are gone: it empties
// what it keeps beside them -- files, items, messages, secrets, log lines --
// and puts back its root, the subscription, the account or the project. A
// client that lists subscriptions and finds none goes wrong (see
// ensureSubscription in internal/azure). gone is every record dropped, a
// parent before its children. Call it while the server is made.
//
// Until 2026-12-24 nothing beside the store was emptied: a bucket made again
// after a reset still held its old files.
func (s *Store) OnReset(f func(gone []*Resource)) { s.onReset = append(s.onReset, f) }

// BeforeReset registers what stops the containers behind one cloud's resources
// and deletes their records. Every cloud's runs at once and Reset waits for
// all of them. Call it while the server is made.
//
// Until 2026-12-24 a reset only emptied the store: a Cloud Run container was
// still up afterwards with no resource behind it. Without --persist it went
// when Nimbus stopped, and with --persist nothing would ever have removed it.
func (s *Store) BeforeReset(f func()) { s.atReset = append(s.atReset, f) }

// Reset deletes everything but what a fresh server has, and stops what runs.
//
// That takes seconds, and what is created meanwhile is kept: nothing stopped
// what it runs, so dropping its record would leave that with no owner.
func (s *Store) Reset() {
	s.resetMu.Lock()
	defer s.resetMu.Unlock()
	then := map[string]time.Time{}
	for _, r := range s.List(nil) {
		then[key(r.ID)] = r.CreatedAt
	}
	var wg sync.WaitGroup
	for _, f := range s.atReset {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f()
		}()
	}
	wg.Wait()

	s.mu.Lock()
	var kept, gone []*Resource
	for k, r := range s.resources {
		// A resource deleted and made again is a new one under an old name.
		if at, there := then[k]; there && at.Equal(r.CreatedAt) {
			delete(s.resources, k)
			gone = append(gone, r)
		} else {
			kept = append(kept, r)
		}
	}
	s.mu.Unlock()
	sort.Slice(gone, func(i, j int) bool { return gone[i].ID < gone[j].ID })
	s.bus.Publish(Event{Kind: "reset", Action: "reset"})
	s.save()
	for _, f := range s.onReset {
		f(gone)
	}
	// Whoever listens has just forgotten everything, these included.
	sort.Slice(kept, func(i, j int) bool { return kept[i].ID < kept[j].ID })
	for _, r := range kept {
		s.bus.Publish(Event{Kind: "resource", Action: "create", Cloud: r.Cloud, ResourceID: r.ID, ResourceType: r.Type, Name: r.Name, ParentID: r.ParentID, System: r.System})
	}
}

func (s *Store) load() error {
	data, err := os.ReadFile(s.file)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var list []*Resource
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	for _, r := range list {
		s.resources[key(r.ID)] = r
	}
	return nil
}

func (s *Store) save() {
	if s.file == "" {
		return
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	list := s.List(nil)
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return
	}
	tmp := s.file + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, s.file)
}
