package storage

import (
	"net/http"
	"strconv"
	"strings"
)

// The DIRECTORY service SAS, sr=d.
//
// Measured on 2026-12-16, before anything here was written, and it is
// smaller than it was billed as. `sr=d` had been carried in the roadmap
// for several milestones as an ADLS Gen2 / hierarchical-namespace
// feature; it is not one. Microsoft's `sr` table says nothing about a
// hierarchical namespace in the `d` row -- the only HNS mentions on
// create-service-sas are the `e`, `o` and `p` permission letters -- and a
// real token from `az storage fs directory generate-sas` verifies against
// the ORDINARY blob string-to-sign, reproduced offline from the account
// key, with the canonical resource
//
//	/blob/{account}/{container}/{dirpath}
//
// carrying no trailing slash, and `sdd` NOT among the signed fields. So
// it is a prefix-scoped container SAS.
//
// Which makes the design turn on one observation: `sdd` is unsigned, and
// it does not need to be trusted, because it is an INPUT to the signed
// string. The directory is reconstructed as the first `sdd` segments of
// the path the request addresses, so a client that presents any other
// depth builds a different canonical resource and fails the signature.
// Measured against the real token:
//
//	inside   d1/d2/inside.txt     sdd=2 -> docs/d1/d2        VERIFIES
//	sibling  d1/d2x/sibling.txt   sdd=2 -> docs/d1/d2x       mismatch
//	nested   d1/d2/sub/deeper.txt sdd=2 -> docs/d1/d2        VERIFIES
//	tampered d1/d2/inside.txt     sdd=1 -> docs/d1           mismatch
//	tampered d1/d2/inside.txt     sdd=3 -> docs/d1/d2/inside.txt mismatch
//
// So there is no prefix matching anywhere in this file, and the boundary
// between `d1/d2` and a sibling `d1/d2x` is structural rather than a
// trailing-slash convention -- which is the trap a `strings.HasPrefix`
// implementation walks into, since "d1/d2x/sibling.txt" does begin with
// "d1/d2".
//
// Nimbus has no directories, so "directory" is a name-prefix convention
// over a flat key space. That is the one place this diverges from ADLS,
// where a directory is a real object.

// checkDirectoryShape judges an sr=d token's own fields, before anything
// is derived from the request.
//
// Microsoft, verbatim (read 2026-12-16): "A service SAS supports
// directory scope (sr=d) when the authorization version (sv) is
// 2020-02-10 or later", and "you must also specify the
// signedDirectoryDepth (sdd) field ... The value of the sdd field must be
// a non-negative integer."
//
// Each failure is refused BY NAME rather than attempted and reported as a
// signature mismatch: a malformed depth would otherwise send somebody to
// check their account key for what is a bad field.
func (t *sasToken) checkDirectoryShape() *accessRefusal {
	if t.version < sasVerDirectory {
		return authFailed("SAS signed resource sr=\"d\" (one directory) is supported from service " +
			"version " + sasVerDirectory + ", and this token carries sv=" + strconv.Quote(t.version) + ".")
	}
	if t.dirDepth == "" {
		return authFailed("SAS signed resource sr=\"d\" (one directory) requires the signed " +
			"directory depth (sdd), which says how many path segments the signed directory has. " +
			"This token carries none, so the directory it covers cannot be worked out.")
	}
	n, err := strconv.Atoi(t.dirDepth)
	if err != nil {
		return authFailed("SAS signed directory depth sdd=" + strconv.Quote(t.dirDepth) +
			" is not a whole number. Microsoft: \"The value of the sdd field must be a " +
			"non-negative integer.\"")
	}
	if n < 0 {
		return authFailed("SAS signed directory depth sdd=" + strconv.Quote(t.dirDepth) +
			" is negative. Microsoft: \"The value of the sdd field must be a non-negative integer.\"")
	}
	return nil
}

// depth is sdd as a number. Only called once checkDirectoryShape has
// accepted the token, so the parse cannot fail.
func (t *sasToken) depth() int {
	n, _ := strconv.Atoi(t.dirDepth)
	return n
}

