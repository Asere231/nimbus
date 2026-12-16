package storage

import (
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Blob tags round-trip, and Get Blob Tags used to CRASH the client.
//
// Measured on 2026-12-15 with azure-storage-blob 12.31.1 driving a scratch
// server (the real SDK, not az -- the storage-blob-preview extension
// cannot drive this data plane, so `az storage blob tag` sends nothing):
//
//	set_blob_tags: HttpResponseError status=400 code=INVALID_URI
//	               "Unsupported blob operation."
//	get_blob_tags: DeserializationError "Unable to deserialize to object"
//
// The write was refused with a code naming a URI problem rather than tags,
// and the READ raised an unhandled exception inside the SDK -- which is
// worse than a refusal, because a client cannot catch what it cannot
// recognise.
//
// Microsoft's Set Blob Tags and Get Blob Tags pages, read 2026-12-15:
// PUT .../blob?comp=tags answers 204 No Content and GET answers 200, the
// body is <Tags><TagSet><Tag><Key/><Value/></Tag></TagSet></Tags>, the set
// "may contain no more than 10 tags", keys are "from 1 to 128 characters"
// and values "from 0 to 256 characters", the allowed characters are
// letters, digits, space and + - . / : = _, and "If a request provides
// invalid tags, Blob Storage returns status code 400 (Bad Request)."
// Setting tags "doesn't update the ETag or last modified time of the
// blob", and an empty TagSet removes them all.
func TestBlobTagsRoundTrip(t *testing.T) {
	h, b := newCondHandler(t)
	etag, modified := b.ETag, b.Modified

	// No tags yet: a well-formed empty document, not a 404 and not a crash.
	rec := condCall(t, h, http.MethodGet, "/docs/"+condBlob, "comp=tags", "", nil)
	if rec.Code != 200 {
		t.Fatalf("Get Blob Tags with none set = %d %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "xml") {
		t.Errorf("Content-Type = %q, want xml", ct)
	}
	var got tagsDoc
	if err := xml.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("the empty answer does not parse as <Tags>, which is what crashed the SDK: %v (%s)", err, rec.Body)
	}
	if len(got.TagSet.Tag) != 0 {
		t.Errorf("a blob with no tags reported %d", len(got.TagSet.Tag))
	}

	body := `<?xml version="1.0" encoding="utf-8"?><Tags><TagSet>` +
		`<Tag><Key>Status</Key><Value>In Progress</Value></Tag>` +
		`<Tag><Key>n</Key><Value></Value></Tag>` +
		`</TagSet></Tags>`
	rec = condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=tags", body, nil)
	if rec.Code != 204 {
		t.Fatalf("Set Blob Tags = %d, want 204: %s", rec.Code, rec.Body)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("204 carried a body: %s", rec.Body)
	}

	// Microsoft: setting tags "doesn't update the ETag or last modified
	// time of the blob". A client comparing either between reads would
	// otherwise see the blob change when only its tags did.
	after := blobNow(h, condBlob)
	if after.ETag != etag {
		t.Errorf("Set Blob Tags changed the ETag: %q -> %q", etag, after.ETag)
	}
	if !after.Modified.Equal(modified) {
		t.Errorf("Set Blob Tags changed Last-Modified: %v -> %v", modified, after.Modified)
	}

	rec = condCall(t, h, http.MethodGet, "/docs/"+condBlob, "comp=tags", "", nil)
	if rec.Code != 200 {
		t.Fatalf("Get Blob Tags = %d %s", rec.Code, rec.Body)
	}
	got = tagsDoc{}
	if err := xml.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("the answer does not parse: %v (%s)", err, rec.Body)
	}
	found := map[string]string{}
	for _, tg := range got.TagSet.Tag {
		found[tg.Key] = tg.Value
	}
	if found["Status"] != "In Progress" {
		t.Errorf("Status came back %q", found["Status"])
	}
	if v, ok := found["n"]; !ok || v != "" {
		t.Errorf("a zero-length value did not round-trip: %q present=%v", v, ok)
	}

	// An empty TagSet removes them all.
	rec = condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=tags",
		`<Tags><TagSet></TagSet></Tags>`, nil)
	if rec.Code != 204 {
		t.Fatalf("clearing tags = %d %s", rec.Code, rec.Body)
	}
	if n := len(blobNow(h, condBlob).Tags); n != 0 {
		t.Errorf("an empty TagSet left %d tags", n)
	}
}

