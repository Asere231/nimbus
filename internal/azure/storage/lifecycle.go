package storage

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Lifecycle management: an account's managementPolicies/default.
//
// Until 2026-12-20 the document was stored by ARM and nothing ran it, and
// neither client could even create one (they wanted 200 and got 201). Now the
// rules run: Microsoft's "Azure Blob Storage lifecycle management overview",
// read 2026-12-20, is the source for what is here.
//
//   - A rule has filters (blobTypes, required: blockBlob or appendBlob;
//     prefixMatch, "a string like container/blobprefix", so the container's
//     name comes first; blobIndexMatch, tag conditions joined by AND) and
//     actions for the base blob, its snapshots and its previous versions.
//   - The base blob's conditions are days since modification, creation or
//     last access; a snapshot's and a version's, days since creation.
//   - "If you define more than one action on the same blob, lifecycle
//     management applies the least expensive action to the blob": delete,
//     then archive, then cold, then cool.
//   - Append blobs take only delete.
//
// Nimbus's own readings, where the page leaves it open:
//
//   - The rules are applied every second rather than once a day. Days are
//     still days: nothing is due before its time, only sooner after it.
//   - A blob with no last access time (written while tracking was off) is
//     not matched by a last-access condition. Azure counts from when tracking
//     was turned on, which Nimbus does not record; skipping deletes nothing.
//   - A tier action moves a blob only to a cooler tier than the one it has
//     (tierToHot only from Cool or Cold), and a blob in Smart is left alone.
//   - A base blob with live snapshots or an active lease is not deleted, as
//     Delete Blob would refuse it.
//   - No Event Grid event is raised for what a rule does.
//
// Refused by name: daysAfterLastTierChangeGreaterThan (Nimbus does not keep
// when a tier last changed), enableAutoTierToHotFromCool, and any action,
// condition, blob type or tag operator not listed above.

// Lifecycle is a parsed management policy.
type Lifecycle struct{ rules []lcRule }

type lcRule struct {
	name     string
	enabled  bool
	types    map[string]bool
	prefixes []string
	tags     map[string]string
	base     []lcAction
	snapshot []lcAction
	version  []lcAction
}

// lcAction is one action and the age that makes it due.
type lcAction struct {
	kind  string // delete, Archive, Cold, Cool, Hot
	since string // modification, creation, lastAccess
	days  float64
}

// cost orders actions as Microsoft does: the lowest wins.
func (a lcAction) cost() int {
	return map[string]int{"delete": 0, "Archive": 1, "Cold": 2, "Cool": 3, "Hot": 4}[a.kind]
}

var lcActions = map[string]string{
	"delete": "delete", "tierToArchive": "Archive", "tierToCold": "Cold",
	"tierToCool": "Cool", "tierToHot": "Hot",
}

var lcConditions = map[string]string{
	"daysAfterModificationGreaterThan":   "modification",
	"daysAfterCreationGreaterThan":       "creation",
	"daysAfterLastAccessTimeGreaterThan": "lastAccess",
}

