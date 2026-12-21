package storage

import (
	"strings"
	"testing"
	"time"
)

const day = 24 * time.Hour

func policy(t *testing.T, raw string) *Lifecycle {
	t.Helper()
	p, err := ParseLifecycle([]byte(raw))
	if err != nil {
		t.Fatalf("ParseLifecycle: %v", err)
	}
	return p
}

// born is when a blob was written, so a test can say "n days later".
func (k *keeper) born(name string) time.Time {
	k.t.Helper()
	b := k.a.Container("disks").Blob(name)
	if b == nil {
		k.t.Fatalf("no blob %s", name)
	}
	return b.Modified
}

func (k *keeper) tier(name string) string {
	k.t.Helper()
	if b := k.a.Container("disks").Blob(name); b != nil {
		return b.AccessTier
	}
	return "(gone)"
}

const tierAndDelete = `{"properties":{"policy":{"rules":[{"name":"r1","enabled":true,"type":"Lifecycle",
 "definition":{"filters":{"blobTypes":["blockBlob"],"prefixMatch":["disks/logs/"]},
 "actions":{"baseBlob":{"tierToCool":{"daysAfterModificationGreaterThan":1},
                        "tierToArchive":{"daysAfterModificationGreaterThan":10},
                        "delete":{"daysAfterModificationGreaterThan":30}}}}}]}}}`

func TestALifecycleRuleTiersThenDeletesByAge(t *testing.T) {
	k := newKeeper(t, 0)
	k.put("logs/a", "x")
	k.put("other/b", "y")
	t0 := k.born("logs/a")
	p := policy(t, tierAndDelete)

	// One day is not "greater than one day".
	k.a.lifecycle(k.set, p, t0.Add(day))
	if got := k.tier("logs/a"); got != "" {
		t.Fatalf("after one day the tier is %q", got)
	}
	k.a.lifecycle(k.set, p, t0.Add(day+time.Minute))
	if got := k.tier("logs/a"); got != "Cool" {
		t.Fatalf("after a day and a minute the tier is %q, want Cool", got)
	}
	// Two actions due at once: the cheaper one, Archive, wins over Cool.
	k.a.lifecycle(k.set, p, t0.Add(11*day))
	if got := k.tier("logs/a"); got != "Archive" {
		t.Fatalf("after 11 days the tier is %q, want Archive", got)
	}
	// Delete beats every tier.
	if !k.a.lifecycle(k.set, p, t0.Add(31*day)) {
		t.Fatal("a delete reported no change")
	}
	if got := k.tier("logs/a"); got != "(gone)" {
		t.Fatalf("after 31 days logs/a is %q", got)
	}
	// The prefix names the container first, and other/b is outside it.
	if got := k.tier("other/b"); got != "" {
		t.Fatalf("other/b was touched: %q", got)
	}
}

func TestALifecycleDeleteKeepsWhatSoftDeleteKeeps(t *testing.T) {
	k := newKeeper(t, 0)
	k.put("logs/a", "x")
	// Turned on with no request since, as after a restart: the sweep must
	// take the account's settings itself, not the last request's.
	k.set.BlobRetention = 7
	t0 := k.born("logs/a")
	k.a.lifecycle(k.set, policy(t, tierAndDelete), t0.Add(31*day))
	k.lists("deleted", "logs/a+d")
	k.want(200, "PUT", "/disks/logs/a?comp=undelete", nil)
	k.reads("/disks/logs/a", "x")
}

func TestADisabledRuleOrAnotherTypeDoesNothing(t *testing.T) {
	k := newKeeper(t, 0)
	k.put("logs/a", "x")
	blobCall(t, k.h, k.a, "PUT", "/disks/logs/app", "", map[string]string{"x-ms-blob-type": "AppendBlob"})
	t0 := k.born("logs/a")
	off := policy(t, strings.Replace(tierAndDelete, `"enabled":true`, `"enabled":false`, 1))
	k.a.lifecycle(k.set, off, t0.Add(31*day))
	if k.tier("logs/a") != "" {
		t.Fatal("a disabled rule acted")
	}
	k.a.lifecycle(k.set, policy(t, tierAndDelete), t0.Add(31*day))
	if k.tier("logs/app") == "(gone)" {
		t.Fatal("a blockBlob rule deleted an append blob")
	}
}