// The documented limits are enforced with 400, because Microsoft says
// "If a request provides invalid tags, Blob Storage returns status code
// 400 (Bad Request)" -- and because a tag silently stored outside the
// limits is one a real account would have refused, which is
// works-locally-fails-in-production, the one direction this emulator must
// not fail in.
func TestInvalidBlobTagsAreRefused(t *testing.T) {
	long129 := strings.Repeat("k", 129)
	long257 := strings.Repeat("v", 257)
	eleven := strings.Builder{}
	eleven.WriteString("<Tags><TagSet>")
	for i := 0; i < 11; i++ {
		eleven.WriteString("<Tag><Key>k" + string(rune('a'+i)) + "</Key><Value>v</Value></Tag>")
	}
	eleven.WriteString("</TagSet></Tags>")

	for _, tc := range []struct{ name, body, says, code string }{
		{"eleven tags", eleven.String(), "10", "InvalidInput"},
		{"a key of 129 characters", "<Tags><TagSet><Tag><Key>" + long129 + "</Key><Value>v</Value></Tag></TagSet></Tags>", "128", "InvalidInput"},
		{"an empty key", "<Tags><TagSet><Tag><Key></Key><Value>v</Value></Tag></TagSet></Tags>", "1 to 128", "InvalidInput"},
		{"a value of 257 characters", "<Tags><TagSet><Tag><Key>k</Key><Value>" + long257 + "</Value></Tag></TagSet></Tags>", "256", "InvalidInput"},
		{"a key with a disallowed character", "<Tags><TagSet><Tag><Key>k!</Key><Value>v</Value></Tag></TagSet></Tags>", "character", "InvalidInput"},
		{"a value with a disallowed character", "<Tags><TagSet><Tag><Key>k</Key><Value>v@v</Value></Tag></TagSet></Tags>", "character", "InvalidInput"},
		{"a body that is not XML", "not xml at all", "XML", "InvalidXmlDocument"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newCondHandler(t)
			rec := condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=tags", tc.body, nil)
			if rec.Code != 400 {
				t.Fatalf("got %d, want 400: %s", rec.Code, rec.Body)
			}
			if !strings.Contains(rec.Body.String(), tc.says) {
				t.Errorf("the refusal does not say %q: %s", tc.says, rec.Body)
			}
			// A body that will not parse and a well-formed one holding a
			// bad tag are different faults, so they get different codes:
			// calling an unacceptable tag an XML problem sends a person
			// to look at their serialiser.
			if got := rec.Header().Get("x-ms-error-code"); got != tc.code {
				t.Errorf("x-ms-error-code = %q, want %q", got, tc.code)
			}
			if n := len(blobNow(h, condBlob).Tags); n != 0 {
				t.Errorf("a refused write stored %d tags", n)
			}
		})
	}
}

// A read reports how many tags a blob carries, and a snapshot inherits
// them. Microsoft's Snapshot Blob page: "Any tags associated with the base
// blob are copied to the snapshot. It isn't possible to set new tag values
// for the snapshot."
func TestTagsAreReportedAndCopiedToASnapshot(t *testing.T) {
	h, _ := newCondHandler(t)
	condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=tags",
		`<Tags><TagSet><Tag><Key>a</Key><Value>1</Value></Tag><Tag><Key>b</Key><Value>2</Value></Tag></TagSet></Tags>`, nil)

	rec := condCall(t, h, http.MethodHead, "/docs/"+condBlob, "", "", nil)
	if got := rec.Header().Get("x-ms-tag-count"); got != "2" {
		t.Errorf("x-ms-tag-count = %q, want 2", got)
	}
	// A blob with no tags sends no count rather than a zero: an absent
	// header is how a client tells "none" from "this build does not
	// report them", and real Azure omits it.
	h2, _ := newCondHandler(t)
	rec = condCall(t, h2, http.MethodHead, "/docs/"+condBlob, "", "", nil)
	if got := rec.Header().Get("x-ms-tag-count"); got != "" {
		t.Errorf("a blob with no tags reported x-ms-tag-count = %q", got)
	}

	rec = condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=snapshot", "", nil)
	if rec.Code != 201 {
		t.Fatalf("Snapshot Blob = %d %s", rec.Code, rec.Body)
	}
	snap := rec.Header().Get("x-ms-snapshot")
	if snap == "" {
		t.Fatal("no x-ms-snapshot header")
	}
	rec = condCall(t, h, http.MethodGet, "/docs/"+condBlob, "comp=tags&snapshot="+snap, "", nil)
	if rec.Code != 200 {
		t.Fatalf("Get Blob Tags on the snapshot = %d %s", rec.Code, rec.Body)
	}
	var got tagsDoc
	if err := xml.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.TagSet.Tag) != 2 {
		t.Errorf("the snapshot carries %d tags, want the base's 2", len(got.TagSet.Tag))
	}

	// Changing the base's tags afterwards leaves the snapshot's alone: a
	// snapshot cannot change. This holds today whether or not the
	// snapshot's map is a copy, because Set Blob Tags REPLACES the map
	// rather than mutating it -- so it pins the invariant rather than the
	// deep copy in cloneBlob, which an injection showed is defensive (see
	// the comment there).
	condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=tags",
		`<Tags><TagSet><Tag><Key>c</Key><Value>3</Value></Tag></TagSet></Tags>`, nil)
	rec = condCall(t, h, http.MethodGet, "/docs/"+condBlob, "comp=tags&snapshot="+snap, "", nil)
	got = tagsDoc{}
	if err := xml.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.TagSet.Tag) != 2 {
		t.Errorf("retagging the base changed the snapshot: it now carries %d tags", len(got.TagSet.Tag))
	}
}

