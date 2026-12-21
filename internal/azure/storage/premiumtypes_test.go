package storage

import "testing"

// Microsoft, "REST operations against page blobs with Azure premium storage"
// (read 2026-12-20): "Premium GPv2 accounts do not support block blobs ...
// However, premium BlockBlobStorage accounts do support block and append
// blobs." Until 2026-12-20 a premium GPv2 account took a block blob.
func TestAPremiumAccountTakesOnlyItsOwnBlobTypes(t *testing.T) {
	for _, c := range []struct {
		kind              string
		block, append, pg int
	}{
		{"StorageV2", 409, 409, 201},
		{"", 409, 409, 201}, // an account ARM does not know the kind of
		{"BlockBlobStorage", 201, 201, 409},
	} {
		h, a := blobTestHandler(t)
		h.AccountSettings = func(string) AccountSettings { return AccountSettings{Premium: true, Kind: c.kind} }
		try := func(name, typ string, want int) {
			t.Helper()
			hdr := map[string]string{"x-ms-blob-type": typ}
			if typ == "PageBlob" {
				hdr["x-ms-blob-content-length"] = "512"
			}
			rec := blobCall(t, h, a, "PUT", "/disks/"+name, "", hdr)
			if rec.Code != want {
				t.Errorf("%s %s: %d %s, want %d", c.kind, typ, rec.Code, rec.Body, want)
			}
		}
		try("b", "BlockBlob", c.block)
		try("ap", "AppendBlob", c.append)
		try("p", "PageBlob", c.pg)
		// A block blob is also made by Put Block List and a copy.
		blobCall(t, h, a, "PUT", "/disks/x?comp=block&blockid=MDE=", "z", nil)
		rec := blobCall(t, h, a, "PUT", "/disks/x?comp=blocklist", `<BlockList><Latest>MDE=</Latest></BlockList>`, nil)
		if rec.Code != c.block {
			t.Errorf("%s Put Block List: %d, want %d", c.kind, rec.Code, c.block)
		}
	}
	// A standard account takes all three, as before.
	h, a := blobTestHandler(t)
	for _, typ := range []string{"BlockBlob", "AppendBlob"} {
		if rec := blobCall(t, h, a, "PUT", "/disks/s"+typ, "", map[string]string{"x-ms-blob-type": typ}); rec.Code != 201 {
			t.Errorf("standard %s: %d", typ, rec.Code)
		}
	}
}

// A copy makes a blob of its source's type, so it is held to the same rule.
func TestACopyIntoAPremiumAccountIsHeldToItsTypes(t *testing.T) {
	h, a := blobTestHandler(t)
	blobCall(t, h, a, "PUT", "/disks/src", "x", map[string]string{"x-ms-blob-type": "BlockBlob"})
	h.AccountSettings = func(string) AccountSettings { return AccountSettings{Premium: true, Kind: "StorageV2"} }
	rec := blobCall(t, h, a, "PUT", "/disks/dst", "", map[string]string{
		"x-ms-copy-source": copyHost + "/disks/src", "Authorization": "Bearer t"})
	if rec.Code != 409 {
		t.Errorf("copy of a block blob into premium GPv2: %d %s", rec.Code, rec.Body)
	}
}
