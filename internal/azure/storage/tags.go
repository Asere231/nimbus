package storage

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// Blob tags, and the one conditional header Nimbus refuses by name.
//
// Measured on 2026-12-15 with azure-storage-blob 12.31.1, which is what
// `az storage blob tag` is built on (az itself could not be used: the
// storage-blob-preview extension alters those commands and sends nothing
// against this data plane). Set Blob Tags answered 400 INVALID_URI
// "Unsupported blob operation", and Get Blob Tags raised a
// DeserializationError inside the SDK -- an unhandled client exception,
// which is worse than a refusal because a caller cannot recognise it.
//
// From Microsoft's Set Blob Tags and Get Blob Tags pages, read
// 2026-12-15: PUT .../blob?comp=tags answers 204 (No Content) and GET
// answers 200 (OK); the body is a <Tags> document; the set "may contain
// no more than 10 tags"; keys are "from 1 to 128 characters" and values
// "from 0 to 256 characters"; the allowed characters are letters, digits,
// a space, and + - . / : = _; "If a request provides invalid tags, Blob
// Storage returns status code 400 (Bad Request)"; the operation
// "overwrites all existing tags on the blob", and "To remove all tags
// from a blob, send a Set Blob Tags request with an empty <TagSet>"; and
// it "doesn't update the ETag or last modified time of the blob".

// tagsDoc is the request and response body of Set and Get Blob Tags.
type tagsDoc struct {
	XMLName xml.Name `xml:"Tags"`
	TagSet  struct {
		Tag []blobTag `xml:"Tag"`
	} `xml:"TagSet"`
}

type blobTag struct {
	Key   string `xml:"Key"`
	Value string `xml:"Value"`
}

// maxBlobTags and the key and value lengths are Microsoft's.
const (
	maxBlobTags     = 10
	maxTagKeyLen    = 128
	maxTagValueLen  = 256
	tagCountHeader  = "x-ms-tag-count"
	tagsHeader      = "x-ms-tags"
	ifTagsHeader    = "x-ms-if-tags"
	srcIfTagsHeader = "x-ms-source-if-tags"
)

// tagCharOK reports whether a character may appear in a tag key or value.
// Microsoft's list: "Lowercase and uppercase letters (a-z, A-Z)", "Digits
// (0-9)", "A space ( )", and "Plus (+), minus (-), period (.), slash (/),
// colon (:), equals (=), and underscore (_)".
func tagCharOK(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return true
	}
	return strings.ContainsRune(" +-./:=_", r)
}

// parseTags reads a <Tags> document and checks it against the documented
// limits. The error text names the limit, because that is the whole of
// the diagnosis for somebody whose tag was refused.
func parseTags(body []byte) (map[string]string, error) {
	var doc tagsDoc
	if err := xml.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("%w: %v", errTagsNotXML, err)
	}
	tags := make(map[string]string, len(doc.TagSet.Tag))
	for _, tg := range doc.TagSet.Tag {
		if _, dup := tags[tg.Key]; dup {
			return nil, fmt.Errorf("the tag key %q appears more than once", tg.Key)
		}
		tags[tg.Key] = tg.Value
	}
	if err := checkTags(tags); err != nil {
		return nil, err
	}
	return tags, nil
}

// checkTags holds a tag set to Microsoft's documented limits. Shared by
// the XML body and Copy Blob's query-string-encoded x-ms-tags, because a
// tag a copy could set but Set Blob Tags would refuse is the same tag a
// real account would have refused -- works-locally-fails-in-production,
// the one direction this emulator must not fail in.
//
// The keys are sorted before they are judged, so a set with more than one
// fault is always blamed on the same one: a map's own order would name a
// different tag on every call and make the refusal look nondeterministic.
func checkTags(tags map[string]string) error {
	if len(tags) > maxBlobTags {
		return fmt.Errorf("a tag set may contain no more than %d tags; this one has %d",
			maxBlobTags, len(tags))
	}
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := tags[k]
		if len(k) < 1 || len(k) > maxTagKeyLen {
			return fmt.Errorf("a tag key must be from 1 to %d characters; %q is %d",
				maxTagKeyLen, k, len(k))
		}
		if len(v) > maxTagValueLen {
			return fmt.Errorf("a tag value must be from 0 to %d characters; the value of %q is %d",
				maxTagValueLen, k, len(v))
		}
		for _, r := range k {
			if !tagCharOK(r) {
				return fmt.Errorf("the tag key %q contains the character %q, which a tag may not hold", k, r)
			}
		}
		for _, r := range v {
			if !tagCharOK(r) {
				return fmt.Errorf("the value of tag %q contains the character %q, which a tag may not hold", k, r)
			}
		}
	}
	return nil
}