// x-ms-if-tags DECIDES, and the three outcomes are told apart.
//
// Measured on 2026-12-15 with the real SDK, before any of this existed: an
// upload, a download and a get-properties each carrying a predicate that
// could not possibly hold -- the blob had no tags at all -- every one
// SUCCEEDED. The client said "only if the tags match" and Nimbus read and
// wrote regardless, which is the FilterExpression trap on a condition.
// Replaced the refusal that stood in its place until the predicate parser
// existed; the refusal's own test is gone, because a test asserting that a
// working feature is refused is worse than none (CLAUDE.md says so about
// KQL's dcount and DynamoDB's parentheses, twice).
//
// 412 ConditionNotMet and 400 InvalidHeaderValue are Nimbus's choices:
// Microsoft gives both STATUSES and names no code for either.
func TestIfTagsDecides(t *testing.T) {
	// A blob carrying tags, so the predicate has something to be about.
	setTags := func(t *testing.T, h *Handler) {
		t.Helper()
		rec := condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=tags",
			`<Tags><TagSet><Tag><Key>Status</Key><Value>In Progress</Value></Tag></TagSet></Tags>`, nil)
		if rec.Code != 204 {
			t.Fatalf("set tags = %d: %s", rec.Code, rec.Body)
		}
	}

	for _, tc := range []struct {
		name, method, query string
		headers             map[string]string
		okStatus            int
	}{
		{"Get Blob", "GET", "", nil, 200},
		{"Get Blob Properties", "HEAD", "", nil, 200},
		{"Get Blob Tags", "GET", "comp=tags", nil, 200},
		{"Set Blob Metadata", "PUT", "comp=metadata", nil, 200},
		{"Set Blob Tier", "PUT", "comp=tier", map[string]string{"x-ms-access-tier": "Cool"}, 200},
		{"Set Blob Tags", "PUT", "comp=tags", nil, 204},
		{"Snapshot Blob", "PUT", "comp=snapshot", nil, 201},
		{"Delete Blob", "DELETE", "", nil, 202},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := ""
			if tc.query == "comp=tags" && tc.method == http.MethodPut {
				body = `<Tags><TagSet><Tag><Key>Status</Key><Value>In Progress</Value></Tag></TagSet></Tags>`
			}
			call := func(t *testing.T, pred string) *httptest.ResponseRecorder {
				t.Helper()
				h, _ := newCondHandler(t)
				setTags(t, h)
				headers := map[string]string{}
				for k, v := range tc.headers {
					headers[k] = v
				}
				if pred != "" {
					headers[ifTagsHeader] = pred
				}
				return condCall(t, h, tc.method, "/docs/"+condBlob, tc.query, body, headers)
			}

			// A predicate that HOLDS lets the operation through.
			if rec := call(t, `"Status" = 'In Progress'`); rec.Code != tc.okStatus {
				t.Errorf("a predicate that holds = %d, want %d: %s", rec.Code, tc.okStatus, rec.Body)
			}
			// One that does not is 412, and says which header.
			rec := call(t, `"Status" = 'Done'`)
			if rec.Code != 412 {
				t.Fatalf("a predicate that does not hold = %d, want 412: %s", rec.Code, rec.Body)
			}
			// A HEAD carries no body, so x-ms-error-code is the ONLY
			// place its reason can be read and it cannot name the header
			// at all -- which is why the code is asserted for every
			// method and the header's name only where there is a body to
			// carry it.
			if tc.method != http.MethodHead && !refusalNames(rec, ifTagsHeader) {
				t.Errorf("the 412 does not name %s: %s %s", ifTagsHeader,
					rec.Header().Get("x-ms-error-code"), rec.Body)
			}
			if code := errorCodeOf(rec); code != "ConditionNotMet" {
				t.Errorf("the 412's code is %q, want ConditionNotMet", code)
			}
			// One that cannot be PARSED is 400, which is a different
			// fault from a condition that is simply unmet -- a client
			// told "not met" would go looking at its blob's tags rather
			// than at its own expression.
			rec = call(t, `"Status" = Done`)
			if rec.Code != 400 {
				t.Fatalf("an unparseable predicate = %d, want 400: %s", rec.Code, rec.Body)
			}
			if code := errorCodeOf(rec); code != "InvalidHeaderValue" {
				t.Errorf("the 400's code is %q, want InvalidHeaderValue", code)
			}
		})
	}
}