// ParseLifecycle reads an ARM managementPolicies body and refuses, naming
// it, anything Nimbus would not run.
func ParseLifecycle(raw []byte) (*Lifecycle, error) {
	var doc struct {
		Properties struct {
			Policy struct {
				Rules []struct {
					Name       string
					Enabled    *bool
					Type       string
					Definition struct {
						Filters struct {
							BlobTypes      []string
							PrefixMatch    []string
							BlobIndexMatch []struct{ Name, Op, Value string }
						}
						Actions map[string]map[string]json.RawMessage
					}
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("the management policy is not JSON Nimbus can read: %v", err)
	}
	out := &Lifecycle{}
	for _, r := range doc.Properties.Policy.Rules {
		rule := lcRule{name: r.Name, enabled: r.Enabled == nil || *r.Enabled,
			types: map[string]bool{}, tags: map[string]string{}}
		if r.Type != "" && !strings.EqualFold(r.Type, "Lifecycle") {
			return nil, fmt.Errorf("rule %q has type %q; the only type is Lifecycle", r.Name, r.Type)
		}
		f := r.Definition.Filters
		if len(f.BlobTypes) == 0 {
			return nil, fmt.Errorf("rule %q names no blobTypes; blockBlob or appendBlob is required", r.Name)
		}
		for _, t := range f.BlobTypes {
			switch strings.ToLower(t) {
			case "blockblob":
				rule.types["BlockBlob"] = true
			case "appendblob":
				rule.types["AppendBlob"] = true
			default:
				return nil, fmt.Errorf("rule %q: blob type %q is not one lifecycle management acts on (blockBlob, appendBlob)", r.Name, t)
			}
		}
		rule.prefixes = f.PrefixMatch
		for _, m := range f.BlobIndexMatch {
			if m.Op != "==" {
				return nil, fmt.Errorf("rule %q: blobIndexMatch operator %q is not ==, the only one lifecycle management takes", r.Name, m.Op)
			}
			rule.tags[m.Name] = m.Value
		}
		for scope, actions := range r.Definition.Actions {
			var list []lcAction
			for name, cond := range actions {
				if name == "enableAutoTierToHotFromCool" {
					var on bool
					_ = json.Unmarshal(cond, &on)
					if on {
						return nil, fmt.Errorf("rule %q: enableAutoTierToHotFromCool is not run by Nimbus", r.Name)
					}
					continue
				}
				kind, ok := lcActions[name]
				if !ok {
					return nil, fmt.Errorf("rule %q: action %s is not one Nimbus runs (delete, tierToCool, tierToCold, tierToArchive, tierToHot)", r.Name, name)
				}
				var conds map[string]float64
				if err := json.Unmarshal(cond, &conds); err != nil {
					return nil, fmt.Errorf("rule %q: %s.%s is not a set of day counts", r.Name, scope, name)
				}
				for c, days := range conds {
					since, ok := lcConditions[c]
					if c == "daysAfterLastTierChangeGreaterThan" {
						return nil, fmt.Errorf("rule %q: daysAfterLastTierChangeGreaterThan is not run by Nimbus, which does not keep when a tier last changed", r.Name)
					}
					if !ok || (scope != "baseBlob" && since != "creation") {
						return nil, fmt.Errorf("rule %q: %s is not a condition of %s.%s", r.Name, c, scope, name)
					}
					list = append(list, lcAction{kind: kind, since: since, days: days})
				}
			}
			sort.Slice(list, func(i, j int) bool { return list[i].cost() < list[j].cost() })
			switch scope {
			case "baseBlob":
				rule.base = list
			case "snapshot":
				rule.snapshot = list
			case "version":
				rule.version = list
			default:
				return nil, fmt.Errorf("rule %q: %s is not baseBlob, snapshot or version", r.Name, scope)
			}
		}
		out.rules = append(out.rules, rule)
	}
	return out, nil
}

// ApplyLifecycle runs a policy on one account, saving what changed.
func (s *Store) ApplyLifecycle(account string, set AccountSettings, p *Lifecycle, now time.Time) {
	if a := s.Account(account); a != nil && a.lifecycle(set, p, now) {
		s.SaveBlobs(a)
	}
}

// lcStep is one thing to do, worked out under a read lock and done after.
type lcStep struct {
	c    *Container
	b    *Blob
	what string // "", "snapshot" or "version"
	act  lcAction
}

// lifecycle runs a policy once, and says whether anything changed.
func (a *Account) lifecycle(set AccountSettings, p *Lifecycle, now time.Time) bool {
	var steps []lcStep
	for _, c := range a.Containers() {
		c.rules.Store(&keepRules{days: set.BlobRetention, permanent: set.PermanentDelete,
			versioning: set.Versioning, tracking: set.LastAccess, now: func() time.Time { return now }})
		c.mu.RLock()
		for name, b := range c.blobs {
			r := p.matching(c, b)
			if r == nil {
				continue
			}
			if act, ok := r.due(r.base, b, now, set.LastAccess); ok {
				steps = append(steps, lcStep{c, b, "", act})
			}
			for _, s := range c.snaps[name] {
				if act, ok := r.due(r.snapshot, s, now, false); ok && s.Deleted == nil {
					steps = append(steps, lcStep{c, s, "snapshot", act})
				}
			}
			for _, v := range c.versions[name] {
				if act, ok := r.due(r.version, v, now, false); ok && v.Deleted == nil {
					steps = append(steps, lcStep{c, v, "version", act})
				}
			}
		}
		c.mu.RUnlock()
	}
	changed := false
	for _, s := range steps {
		changed = s.do(now) || changed
	}
	return changed
}

// matching is the first enabled rule that covers a blob.
func (p *Lifecycle) matching(c *Container, b *Blob) *lcRule {
	if b.uncommitted || b.dir {
		return nil
	}
	path := c.Name + "/" + b.Name
	for i := range p.rules {
		r := &p.rules[i]
		if !r.enabled || !r.types[b.BlobType] {
			continue
		}
		if len(r.prefixes) > 0 {
			ok := false
			for _, pre := range r.prefixes {
				ok = ok || strings.HasPrefix(path, pre)
			}
			if !ok {
				continue
			}
		}
		ok := true
		for k, v := range r.tags {
			ok = ok && b.Tags[k] == v
		}
		if ok {
			return r
		}
	}
	return nil
}

// due is the cheapest action whose age has passed, if a blob's tier lets it
// act.
func (r *lcRule) due(list []lcAction, b *Blob, now time.Time, tracking bool) (lcAction, bool) {
	for _, act := range list {
		if b.BlobType == "AppendBlob" && act.kind != "delete" {
			continue
		}
		var since time.Time
		switch {
		case act.since == "modification":
			since = b.Modified
		case act.since == "lastAccess":
			if !tracking || b.accessed == nil || b.accessed.Load() == 0 {
				continue
			}
			since = time.Unix(0, b.accessed.Load())
		case b.Snapshot != "":
			since = b.snapAt
		case b.prior:
			since = b.verAt
		default:
			since = b.Created
		}
		if since.IsZero() || now.Sub(since) <= time.Duration(act.days*float64(24*time.Hour)) {
			continue
		}
		if act.kind == "delete" || cooler(b.AccessTier, act.kind) {
			return act, true
		}
	}
	return lcAction{}, false
}

// cooler says whether moving from one tier to another is a move a rule
// makes.
func cooler(from, to string) bool {
	rank := map[string]int{"": 0, "Hot": 0, "Cool": 1, "Cold": 2, "Archive": 3}
	r, ok := rank[from]
	if !ok { // Smart, or a premium tier
		return false
	}
	if to == "Hot" {
		return r == 1 || r == 2
	}
	return rank[to] > r
}

func (s lcStep) do(now time.Time) bool {
	if s.act.kind != "delete" {
		s.c.setTier(s.b, s.act.kind)
		return true
	}
	switch s.what {
	case "snapshot":
		found, _ := s.c.removeSnapshots(s.b.Name, func(x *Blob) bool { return x == s.b })
		return found
	case "version":
		found, _ := s.c.removeVersion(s.b.Name, s.b.verAt)
		return found
	}
	s.c.mu.RLock()
	current := s.c.blobs[s.b.Name] == s.b
	blocked := len(s.c.liveSnapshots(s.b.Name)) > 0 || (s.b.Lease != nil && s.b.Lease.held(now))
	s.c.mu.RUnlock()
	if !current || blocked {
		return false
	}
	s.c.removeBlob(s.b.Name)
	return true
}