// errTagsNotXML marks a body that will not parse at all, which is a
// different fault from a well-formed document holding an unacceptable tag
// -- and they get different error codes, so the two have to be told apart
// rather than both being called an XML problem.
var errTagsNotXML = errors.New("the request body is not a well-formed <Tags> XML document")

// tagsXML serialises a blob's tags. The keys are sorted so two reads of
// one blob answer identically -- Microsoft says "The ordering of tags is
// not guaranteed in the response", so any order is faithful, and a map's
// own order would reshuffle on every read.
func tagsXML(tags map[string]string) []byte {
	out, _ := xml.Marshal(tagsDocOf(tags))
	return append([]byte(xml.Header), out...)
}

func tagsDocOf(tags map[string]string) (doc tagsDoc) {
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		doc.TagSet.Tag = append(doc.TagSet.Tag, blobTag{Key: k, Value: tags[k]})
	}
	return doc
}

// getBlobTags answers GET .../blob?comp=tags with 200 and a <Tags>
// document, which is empty when the blob carries none -- not a 404, and
// above all not something the SDK cannot deserialise.
func (h *Handler) getBlobTags(w http.ResponseWriter, b *Blob) string {
	setCommonHeaders(w)
	w.Header().Set("Content-Type", "application/xml")
	body := tagsXML(b.Tags)
	w.Header().Set("Content-Length", fmt.Sprint(len(body)))
	w.WriteHeader(200)
	_, _ = w.Write(body)
	return ""
}

// setBlobTags answers PUT .../blob?comp=tags with 204.
//
// It deliberately does NOT touch the ETag or Modified: Microsoft says the
// operation "doesn't update the ETag or last modified time of the blob",
// and a client comparing either between reads would otherwise see the blob
// change when only its tags did -- the Content-MD5 rule, in a new place.
func (h *Handler) setBlobTags(w http.ResponseWriter, r *http.Request, a *Account, c *Container, b *Blob) string {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		WriteError(w, 400, "InvalidInput", "the request body could not be read: "+err.Error())
		return "set blob tags: " + err.Error()
	}
	tags, err := parseTags(body)
	if err != nil {
		// Two different faults, two codes, both from
		// azure-storage-blob's own StorageErrorCode list -- Microsoft's
		// Set Blob Tags page gives only "status code 400 (Bad Request)"
		// for an invalid tag set and names no code, so the choice is
		// Nimbus's. A body that will not PARSE is InvalidXmlDocument; a
		// well-formed document whose tags break the documented limits is
		// InvalidInput, because calling that an XML problem sends a
		// person looking at their serialiser rather than at their tag.
		code := "InvalidInput"
		if errors.Is(err, errTagsNotXML) {
			code = "InvalidXmlDocument"
		}
		WriteError(w, 400, code, err.Error())
		return "set blob tags: " + err.Error()
	}
	if len(tags) == 0 {
		tags = nil
	}
	// NOT through PutBlob, which stamps a fresh ETag and Last-Modified on
	// every write: Microsoft says this operation "doesn't update the ETag
	// or last modified time of the blob". setTags is the lock rather than
	// the assignment -- the caller holds the stored *Blob, and a listing
	// walking the blobs concurrently must not read the map as it is
	// replaced. Same shape as setTier next door.
	c.setTags(b, tags)
	h.changed(a.Name, c.Name, "update")
	h.persist(a)
	setCommonHeaders(w)
	w.WriteHeader(204)
	return ""
}

// The x-ms-if-tags and x-ms-source-if-tags conditional headers.
//
// Microsoft, on the conditional-headers page (read 2026-12-15): "Specify
// this header to perform the operation only if the predicate evaluates to
// `true` against the blob's tags", and "If the `x-ms-if-tags` or
// `x-ms-source-if-tags` conditional header is present in a request and the
// `TagsPredicate` evaluates to `false`, the Blob service returns error
// code 412 (Precondition Failed) for the operation." An invalid expression
// is 400.
//
// Measured BEFORE any of this existed, on 2026-12-15 with the real SDK: an
// upload, a download and a get-properties each carrying a predicate that
// could not possibly hold -- the blob had no tags at all -- every one
// SUCCEEDED. The header was read by nothing. That is the FilterExpression
// trap on a condition: the client said "only if the tags match", Nimbus
// read and wrote regardless, and nothing anywhere failed.
//
// Microsoft names NO error code for either status, on any page, so both
// are Nimbus's choices. 412 is ConditionNotMet, which is what every other
// conditional header here already answers -- consistency with Nimbus's own
// vocabulary rather than an invention. 400 is InvalidHeaderValue, because
// the fault is in a header's value; the `where` parameter of Find Blobs by
// Tags answers InvalidQueryParameterValue for the same fault in a query
// parameter, which is the same split as InvalidXmlDocument against
// InvalidInput on Set Blob Tags: a person sent to look at the wrong thing
// loses the afternoon.