// A malformed predicate is 400 even when the blob is not there: a request
// whose condition cannot be read is a bad request whatever it addresses,
// and answering 404 would send somebody to look for a blob when the fault
// is in their expression.
func TestAMalformedPredicateIsJudgedBeforeTheBlobIsLookedUp(t *testing.T) {
	h, _ := newCondHandler(t)
	rec := condCall(t, h, http.MethodGet, "/docs/nosuchblob", "", "",
		map[string]string{ifTagsHeader: `"Status" = Done`})
	if rec.Code != 400 {
		t.Fatalf("= %d, want 400: %s", rec.Code, rec.Body)
	}
}

// A copy's destination does NOT inherit the source's tags or its tier, and
// x-ms-tags is the only way to give a copy any.
//
// Microsoft's Copy Blob page, read 2026-12-15, states both. Tags: the
// x-ms-tags row says "Sets the given query-string-encoded tags on the
// blob. Tags are not copied from the copy source", and the Remarks add
// "If the x-ms-tags header doesn't provide tags, then tags aren't copied
// from the source blob". Tier: "For block blobs, overwriting the
// destination blob will inherit the tier from the destination if
// x-ms-access-tier is not provided."
//
// Nimbus copies a blob with cloneBlob, which carries every field across,
// so both of these had to be undone deliberately -- and a teeth-check
// found nothing asserting either, because the copy tests predate tags and
// tiers.
func TestACopyDoesNotInheritTheSourcesTagsOrTier(t *testing.T) {
	const srcURL = "https://stnimbus.blob.storage.nimbus.localhost:4701/docs/" + condBlob
	setUp := func(t *testing.T) *Handler {
		t.Helper()
		h, _ := newCondHandler(t)
		condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=tags",
			`<Tags><TagSet><Tag><Key>src</Key><Value>1</Value></Tag></TagSet></Tags>`, nil)
		condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=tier", "",
			map[string]string{"x-ms-access-tier": "Archive"})
		return h
	}

	t.Run("a fresh destination gets neither", func(t *testing.T) {
		h := setUp(t)
		rec := condCall(t, h, http.MethodPut, "/docs/copy1", "", "",
			map[string]string{"x-ms-copy-source": srcURL})
		if rec.Code != 202 {
			t.Fatalf("copy = %d %s", rec.Code, rec.Body)
		}
		dst := blobNow(h, "copy1")
		if len(dst.Tags) != 0 {
			t.Errorf("the copy inherited the source's tags: %v", dst.Tags)
		}
		if dst.AccessTier != "" {
			t.Errorf("the copy inherited the source's tier: %q", dst.AccessTier)
		}
		// The control: the BYTES did come across, so the copy itself
		// worked and this is about what it carries rather than whether it
		// happened.
		if string(dst.Content) != "original" {
			t.Errorf("the copy did not carry the bytes: %q", dst.Content)
		}
	})

	t.Run("x-ms-tags sets the destination's own", func(t *testing.T) {
		h := setUp(t)
		condCall(t, h, http.MethodPut, "/docs/copy2", "", "", map[string]string{
			"x-ms-copy-source": srcURL,
			"x-ms-tags":        "dst=2&other=x+y",
		})
		dst := blobNow(h, "copy2")
		if dst.Tags["dst"] != "2" || dst.Tags["other"] != "x y" {
			t.Errorf("x-ms-tags did not land: %v", dst.Tags)
		}
		if _, ok := dst.Tags["src"]; ok {
			t.Errorf("the source's tag came across beside them: %v", dst.Tags)
		}
	})

	t.Run("x-ms-tags is held to the same limits", func(t *testing.T) {
		h := setUp(t)
		rec := condCall(t, h, http.MethodPut, "/docs/copy3", "", "", map[string]string{
			"x-ms-copy-source": srcURL,
			"x-ms-tags":        "bad%21key=v",
		})
		if rec.Code != 400 {
			t.Fatalf("a disallowed character in x-ms-tags = %d, want 400: %s", rec.Code, rec.Body)
		}
		if blobNow(h, "copy3") != nil {
			t.Error("a refused copy wrote the destination anyway")
		}
	})

	t.Run("overwriting keeps the destination's own tier", func(t *testing.T) {
		h := setUp(t)
		condCall(t, h, http.MethodPut, "/docs/copy4", "", "",
			map[string]string{"x-ms-blob-type": "BlockBlob"})
		condCall(t, h, http.MethodPut, "/docs/copy4", "comp=tier", "",
			map[string]string{"x-ms-access-tier": "Cool"})
		condCall(t, h, http.MethodPut, "/docs/copy4", "", "",
			map[string]string{"x-ms-copy-source": srcURL})
		if got := blobNow(h, "copy4").AccessTier; got != "Cool" {
			t.Errorf("after a copy over it the destination's tier is %q, want its own Cool", got)
		}
	})

	t.Run("x-ms-access-tier decides when sent", func(t *testing.T) {
		h := setUp(t)
		condCall(t, h, http.MethodPut, "/docs/copy5", "", "", map[string]string{
			"x-ms-copy-source": srcURL,
			"x-ms-access-tier": "Cold",
		})
		if got := blobNow(h, "copy5").AccessTier; got != "Cold" {
			t.Errorf("x-ms-access-tier on a copy = %q, want Cold", got)
		}
	})
}