// directoryOf works out which directory an sr=d token is being presented
// for, which is what the signature is computed over.
//
// At OBJECT level that is the first sdd segments of the blob's own name.
// At CONTAINER level -- a listing -- the request carries no blob at all,
// so it comes from the `prefix` parameter instead. Microsoft grants `l`
// at directory scope ("the list of blobs in the directory") and documents
// no blob-endpoint form of a directory listing, so reading the directory
// off `prefix` is NIMBUS'S CHOICE. It is tamper-proof by the same
// mechanism as the object path: the prefix feeds the signed string, so a
// client that asks for a different one fails the signature.
//
// An empty string with ok=true is the container root, which a depth of 0
// legitimately names.
func directoryOf(r *http.Request, t *sasToken, blob string, level byte) (dir string, ok bool, why string) {
	n := t.depth()
	if level == 'c' {
		prefix := r.URL.Query().Get("prefix")
		if prefix == "" && n > 0 {
			return "", false, "This SAS is scoped to a directory " + strconv.Itoa(n) +
				" deep (sdd=" + t.dirDepth + "), and the listing names no prefix, so there is " +
				"nothing to say which directory is being listed. A directory SAS must list with " +
				"a prefix naming its own directory."
		}
		segs := pathSegments(prefix)
		if len(segs) < n {
			return "", false, "This SAS is scoped to a directory " + strconv.Itoa(n) +
				" deep (sdd=" + t.dirDepth + "), and the listing prefix " + strconv.Quote(prefix) +
				" is only " + strconv.Itoa(len(segs)) + " deep, so it cannot name that directory."
		}
		return strings.Join(segs[:n], "/"), true, ""
	}
	segs := pathSegments(blob)
	if len(segs) < n {
		return "", false, "This SAS is scoped to a directory " + strconv.Itoa(n) +
			" deep (sdd=" + t.dirDepth + "), and " + strconv.Quote(blob) + " is only " +
			strconv.Itoa(len(segs)) + " segment(s) deep, so it is not inside any directory that deep."
	}
	return strings.Join(segs[:n], "/"), true, ""
}

// pathSegments splits a blob name or a listing prefix into its segments,
// dropping the empty one a trailing slash leaves behind. A prefix is
// normally written with one ("d1/d2/"), and a blob name never is.
func pathSegments(p string) []string {
	if p == "" {
		return nil
	}
	segs := strings.Split(p, "/")
	if len(segs) > 0 && segs[len(segs)-1] == "" {
		segs = segs[:len(segs)-1]
	}
	return segs
}

// directoryCanReach reports whether a directory SAS may perform this
// operation at all, which is a question about the RESOURCE TYPE rather
// than about the permission letter the token carries.
//
// Microsoft's permission table has a Resource column for exactly this
// (read 2026-12-16):
//
//	Read r, Add a, Create c, Write w, Delete d    ContainerDirectoryBlob
//	List l                                        ContainerDirectory
//	Move m, Execute e, Ownership o, Permissions p ContainerDirectoryBlob
//	Delete version x, Set Immutability Policy i   ContainerBlob
//	Permanent delete y, Tags t                    Blob
//	Find f                                        Container
//
// So a directory SAS may carry r a c w d l m e o p and NOT x y t f i. Of
// the five it may not carry, Nimbus serves the tag operations (t) and
// Find Blobs by Tags (f); the other three name no operation Nimbus
// serves. Judged by the operation's letters rather than by a per-resource
// letter gate, because the token's `sp` is not where the fault is -- a
// token may legitimately carry `t` for use elsewhere, and what cannot
// happen is the OPERATION at this scope.
func directoryCanReach(op sasOp) (ok bool, letter string) {
	for _, l := range op.perms {
		switch l {
		case 't':
			return false, "t (tags)"
		case 'f':
			return false, "f (find)"
		}
	}
	if op.also == 't' {
		return false, "t (tags)"
	}
	return true, ""
}