// parseIfTags reads a tag predicate out of one header. ok is false when it
// wrote a 400; pred is nil when the header is absent, which is NOT a
// failure -- an absent condition is no condition.
func parseIfTags(w http.ResponseWriter, r *http.Request, header string) (pred *tagPredicate, ok bool) {
	raw := r.Header.Get(header)
	if raw == "" {
		return nil, true
	}
	p, err := parseTagPredicate(raw, tagDialectHeader)
	if err != nil {
		WriteError(w, 400, "InvalidHeaderValue", header+" is not a valid TagsPredicate: "+err.Error())
		return nil, false
	}
	return p, true
}

// checkIfTags decides x-ms-if-tags against one blob's tags. A nil blob is
// judged as a blob with no tags, which makes every comparison false: that
// is the same rule conditionsHold already applies to If-Match against an
// absent blob, and the callers decide whether an absent blob is judged at
// all or answers its own 404 first.
func checkIfTags(w http.ResponseWriter, r *http.Request, b *Blob) bool {
	p, ok := parseIfTags(w, r, ifTagsHeader)
	if !ok {
		return false
	}
	if p == nil {
		return true
	}
	var tags map[string]string
	if b != nil {
		tags = b.Tags
	}
	if p.matches(tags, "") {
		return true
	}
	WriteError(w, 412, "ConditionNotMet",
		"The condition specified using "+ifTagsHeader+" was not met.")
	return false
}

// checkSourceIfTags is the same for a copy's SOURCE blob, which is a
// second predicate against a second blob -- so a copy may be refused by
// either, and the refusal has to say which.
func checkSourceIfTags(w http.ResponseWriter, r *http.Request, src *Blob) bool {
	p, ok := parseIfTags(w, r, srcIfTagsHeader)
	if !ok {
		return false
	}
	if p == nil {
		return true
	}
	var tags map[string]string
	if src != nil {
		tags = src.Tags
	}
	if p.matches(tags, "") {
		return true
	}
	WriteError(w, 412, "ConditionNotMet",
		"The condition specified using "+srcIfTagsHeader+" was not met.")
	return false
}

// parseQueryTags reads the query-string-encoded form the x-ms-tags header
// carries: `key1=value1&key2=value2`, percent-encoded. Every page that lists
// the header says the keys and values "must conform to the naming and length
// requirements as specified in Set Blob Tags", so the XML body's limits apply
// -- otherwise a client could put a tag through an upload that Set Blob Tags
// would refuse.
//
// The one limit NOT enforced is the header's own SIZE, and that is because
// Microsoft's pages disagree about it by a factor of eight: read 2026-12-16,
// Put Blob says "up to 2kb of tags", Put Block List and Put Blob From URL say
// "up to 2 KiB", and Copy Blob and Copy Blob From URL both say "up to 2
// kilobits" -- 256 bytes, which contradicts the other three. Ten tags at the
// documented maxima come to 3840 bytes, so a set can pass the per-tag limits
// and exceed every reading of the size one. Guessing which number is real
// risks refusing a set real Azure accepts, which is the works-locally-fails-
// in-production direction inverted and the one this emulator must not invent;
// accepting slightly too much is the harmless side.
func parseQueryTags(raw string) (map[string]string, error) {
	vals, err := url.ParseQuery(raw)
	if err != nil {
		return nil, fmt.Errorf("%q is not a query-string-encoded tag set: %v", raw, err)
	}
	tags := make(map[string]string, len(vals))
	for k, v := range vals {
		if len(v) > 1 {
			return nil, fmt.Errorf("the tag key %q appears more than once", k)
		}
		tags[k] = v[0]
	}
	if err := checkTags(tags); err != nil {
		return nil, err
	}
	if len(tags) == 0 {
		return nil, nil
	}
	return tags, nil
}

// setTags stores a tag set under the container's lock, touching nothing
// else.
func (c *Container) setTags(b *Blob, tags map[string]string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b.Tags = tags
}

// requestTags reads the x-ms-tags header a WRITE may carry, refusing a set
// Set Blob Tags itself would refuse. Returns (nil, true) when the header is
// absent, so a caller can tell "no tags asked for" from "these tags".
//
// One helper rather than three copies because the three operations that
// accept the header here -- Put Blob, Put Block List and Copy Blob -- must
// agree about what a tag may be: a set one of them took and another refused
// would be a tag whose legality depended on how the blob was written.
//
// Every caller must ask BEFORE it writes. A 400 beside a stored blob is the
// worst of both answers: the client is told its tags were refused and the
// untagged bytes are live anyway.
func requestTags(w http.ResponseWriter, r *http.Request) (map[string]string, bool) {
	raw := r.Header.Get(tagsHeader)
	if raw == "" {
		return nil, true
	}
	tags, err := parseQueryTags(raw)
	if err != nil {
		WriteError(w, 400, "InvalidHeaderValue", tagsHeader+": "+err.Error())
		return nil, false
	}
	return tags, true
}
