package storage

import (
	"net/http"
	"testing"
)

// A blob's tags and its tier are on disk once the write that set them has
// been answered, with no later write to save them by the way.
//
// That last clause is the whole shape of this test, and it comes from this
// project's own history: Set Container Metadata, Set Blob Metadata, Set
// Blob Properties and Put Block List all once changed memory only, and the
// first measurement of the container case PASSED because a blob upload
// afterwards saved the whole account, metadata included. So each write
// under test here is the LAST one before the restart.
//
// Neither value can be recovered from anything else on disk -- the bytes
// say nothing about a tier, and nothing at all about tags -- so losing
// them would make a restart report a tagged, tiered blob as having
// neither, which is the silent direction.
func TestBlobTagsAndTierSurviveARestart(t *testing.T) {
	t.Run("tags", func(t *testing.T) {
		dir := t.TempDir()
		h := persistedHandler(t, dir)
		persistCall(t, h, http.MethodPut, "/docs/b1?comp=tags",
			`<Tags><TagSet><Tag><Key>Status</Key><Value>In Progress</Value></Tag></TagSet></Tags>`, nil)
		b := reloadDocs(t, dir).Blob("b1")
		if b == nil {
			t.Fatal("the blob did not survive the restart")
		}
		if got := b.Tags["Status"]; got != "In Progress" {
			t.Errorf("after the restart the tag reads %q, want %q (tags: %v)", got, "In Progress", b.Tags)
		}
	})

	t.Run("tier", func(t *testing.T) {
		dir := t.TempDir()
		h := persistedHandler(t, dir)
		persistCall(t, h, http.MethodPut, "/docs/b1?comp=tier", "",
			map[string]string{"x-ms-access-tier": "Cool"})
		b := reloadDocs(t, dir).Blob("b1")
		if b == nil {
			t.Fatal("the blob did not survive the restart")
		}
		if b.AccessTier != "Cool" {
			t.Errorf("after the restart the tier reads %q, want Cool", b.AccessTier)
		}
	})

	// A page blob's sequence number was already persisted; a SNAPSHOT's
	// tier was not, because a snapshot's own manifest entry had no tier
	// field until this change. A snapshot carries its own tier, so a
	// restart that gave it the base's would report a tier nobody set on
	// it.
	t.Run("a snapshot's own tier", func(t *testing.T) {
		dir := t.TempDir()
		h := persistedHandler(t, dir)
		// condCall rather than persistCall, because this one needs the
		// response: both drive the same "stnimbus" account.
		rec := condCall(t, h, http.MethodPut, "/docs/b1", "comp=snapshot", "", nil)
		if rec.Code != 201 {
			t.Fatalf("snapshot = %d %s", rec.Code, rec.Body)
		}
		snap := rec.Header().Get("x-ms-snapshot")
		persistCall(t, h, http.MethodPut, "/docs/b1?comp=tier&snapshot="+snap, "",
			map[string]string{"x-ms-access-tier": "Archive"})

		c := reloadDocs(t, dir)
		snaps := c.Snapshots("b1")
		if len(snaps) != 1 {
			t.Fatalf("the snapshot did not survive the restart (%d snapshots)", len(snaps))
		}
		if snaps[0].AccessTier != "Archive" {
			t.Errorf("after the restart the snapshot's tier reads %q, want Archive", snaps[0].AccessTier)
		}
		if b := c.Blob("b1"); b.AccessTier != "" {
			t.Errorf("the base picked up the snapshot's tier: %q", b.AccessTier)
		}
	})
}
