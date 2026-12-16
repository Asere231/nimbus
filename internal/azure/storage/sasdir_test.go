package storage

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// The DIRECTORY service SAS, sr=d.
//
// It was refused by name until 2026-12-16, and the refusal was honest --
// unlike the queue and table one beside it, which blamed a missing `sr` a
// real token is not supposed to carry. What the measurement settled is
// that `sr=d` is NOT an ADLS Gen2 feature, which is how it had been
// carried in the roadmap for several milestones. Microsoft's own `sr`
// table says nothing about a hierarchical namespace in the `d` row (the
// only HNS mentions on create-service-sas are the `e`, `o` and `p`
// permission letters), and a real token from
// `az storage fs directory generate-sas` verifies against the ORDINARY
// blob string-to-sign -- reproduced offline from the account key on
// 2026-12-16:
//
//	sp|st|se|/blob/{account}/{container}/{dirpath}|si|sip|spr|sv|
//	  sr|sst|ses|rscc|rscd|rsce|rscl|rsct
//
// with NO trailing slash on the resource and `sdd` NOT among the signed
// fields. So it is a prefix-scoped container SAS.
//
// The decisive consequence, and the thing that makes this small: `sdd` is
// unsigned but it is an INPUT to the signed string. The server
// reconstructs the directory as the first `sdd` segments of the path the
// request addresses, so a client that lies about the depth produces a
// different canonical resource and the SIGNATURE fails. There is no
// prefix matching anywhere, and the boundary between `d1/d2` and a
// sibling `d1/d2x` is structural rather than a trailing-slash
// convention.
//
// Microsoft on the depth, verbatim (read 2026-12-16): "you must also
// specify the signedDirectoryDepth (sdd) field to indicate the number of
// subdirectories under the root directory. The value of the sdd field
// must be a non-negative integer." And: "the root directory
// https://{account}.blob.core.windows.net/{container}/ has a depth of 0.
// Each subdirectory within the root directory adds to the depth by 1. The
// directory https://{account}.blob.core.windows.net/{container}/d1/d2 has
// a depth of 2."

// sasDirFixture is an account whose container holds blobs chosen so that
// the directory boundary is testable: one INSIDE d1/d2, one in the
// SIBLING directory d1/d2x (which a string-prefix test would wrongly
// admit), one in another directory entirely, one at the top level
// (shallower than a depth of 2), one nested deeper inside d1/d2, and one
// named exactly `d1/d2` -- the directory's own path.
func sasDirFixture(t *testing.T) (*Handler, *Account) {
	t.Helper()
	store := NewStore()
	a := store.CreateAccount("stnimbus")
	c, ok := a.CreateContainer("docs", nil, "")
	if !ok {
		t.Fatal("could not create the container")
	}
	for _, name := range []string{
		"d1/d2/inside.txt",
		"d1/d2/sub/deeper.txt",
		"d1/d2x/sibling.txt",
		"d1/other/elsewhere.txt",
		"top.txt",
		"d1/d2",
	} {
		c.PutBlob(&Blob{Name: name, Content: []byte(name)})
	}
	return NewHandler(store), a
}

// sasDirQuery signs a directory token for `dir` and then sends `sdd`
// as given, so a test can present a depth that does NOT match the
// directory the signature covers.
func sasDirQuery(t *testing.T, a *Account, tok *sasToken, container, dir, sdd string) string {
	t.Helper()
	if tok.version == "" {
		tok.version = "2026-04-06"
	}
	tok.resource = "d"
	sts, _ := tok.stringToSign(sasService, a.Name, ServiceBlob, container, dir)
	sig, err := Sign(a.Keys[0], sts)
	if err != nil {
		t.Fatal(err)
	}
	q := url.Values{"sv": {tok.version}, "sig": {sig}, "sr": {"d"}}
	if sdd != "" {
		q.Set("sdd", sdd)
	}
	for k, v := range map[string]string{
		"sp": tok.perms, "se": tok.expiry, "st": tok.start,
		"sip": tok.ip, "spr": tok.protocol, "si": tok.identifier,
	} {
		if v != "" {
			q.Set(k, v)
		}
	}
	return q.Encode()
}