func TestLifecycleFiltersOnIndexTags(t *testing.T) {
	k := newKeeper(t, 0)
	k.put("a", "x")
	k.put("b", "y")
	blobCall(t, k.h, k.a, "PUT", "/disks/a?comp=tags",
		`<Tags><TagSet><Tag><Key>stage</Key><Value>done</Value></Tag></TagSet></Tags>`, nil)
	p := policy(t, `{"properties":{"policy":{"rules":[{"name":"t","enabled":true,"type":"Lifecycle",
	 "definition":{"filters":{"blobTypes":["blockBlob"],"blobIndexMatch":[{"name":"stage","op":"==","value":"done"}]},
	 "actions":{"baseBlob":{"delete":{"daysAfterModificationGreaterThan":0}}}}}]}}}`)
	k.a.lifecycle(k.set, p, k.born("b").Add(time.Minute))
	if k.tier("a") != "(gone)" || k.tier("b") == "(gone)" {
		t.Fatalf("a=%q b=%q, want a gone and b kept", k.tier("a"), k.tier("b"))
	}
}

func TestLifecycleByLastAccessNeedsAnAccess(t *testing.T) {
	k := newKeeper(t, 0)
	k.set.LastAccess = true
	k.put("seen", "x")
	k.set.LastAccess = false
	k.put("unseen", "y") // written while tracking was off: no last access time
	k.set.LastAccess = true
	p := policy(t, `{"properties":{"policy":{"rules":[{"name":"a","enabled":true,"type":"Lifecycle",
	 "definition":{"filters":{"blobTypes":["blockBlob"]},
	 "actions":{"baseBlob":{"tierToCool":{"daysAfterLastAccessTimeGreaterThan":5}}}}}]}}}`)
	// Ten days: long enough that unseen's own Last-Modified would be past
	// five too, so a rule falling back to it would tier unseen.
	k.a.lifecycle(k.set, p, k.now.Add(10*day))
	if k.tier("seen") != "Cool" {
		t.Errorf("seen is %q, want Cool", k.tier("seen"))
	}
	if k.tier("unseen") != "" {
		t.Errorf("a blob with no last access time was tiered: %q", k.tier("unseen"))
	}
}

func TestLifecycleActsOnSnapshotsAndVersions(t *testing.T) {
	k := newKeeper(t, 0)
	k.set.Versioning = true
	k.write("v", "1")
	k.write("v", "2")
	k.want(201, "PUT", "/disks/v?comp=snapshot", nil)
	p := policy(t, `{"properties":{"policy":{"rules":[{"name":"s","enabled":true,"type":"Lifecycle",
	 "definition":{"filters":{"blobTypes":["blockBlob"]},
	 "actions":{"snapshot":{"delete":{"daysAfterCreationGreaterThan":2}},
	            "version":{"tierToCool":{"daysAfterCreationGreaterThan":2}}}}}]}}}`)
	before := k.history("v")
	k.a.lifecycle(k.set, p, k.now.Add(3*day))
	c := k.a.Container("disks")
	if n := len(c.Snapshots("v")); n != 0 {
		t.Errorf("%d snapshots left, want none", n)
	}
	for _, v := range c.versions["v"] {
		if v.AccessTier != "Cool" {
			t.Errorf("version %s is %q, want Cool", v.Version, v.AccessTier)
		}
	}
	if k.tier("v") != "" {
		t.Errorf("the current version was tiered by a version rule: %q", k.tier("v"))
	}
	if after := k.history("v"); after != before {
		t.Errorf("history changed from %s to %s", before, after)
	}
}

