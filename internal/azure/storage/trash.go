package storage

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// Container and share soft delete.
//
// With containerDeleteRetentionPolicy or shareDeleteRetentionPolicy on, a
// deleted container or share is kept whole -- what is in it, its snapshots,
// metadata and policies -- for the days the setting says, and can be restored
// while no other has taken its name. Deleting it twice leaves two, told apart
// by a version. As for blobs, the days are decided at the delete.
//
// Microsoft makes a client wait 30 seconds after a delete before the name can
// be used or restored. Nimbus does not: its delete is finished when it is
// answered.

// removal is set on a container or a share that is soft-deleted.
type removal struct {
	deletion
	Version string `json:"version"`
}

// removedFor is the mark of a delete now, or nil when nothing is kept. taken
// is the versions in use already.
func removedFor(days int, now time.Time, taken func(string) bool) *removal {
	if days == 0 {
		return nil
	}
	// Microsoft's example, 01D2AC0C18EDFE36, is a Windows file time: 100 ns
	// ticks since 1601.
	ticks := now.UnixNano()/100 + 116444736000000000
	for taken(fmt.Sprintf("%016X", ticks)) {
		ticks++
	}
	return &removal{deletion: *deletedFor(days, now), Version: fmt.Sprintf("%016X", ticks)}
}

// RemoveContainer deletes a container, keeping it if the account does. It is
// how both the data plane and ARM delete one.
func (h *Handler) RemoveContainer(a *Account, name string) bool {
	days := h.settings(a).ContainerRetention
	a.mu.Lock()
	c := a.containers[strings.ToLower(name)]
	if c != nil {
		delete(a.containers, strings.ToLower(name))
		if r := removedFor(days, h.clock(), func(v string) bool { return a.goneContainer(name, v) >= 0 }); r != nil {
			c.mu.Lock()
			c.removed, c.Lease = r, nil
			c.mu.Unlock()
			a.goneContainers = append(a.goneContainers, c)
		}
	}
	a.mu.Unlock()
	if c != nil {
		h.store.Save(a)
	}
	return c != nil
}

// RemoveShare is the same for a file share. The caller may hold the share's
// own lock, so this one does not ask for it.
func (h *Handler) RemoveShare(a *Account, name string) bool {
	days := h.settings(a).ShareRetention
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.shares[strings.ToLower(name)]
	if s == nil {
		return false
	}
	delete(a.shares, strings.ToLower(name))
	if r := removedFor(days, h.clock(), func(v string) bool { return a.goneShare(name, v) >= 0 }); r != nil {
		s.removed.Store(r)
		a.goneShares = append(a.goneShares, s)
	}
	return true
}

// goneContainer and goneShare are where a deleted one is, or -1. The caller
// has the account's lock.
func (a *Account) goneContainer(name, version string) int {
	for i, c := range a.goneContainers {
		if strings.EqualFold(c.Name, name) && strings.EqualFold(c.removed.Version, version) {
			return i
		}
	}
	return -1
}

func (a *Account) goneShare(name, version string) int {
	for i, s := range a.goneShares {
		if strings.EqualFold(s.Name, name) && strings.EqualFold(s.removed.Load().Version, version) {
			return i
		}
	}
	return -1
}

// expireRemoved lets go of the containers and shares kept long enough.
func (a *Account) expireRemoved(now time.Time) (any bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var containers []*Container
	for _, c := range a.goneContainers {
		if now.Before(c.removed.Until) {
			containers = append(containers, c)
		}
	}
	var shares []*Share
	for _, s := range a.goneShares {
		if now.Before(s.removed.Load().Until) {
			shares = append(shares, s)
		}
	}
	any = len(containers) != len(a.goneContainers) || len(shares) != len(a.goneShares)
	a.goneContainers, a.goneShares = containers, shares
	return any
}

// RemovedContainers and RemovedShares are what is still kept, by name and
// oldest first.
func (h *Handler) RemovedContainers(a *Account) []Removed {
	h.expireRemoved(a)
	a.mu.RLock()
	defer a.mu.RUnlock()
	var out []Removed
	for _, c := range a.goneContainers {
		out = append(out, removedAs(c.Name, *c.removed, h.clock()))
	}
	return sorted(out)
}

func (h *Handler) RemovedShares(a *Account) []Removed {
	h.expireRemoved(a)
	a.mu.RLock()
	gone := append([]*Share(nil), a.goneShares...)
	a.mu.RUnlock()
	var out []Removed
	for _, s := range gone {
		mark := s.removed.Load()
		if mark == nil {
			continue // restored since
		}
		r := removedAs(s.Name, *mark, h.clock())
		s.mu.Lock()
		r.Settings = s.settings()
		s.mu.Unlock()
		out = append(out, r)
	}
	return sorted(out)
}

// Removed is a soft-deleted container or share, as a listing reports it.
type Removed struct {
	Name, Version string
	At            time.Time
	DaysLeft      int
	Settings      ShareSettings // a share's
}