// A token signed for d1/d2 reaches what is in it, and the sibling
// directory d1/d2x is refused.
//
// The sibling is the case that distinguishes a segment-wise boundary from
// a string prefix: "d1/d2x/sibling.txt" begins with "d1/d2", so a
// HasPrefix test without a trailing slash admits it.
func TestTheDirectoryBoundaryIsSegmentWise(t *testing.T) {
	h, a := sasDirFixture(t)
	q := sasDirQuery(t, a, &sasToken{perms: "r", expiry: sasFar}, "docs", "d1/d2", "2")

	for _, tc := range []struct {
		blob string
		want int
		note string
	}{
		{"d1/d2/inside.txt", 200, "inside the directory"},
		{"d1/d2/sub/deeper.txt", 200, "nested deeper: Microsoft grants the directory \"and any files and subdirectories within it\""},
		{"d1/d2x/sibling.txt", 403, "the SIBLING directory, which a string prefix would admit"},
		{"d1/other/elsewhere.txt", 403, "another directory at the same depth"},
	} {
		rec := sasDo(h, http.MethodGet, "/docs/"+tc.blob, q, "")
		if rec.Code != tc.want {
			t.Errorf("%s: GET %s answered %d, want %d: %s", tc.note, tc.blob, rec.Code, tc.want, rec.Body.String())
		}
	}
}