// x-ms-if-tags on a `?snapshot=` request is judged against the SNAPSHOT's
// tags, not the base's.
//
// A snapshot carries its own tags, copied at the moment it was taken, and
// the base's may have moved on since -- so judging the base would answer a
// question about a different object, and the two answers differ exactly
// when the tags have changed, which is the case somebody takes a snapshot
// for.
func TestIfTagsOnASnapshotJudgesTheSnapshot(t *testing.T) {
	h, _ := newCondHandler(t)
	// Tag the blob, snapshot it, then retag the base differently.
	condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=tags",
		`<Tags><TagSet><Tag><Key>Status</Key><Value>old</Value></Tag></TagSet></Tags>`, nil)
	rec := condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=snapshot", "", nil)
	snap := rec.Header().Get("x-ms-snapshot")
	if snap == "" {
		t.Fatal("no snapshot was taken")
	}
	condCall(t, h, http.MethodPut, "/docs/"+condBlob, "comp=tags",
		`<Tags><TagSet><Tag><Key>Status</Key><Value>new</Value></Tag></TagSet></Tags>`, nil)

	// The snapshot still holds the OLD value.
	rec = condCall(t, h, http.MethodGet, "/docs/"+condBlob, "snapshot="+snap, "",
		map[string]string{ifTagsHeader: `"Status" = 'old'`})
	if rec.Code != 200 {
		t.Errorf("a predicate matching the snapshot's own tags = %d, want 200: %s", rec.Code, rec.Body)
	}
	// The BASE's value does not let it through, which is the assertion
	// with teeth: judging the base would make this one 200.
	rec = condCall(t, h, http.MethodGet, "/docs/"+condBlob, "snapshot="+snap, "",
		map[string]string{ifTagsHeader: `"Status" = 'new'`})
	if rec.Code != 412 {
		t.Errorf("a predicate matching the BASE's tags = %d, want 412 -- the base was judged "+
			"instead of the snapshot: %s", rec.Code, rec.Body)
	}
}