func TestAPolicyNimbusCannotRunIsRefusedByName(t *testing.T) {
	for name, raw := range map[string]string{
		"tier change":                `"baseBlob":{"tierToArchive":{"daysAfterLastTierChangeGreaterThan":1}}`,
		"auto tier":                  `"baseBlob":{"enableAutoTierToHotFromCool":true,"tierToCool":{"daysAfterLastAccessTimeGreaterThan":1}}`,
		"an action":                  `"baseBlob":{"tierToSmart":{"daysAfterModificationGreaterThan":1}}`,
		"a condition":                `"baseBlob":{"delete":{"daysAfterSomethingGreaterThan":1}}`,
		"a snapshot by modification": `"snapshot":{"delete":{"daysAfterModificationGreaterThan":1}}`,
	} {
		_, err := ParseLifecycle([]byte(`{"properties":{"policy":{"rules":[{"name":"x","enabled":true,"type":"Lifecycle",
		 "definition":{"filters":{"blobTypes":["blockBlob"]},"actions":{` + raw + `}}}]}}}`))
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if name == "tier change" && !strings.Contains(err.Error(), "does not keep when a tier last changed") {
			t.Errorf("the refusal does not say why: %v", err)
		}
	}
	for name, raw := range map[string]string{
		"page blob": `"filters":{"blobTypes":["pageBlob"]},"actions":{"baseBlob":{"delete":{"daysAfterModificationGreaterThan":1}}}`,
		"no types":  `"filters":{},"actions":{"baseBlob":{"delete":{"daysAfterModificationGreaterThan":1}}}`,
		"an op":     `"filters":{"blobTypes":["blockBlob"],"blobIndexMatch":[{"name":"a","op":">","value":"1"}]},"actions":{"baseBlob":{"delete":{"daysAfterModificationGreaterThan":1}}}`,
	} {
		_, err := ParseLifecycle([]byte(`{"properties":{"policy":{"rules":[{"name":"x","enabled":true,"type":"Lifecycle","definition":{` + raw + `}}]}}}`))
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestARuleOnlyMovesABlobToACoolerTier(t *testing.T) {
	k := newKeeper(t, 0)
	k.put("logs/a", "x")
	k.want(200, "PUT", "/disks/logs/a?comp=tier", map[string]string{"x-ms-access-tier": "Archive"})
	k.a.lifecycle(k.set, policy(t, tierAndDelete), k.born("logs/a").Add(2*day))
	if got := k.tier("logs/a"); got != "Archive" {
		t.Errorf("an archived blob was moved to %q by a tierToCool rule", got)
	}
}

func TestABlobWithSnapshotsIsNotDeletedByARule(t *testing.T) {
	k := newKeeper(t, 0)
	k.put("logs/a", "x")
	k.want(201, "PUT", "/disks/logs/a?comp=snapshot", nil)
	k.a.lifecycle(k.set, policy(t, tierAndDelete), k.born("logs/a").Add(31*day))
	if got := k.tier("logs/a"); got == "(gone)" {
		t.Error("a blob with a live snapshot was deleted, which Delete Blob would refuse")
	}
}

func TestAnAppendBlobRuleOnlyDeletes(t *testing.T) {
	k := newKeeper(t, 0)
	blobCall(t, k.h, k.a, "PUT", "/disks/app", "", map[string]string{"x-ms-blob-type": "AppendBlob"})
	p := policy(t, `{"properties":{"policy":{"rules":[{"name":"a","enabled":true,"type":"Lifecycle",
	 "definition":{"filters":{"blobTypes":["appendBlob"]},
	 "actions":{"baseBlob":{"tierToCool":{"daysAfterModificationGreaterThan":0}}}}}]}}}`)
	k.a.lifecycle(k.set, p, k.born("app").Add(time.Minute))
	if got := k.tier("app"); got != "" {
		t.Errorf("an append blob was tiered to %q", got)
	}
}