// Lying about the depth breaks the signature, in either direction.
//
// This is what makes an UNSIGNED sdd safe: it is an input to the signed
// string, so a token presented with a depth other than the one it was
// signed with reconstructs a different directory.
func TestATamperedDirectoryDepthIsRefused(t *testing.T) {
	h, a := sasDirFixture(t)

	for _, sdd := range []string{"1", "3"} {
		// Signed for d1/d2 (depth 2), presented with another depth.
		q := sasDirQuery(t, a, &sasToken{perms: "r", expiry: sasFar}, "docs", "d1/d2", sdd)
		rec := sasDo(h, http.MethodGet, "/docs/d1/d2/inside.txt", q, "")
		if rec.Code != http.StatusForbidden {
			t.Errorf("a token signed for depth 2 and presented as sdd=%s answered %d, want 403: %s",
				sdd, rec.Code, rec.Body.String())
		}
	}

	// The control: the honest depth is accepted, so the refusals above are
	// about the depth and not about the fixture.
	q := sasDirQuery(t, a, &sasToken{perms: "r", expiry: sasFar}, "docs", "d1/d2", "2")
	if rec := sasDo(h, http.MethodGet, "/docs/d1/d2/inside.txt", q, ""); rec.Code != 200 {
		t.Fatalf("the honest depth answered %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

// sdd is REQUIRED, and must be a non-negative integer. Each failure is
// refused BY NAME rather than attempted and blamed on the signature.
func TestADirectorySASNeedsAWellFormedDepth(t *testing.T) {
	h, a := sasDirFixture(t)

	// The absent case is blamed on the field's ABSENCE and not on its
	// format, which is a distinction a test has to make deliberately:
	// with the absent check removed, strconv.Atoi("") errors and the
	// FORMAT branch refuses it instead -- also 403, also naming sdd, and
	// also not a signature mismatch, so an assertion on any of those
	// three cannot tell the two apart. An absent field reported as
	// malformed sends somebody to correct a value they never wrote.
	for _, tc := range []struct{ sdd, want string }{
		{"", "carries none"},
		{"two", "not a whole number"},
		{"-1", "non-negative"},
		{"2.5", "not a whole number"},
	} {
		q := sasDirQuery(t, a, &sasToken{perms: "r", expiry: sasFar}, "docs", "d1/d2", tc.sdd)
		rec := sasDo(h, http.MethodGet, "/docs/d1/d2/inside.txt", q, "")
		if rec.Code != http.StatusForbidden {
			t.Errorf("sdd=%q answered %d, want 403: %s", tc.sdd, rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		if !strings.Contains(body, tc.want) {
			t.Errorf("sdd=%q: refusal does not mention %q: %s", tc.sdd, tc.want, body)
		}
		// It must not be reported as a signature mismatch: that sends
		// somebody to check their key for what is a malformed field.
		if strings.Contains(body, "signature did not match") {
			t.Errorf("sdd=%q was blamed on the signature: %s", tc.sdd, body)
		}
	}
}

// A path with fewer segments than the depth cannot name a directory that
// deep, and is refused by name rather than left to the signature.
func TestAPathShallowerThanTheDepthIsRefusedByName(t *testing.T) {
	h, a := sasDirFixture(t)
	q := sasDirQuery(t, a, &sasToken{perms: "r", expiry: sasFar}, "docs", "d1/d2", "2")

	rec := sasDo(h, http.MethodGet, "/docs/top.txt", q, "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a one-segment blob under sdd=2 answered %d, want 403: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"2", "top.txt"} {
		if !strings.Contains(body, want) {
			t.Errorf("refusal does not mention %q: %s", want, body)
		}
	}
	if strings.Contains(body, "signature did not match") {
		t.Errorf("a too-shallow path was blamed on the signature: %s", body)
	}
}

// The blob named exactly `d1/d2` -- the directory's own path -- is
// reachable, and that is a STATED choice rather than an accident.
//
// In ADLS a directory is a real object; Nimbus has no directories, so a
// blob of that name is an ordinary blob. Its path reconstructs to the
// signed resource, so the signature already says yes, and refusing it
// would mean refusing a request whose signature verifies for the exact
// path the holder signed for. Microsoft's `d` row says "any blob in the
// directory", which arguably excludes the directory's own marker -- so
// this is recorded as Nimbus's reading.
func TestTheDirectoryPathItselfIsReachable(t *testing.T) {
	h, a := sasDirFixture(t)
	q := sasDirQuery(t, a, &sasToken{perms: "r", expiry: sasFar}, "docs", "d1/d2", "2")

	rec := sasDo(h, http.MethodGet, "/docs/d1/d2", q, "")
	if rec.Code != 200 {
		t.Fatalf("GET the directory's own path answered %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Body.String(); got != "d1/d2" {
		t.Errorf("served %q, want the blob's own content", got)
	}
}

// A directory listing comes from the `prefix` parameter, because a
// container-level request carries no blob to reconstruct the directory
// from. Absent or too shallow is refused by name.
//
// Microsoft grants `l` at directory scope -- "the list of blobs in the
// directory" -- and documents no blob-endpoint form of a directory
// listing at all, so deriving it from `prefix` is Nimbus's choice. It is
// tamper-proof by the same mechanism as the object path: the prefix feeds
// the signed string.
func TestADirectorySASListsFromThePrefix(t *testing.T) {
	h, a := sasDirFixture(t)
	q := sasDirQuery(t, a, &sasToken{perms: "rl", expiry: sasFar}, "docs", "d1/d2", "2")

	rec := sasDo(h, http.MethodGet, "/docs", "restype=container&comp=list&prefix=d1%2Fd2%2F&"+q, "")
	if rec.Code != 200 {
		t.Fatalf("list with prefix=d1/d2/ answered %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "d1/d2/inside.txt") {
		t.Errorf("the listing does not hold the blob inside the directory: %s", body)
	}
	if strings.Contains(body, "sibling.txt") || strings.Contains(body, "top.txt") {
		t.Errorf("the listing reached outside the directory: %s", body)
	}

	// As with an absent sdd, an ABSENT prefix is blamed on its absence
	// and not on being too shallow: with the absent branch removed, an
	// empty prefix splits into no segments and the depth check refuses
	// it as "only 0 deep", which also mentions the prefix, so an
	// assertion on the word alone cannot tell the two apart.
	for _, tc := range []struct{ prefix, want, note string }{
		{"", "names no prefix", "no prefix at all"},
		{"d1%2F", "only 1 deep", "a prefix shallower than the depth"},
	} {
		target := "restype=container&comp=list&" + q
		if tc.prefix != "" {
			target = "restype=container&comp=list&prefix=" + tc.prefix + "&" + q
		}
		rec := sasDo(h, http.MethodGet, "/docs", target, "")
		if rec.Code != http.StatusForbidden {
			t.Errorf("list with %s answered %d, want 403: %s", tc.note, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("list with %s: refusal does not say %q: %s", tc.note, tc.want, rec.Body.String())
		}
	}
}

// A depth-0 token lists the whole container with no prefix at all, which
// is what keeps the absent-prefix refusal from applying to the root: the
// root IS the directory such a token names, so there is nothing for a
// prefix to say.
func TestADepthZeroDirectorySASListsWithNoPrefix(t *testing.T) {
	h, a := sasDirFixture(t)
	q := sasDirQuery(t, a, &sasToken{perms: "rl", expiry: sasFar}, "docs", "", "0")

	rec := sasDo(h, http.MethodGet, "/docs", "restype=container&comp=list&"+q, "")
	if rec.Code != 200 {
		t.Fatalf("a depth-0 list with no prefix answered %d, want 200: %s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{"top.txt", "d1/d2/inside.txt"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("the listing does not hold %q: %s", want, rec.Body.String())
		}
	}
}

// Microsoft's permission table has a Resource column saying which
// resource types each letter is available for, read 2026-12-16:
//
//	Read r, Add a, Create c, Write w, Delete d   ContainerDirectoryBlob
//	List l                                       ContainerDirectory
//	Move m, Execute e, Ownership o, Permissions p ContainerDirectoryBlob
//	Delete version x, Set Immutability Policy i  ContainerBlob
//	Permanent delete y, Tags t                   Blob
//	Find f                                       Container
//
// So a directory SAS may carry r a c w d l m e o p and NOT x y t f i. Of
// the five it may not carry, Nimbus serves the tag operations and Find
// Blobs by Tags, so those are the two a directory SAS must be refused.
func TestWhichOperationsADirectorySASCannotReach(t *testing.T) {
	h, a := sasDirFixture(t)
	// The letters are present on the token: what refuses these is the
	// RESOURCE type, not a missing permission.
	q := sasDirQuery(t, a, &sasToken{perms: "rwdltf", expiry: sasFar}, "docs", "d1/d2", "2")

	for _, tc := range []struct{ method, path, query, note string }{
		{http.MethodGet, "/docs/d1/d2/inside.txt", "comp=tags", "get blob tags (t is Blob-only)"},
		{http.MethodPut, "/docs/d1/d2/inside.txt", "comp=tags", "set blob tags (t is Blob-only)"},
		{http.MethodGet, "/docs", "restype=container&comp=blobs&where=%40container%3D%27docs%27", "find blobs by tags (f is Container-only)"},
	} {
		rec := sasDo(h, tc.method, tc.path, tc.query+"&"+q, "<Tags><TagSet/></Tags>")
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s answered %d, want 403: %s", tc.note, rec.Code, rec.Body.String())
		}
	}

	// The control: a read of the same blob with the same token works, so
	// the refusals above are about those operations and not the token.
	if rec := sasDo(h, http.MethodGet, "/docs/d1/d2/inside.txt", q, ""); rec.Code != 200 {
		t.Fatalf("a plain read with the same token answered %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

// sr=d is supported from sv 2020-02-10, and an older version is refused
// by name. Microsoft: "A service SAS supports directory scope (sr=d) when
// the authorization version (sv) is 2020-02-10 or later."
func TestADirectorySASNeedsVersion20200210(t *testing.T) {
	h, a := sasDirFixture(t)
	q := sasDirQuery(t, a, &sasToken{perms: "r", expiry: sasFar, version: "2018-11-09"}, "docs", "d1/d2", "2")

	rec := sasDo(h, http.MethodGet, "/docs/d1/d2/inside.txt", q, "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("sr=d at sv=2018-11-09 answered %d, want 403: %s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{"2020-02-10", "2018-11-09"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("refusal does not mention %q: %s", want, rec.Body.String())
		}
	}
}

// A depth of zero is the container root, and is legal: Microsoft's own
// example gives the root directory a depth of 0. The canonical resource
// is then the container itself, which makes such a token identical to an
// sr=c container SAS.
//
// Note that `az` never produces one: measured 2026-12-16, an empty
// directory name gives sdd=1 over a resource with a TRAILING SLASH
// (`docs/`), and `/` gives `docs//`. Both are malformed by Microsoft's
// own depth rule, so az's root token cannot work against real Azure
// either. That is az's bug, recorded rather than worked around.
func TestADirectoryDepthOfZeroIsTheContainer(t *testing.T) {
	h, a := sasDirFixture(t)
	q := sasDirQuery(t, a, &sasToken{perms: "r", expiry: sasFar}, "docs", "", "0")

	if rec := sasDo(h, http.MethodGet, "/docs/top.txt", q, ""); rec.Code != 200 {
		t.Errorf("a depth-0 token reading a top-level blob answered %d, want 200: %s", rec.Code, rec.Body.String())
	}
	// Everything in the container is under the root, nested blobs included.
	if rec := sasDo(h, http.MethodGet, "/docs/d1/d2/inside.txt", q, ""); rec.Code != 200 {
		t.Errorf("a depth-0 token reading a nested blob answered %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

// A directory SAS cannot reach a service-level operation, as a container
// SAS cannot.
//
// The token here is at depth ZERO deliberately, and that is the whole
// test. At any other depth the account-level path (`/`) carries no
// segments, so the depth check refuses it first and the refusal says
// nothing about the service -- which means a deeper token cannot tell a
// working guard from a missing one. At depth 0 the directory resolves to
// the container root with nothing to refuse it, and `l` is present, so
// only this guard stands between the token and a listing of every
// container in the account. Measured by injection: with sdd=2 the test
// passed with the guard removed.
func TestADirectorySASCannotReachTheService(t *testing.T) {
	h, a := sasDirFixture(t)
	q := sasDirQuery(t, a, &sasToken{perms: "rl", expiry: sasFar}, "docs", "", "0")

	rec := sasDo(h, http.MethodGet, "/", "comp=list&"+q, "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("list containers with a directory SAS answered %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "account-level") {
		t.Errorf("refusal does not say the operation is account-level: %s", rec.Body.String())
	}
	// The control: the same token reads inside the container, so what was
	// refused above is the service level and not the token.
	if rec := sasDo(h, http.MethodGet, "/docs/top.txt", q, ""); rec.Code != 200 {
		t.Fatalf("the same depth-0 token reading a blob answered %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

// A USER DELEGATION directory SAS signs the directory too.
//
// The delegation layout carries `sr` among its 28 fields, so sr=d is
// expressible there, and the resource is composed the same way -- which
// is why both string-to-sign functions had to learn it. Nothing was
// measured about a real client minting one (no client here does), so what
// this pins is that the two composers agree: a delegated directory token
// verifies against the directory and not against the container.
func TestAUserDelegationDirectorySASSignsTheDirectory(t *testing.T) {
	value := base64.StdEncoding.EncodeToString([]byte("a-delegation-key-value-32-bytes!"))
	tok := &sasToken{
		perms: "r", expiry: sasFar, version: "2026-04-06", resource: "d", dirDepth: "2",
		keyObjectID: udOID, keyTenantID: "00000000-0000-0000-0000-000000000001",
		keyStart: "2026-01-01T00:00:00Z", keyExpiry: sasFar, keyService: "b", keyVersion: "2026-04-06",
	}
	sts := tok.userDelegationStringToSign("stnimbus", "docs", "d1/d2")
	sig, err := Sign(value, sts)
	if err != nil {
		t.Fatal(err)
	}
	tok.sig = sig

	if ref := tok.verifyWithKey(value, "stnimbus", "docs", "d1/d2"); ref != nil {
		t.Errorf("a delegated directory token did not verify against its directory: %s", ref)
	}
	// And it is the DIRECTORY that is signed, not the container: a
	// composer that ignored sr=d would build this string instead.
	if tok.verifyWithKey(value, "stnimbus", "docs", "") == nil {
		t.Error("the token verified against the container, so the directory is not in the signed resource")
	}
}