func removedAs(name string, r removal, now time.Time) Removed {
	return Removed{Name: name, Version: r.Version, At: r.At, DaysLeft: r.daysLeft(now)}
}

func sorted(out []Removed) []Removed {
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Version < out[j].Version
	})
	return out
}

func (h *Handler) expireRemoved(a *Account) {
	if a.expireRemoved(h.clock()) {
		h.store.SaveBlobs(a)
	}
}

// restoreContainer is Restore Container. Microsoft's page: 409 when a
// container has the name, and 409 again when there is no such deleted one, it
// has been restored already or its retention has ended. It names no codes.
func (h *Handler) restoreContainer(w http.ResponseWriter, r *http.Request, a *Account, name string) string {
	from, version := r.Header.Get("x-ms-deleted-container-name"), r.Header.Get("x-ms-deleted-container-version")
	if from == "" || version == "" {
		WriteError(w, 400, "MissingRequiredHeader",
			"Restore Container needs x-ms-deleted-container-name and x-ms-deleted-container-version.")
		return "blob: restore without a name"
	}
	if !strings.EqualFold(from, name) {
		WriteError(w, 400, "InvalidHeaderValue",
			"A container can be restored only to its own name: "+from+" is the deleted one and "+name+" is in the URL.")
		return "blob: restore to another name"
	}
	a.mu.Lock()
	at, live := a.goneContainer(name, version), a.containers[strings.ToLower(name)] != nil
	var c *Container
	if at >= 0 && !live {
		c = a.goneContainers[at]
		a.goneContainers = append(a.goneContainers[:at:at], a.goneContainers[at+1:]...)
		c.mu.Lock()
		c.removed = nil
		c.mu.Unlock()
		a.containers[strings.ToLower(name)] = c
	}
	a.mu.Unlock()
	switch {
	case live:
		WriteError(w, 409, "ContainerAlreadyExists", "A container named "+name+" exists, so the deleted one cannot be restored.")
		return ""
	case c == nil:
		WriteError(w, 409, "ContainerNotFound", "There is no deleted container "+name+" with version "+version+".")
		return ""
	}
	h.changed(a.Name, c.Name, "create")
	h.persist(a)
	setCommonHeaders(w)
	w.WriteHeader(201)
	return ""
}

// RestoreShare brings a deleted share back, for the data plane and ARM. code
// is empty when it did: 409 when a share has the name, 404 when there is no
// such deleted one.
func (h *Handler) RestoreShare(a *Account, name, from, version string) (status int, code, msg string) {
	if from == "" || version == "" {
		return 400, "MissingRequiredHeader", "Restoring a share needs the deleted share's name and version."
	}
	if !strings.EqualFold(from, name) {
		return 400, "InvalidHeaderValue", "A share can be restored only to its own name: " + from + " is the deleted one, not " + name + "."
	}
	h.expireRemoved(a)
	a.mu.Lock()
	at, live := a.goneShare(name, version), a.shares[strings.ToLower(name)] != nil
	var s *Share
	if at >= 0 && !live {
		s = a.goneShares[at]
		a.goneShares = append(a.goneShares[:at:at], a.goneShares[at+1:]...)
		s.removed.Store(nil)
		a.shares[strings.ToLower(name)] = s
	}
	a.mu.Unlock()
	switch {
	case live:
		return 409, "ShareAlreadyExists", "A share named " + name + " exists, so the deleted one cannot be restored."
	case at < 0:
		return 404, "ShareNotFound", "There is no deleted share " + name + " with version " + version + "."
	}
	s.mu.Lock()
	s.Lease = nil
	s.mu.Unlock()
	h.store.SaveShares(a)
	h.shareChanged(a, name, "create")
	return 201, "", ""
}

// withRemovedShares puts the soft-deleted shares among the live ones, each
// before one of its own name.
func (a *Account) withRemovedShares(live []*Share) []*Share {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := append(append([]*Share{}, a.goneShares...), live...)
	key := func(s *Share) string {
		if r := s.removed.Load(); r != nil {
			return s.Name + "\x00" + r.Version
		}
		return s.Name + "\x00~"
	}
	sort.SliceStable(out, func(i, j int) bool { return key(out[i]) < key(out[j]) })
	return out
}

// listedContainer is a container as a listing sees it.
type listedContainer struct {
	*Container
	removed *removal
}

// containersToList is the live containers, with the soft-deleted ones among
// them when asked for, each before one of its own name.
func (a *Account) containersToList(deleted bool) []listedContainer {
	var out []listedContainer
	for _, c := range a.Containers() {
		out = append(out, listedContainer{c, nil})
	}
	if deleted {
		a.mu.RLock()
		for _, c := range a.goneContainers {
			out = append(out, listedContainer{c, c.removed})
		}
		a.mu.RUnlock()
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].order() < out[j].order()
	})
	return out
}

func (c listedContainer) order() string {
	if c.removed != nil {
		return c.removed.Version
	}
	return "~"
}
