package storage

import (
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// Page blobs and append blobs: the two blob types that are not a file.
//
// A BLOCK blob is a file -- you put bytes and get them back. The other
// two are not, and the difference is the whole reason they exist:
//
//   - A **page blob** is a fixed-size sparse array of 512-byte pages,
//     created EMPTY at a declared length and written in place by range.
//     It is what an Azure managed disk is, which is why the length comes
//     first and the bytes later.
//   - An **append blob** can only be appended to. Each append is one
//     block, the response says at what offset it landed, and a client
//     can make the write conditional on that offset -- which is how two
//     writers to one log avoid interleaving.
//
// # Why the written ranges are TRACKED and not derived
//
// `Get Page Ranges` reports which pages have been written. The tempting
// implementation is to scan the content for non-zero bytes, and it is
// wrong: a client may legitimately write a page of zeros, and deriving
// the ranges from the content would report that page as never written.
// The difference is observable -- a backup tool reads the page list to
// decide what to copy, so a page of real zeros would be skipped and the
// restored disk would differ from the original. So writes record their
// own ranges.
//
// # What is NOT modelled
//
// No incremental copy (snapshots, and the prevsnapshot diff, are in snapshot.go);
// no page-blob tiers; and the sequence number is reported and never
// used in a condition, because `x-ms-if-sequence-number-*` is a lease-
// adjacent mechanism nothing here exercises. Each is refused or reported
// rather than silently ignored.

// pageSize is Azure's own page alignment. Every page-blob length and
// every written range must be a multiple of it.
const pageSize = 512

// pageRange is one written span, inclusive at both ends as Azure
// reports it.
type pageRange struct {
	Start int64 `xml:"Start"`
	End   int64 `xml:"End"`
}

// --- creating the two types ---------------------------------------------

// putPageBlob creates an EMPTY page blob of the declared length.
//
// No body: `x-ms-blob-content-length` is the size, and the content is
// zeros until something writes a page. A body IS refused rather than
// stored, because a client sending one has misunderstood the type and
// silently dropping it would leave them hunting for bytes that never
// arrived.
func (h *Handler) putPageBlob(w http.ResponseWriter, r *http.Request, a *Account, c *Container, name string) string {
	length, ok := pageBlobLength(w, r)
	if !ok {
		return "page blob: bad content length"
	}
	if n, _ := io.Copy(io.Discard, r.Body); n > 0 {
		WriteError(w, 400, "InvalidOperation",
			"Create Page Blob takes no body; write pages with PUT ...?comp=page.")
		return "page blob: body on create"
	}
	if !typeHolds(w, c, name, "PageBlob") {
		return "page blob: blob type"
	}
	b := &Blob{
		Name: name, BlobType: "PageBlob",
		Content:  make([]byte, length),
		Metadata: metadataFrom(r.Header),
	}
	applyBlobHeaders(b, r.Header)
	b.SequenceNumber = sequenceNumberFrom(r.Header)
	c.PutBlob(b)
	h.changed(a.Name, c.Name, "update")
	h.persist(a)
	// Put Blob creates a page or append blob too, and is the operation
	// Microsoft names; the writes that follow it raise nothing.
	h.blobEvent("BlobCreated", "PutBlob", a, c, b)
	writeBlobWriteResponse(w, b, 201)
	return ""
}

// putAppendBlob creates an EMPTY append blob. No body, same reasoning.
func (h *Handler) putAppendBlob(w http.ResponseWriter, r *http.Request, a *Account, c *Container, name string) string {
	if n, _ := io.Copy(io.Discard, r.Body); n > 0 {
		WriteError(w, 400, "InvalidOperation",
			"Create Append Blob takes no body; append with PUT ...?comp=appendblock.")
		return "append blob: body on create"
	}
	if !typeHolds(w, c, name, "AppendBlob") {
		return "append blob: blob type"
	}
	b := &Blob{
		Name: name, BlobType: "AppendBlob",
		Content:  []byte{},
		Metadata: metadataFrom(r.Header),
	}
	applyBlobHeaders(b, r.Header)
	c.PutBlob(b)
	h.changed(a.Name, c.Name, "update")
	h.persist(a)
	// As for a page blob: the create is the event, the appends are not.
	h.blobEvent("BlobCreated", "PutBlob", a, c, b)
	writeBlobWriteResponse(w, b, 201)
	return ""
}

// pageBlobLength reads and validates `x-ms-blob-content-length`.
func pageBlobLength(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.Header.Get("x-ms-blob-content-length")
	if raw == "" {
		WriteError(w, 400, "MissingRequiredHeader",
			"x-ms-blob-content-length is required when creating a page blob.")
		return 0, false
	}
	length, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || length < 0 {
		WriteError(w, 400, "InvalidHeaderValue",
			"x-ms-blob-content-length "+raw+" is not a length.")
		return 0, false
	}
	// 512-aligned, as Azure requires. Rounding up instead would give a
	// blob a size its own client did not ask for, and every later range
	// check would be measured against the wrong length.
	if length%pageSize != 0 {
		WriteError(w, 400, "InvalidHeaderValue",
			fmt.Sprintf("x-ms-blob-content-length %d is not a multiple of %d.", length, pageSize))
		return 0, false
	}
	return length, true
}

func sequenceNumberFrom(hdr http.Header) int64 {
	n, err := strconv.ParseInt(hdr.Get("x-ms-blob-sequence-number"), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// --- writing pages ------------------------------------------------------

// putPage handles `PUT ...?comp=page`, both `update` and `clear`.
func (h *Handler) putPage(w http.ResponseWriter, r *http.Request, a *Account, c *Container, name string) string {
	b := c.Blob(name)
	if b == nil {
		notFoundBlob(w)
		return ""
	}
	if b.BlobType != "PageBlob" {
		WriteError(w, 409, "InvalidBlobType",
			"The blob type is invalid for this operation: "+b.BlobType+" is not a page blob.")
		return "put page: wrong blob type"
	}
	// The sequence-number conditions, which were ignored until
	// 2026-12-15 (conditions.go). After the blob-type check, because the
	// counter only exists on a page blob, and before anything is written.
	if !sequenceConditionsHold(w, r, b) {
		return "put page: sequence number condition not met"
	}

	start, end, ok := pageRangeOf(w, r, int64(len(b.Content)))
	if !ok {
		return "put page: bad range"
	}

	switch strings.ToLower(r.Header.Get("x-ms-page-write")) {
	case "update", "":
		body, err := io.ReadAll(r.Body)
		if err != nil {
			WriteError(w, 400, "InvalidInput", "The request body could not be read.")
			return ""
		}
		want := end - start + 1
		// The body has to match the range EXACTLY. Azure refuses a
		// mismatch, and padding or truncating would write bytes at
		// offsets the client did not name -- silent corruption inside a
		// sparse blob, which is the hardest place to notice it.
		if int64(len(body)) != want {
			WriteError(w, 400, "InvalidHeaderValue",
				fmt.Sprintf("the range covers %d bytes and the body carries %d.", want, len(body)))
			return "put page: length mismatch"
		}
		copy(b.Content[start:end+1], body)
		b.recordPages(start, end)

	case "clear":
		if n, _ := io.Copy(io.Discard, r.Body); n > 0 {
			WriteError(w, 400, "InvalidOperation", "a clear takes no body.")
			return "put page: body on clear"
		}
		for i := start; i <= end; i++ {
			b.Content[i] = 0
		}
		// A CLEAR un-records the range, which is the one thing that
		// makes the page list more than a write log: clearing a page
		// returns it to sparse, so a backup reading the list skips it
		// again. Zeroing the bytes without this would report the page as
		// written for ever.
		b.clearPages(start, end)

	default:
		WriteError(w, 400, "InvalidHeaderValue",
			"x-ms-page-write must be update or clear; got "+r.Header.Get("x-ms-page-write")+".")
		return "put page: bad write mode"
	}

	c.PutBlob(b)
	h.changed(a.Name, c.Name, "update")
	h.persist(a)
	setCommonHeaders(w)
	w.Header().Set("ETag", b.ETag)
	w.Header().Set("Last-Modified", httpTime(b.Modified))
	w.Header().Set("x-ms-blob-sequence-number", strconv.FormatInt(b.SequenceNumber, 10))
	w.WriteHeader(201)
	return ""
}

// pageRangeOf reads the `Range` (or `x-ms-range`) header a page write
// must carry, and checks the alignment and the bounds.
func pageRangeOf(w http.ResponseWriter, r *http.Request, size int64) (int64, int64, bool) {
	raw := r.Header.Get("x-ms-range")
	if raw == "" {
		raw = r.Header.Get("Range")
	}
	if raw == "" {
		WriteError(w, 400, "MissingRequiredHeader", "a page write must carry a Range header.")
		return 0, 0, false
	}
	spec := strings.TrimPrefix(strings.TrimSpace(raw), "bytes=")
	first, last, found := strings.Cut(spec, "-")
	if !found {
		WriteError(w, 400, "InvalidHeaderValue", "the range "+raw+" is not bytes=start-end.")
		return 0, 0, false
	}
	start, err1 := strconv.ParseInt(strings.TrimSpace(first), 10, 64)
	end, err2 := strconv.ParseInt(strings.TrimSpace(last), 10, 64)
	// A page write's range must name BOTH ends. An open-ended
	// `bytes=512-` is legal when READING and meaningless here: the
	// server would have to guess how much the client meant to write.
	if err1 != nil || err2 != nil || start < 0 || end < start {
		WriteError(w, 400, "InvalidHeaderValue",
			"a page write needs an explicit bytes=start-end; got "+raw+".")
		return 0, 0, false
	}
	// Aligned to the page grid at both ends: the start on a boundary and
	// the end one byte before the next.
	if start%pageSize != 0 || (end+1)%pageSize != 0 {
		WriteError(w, 400, "InvalidHeaderValue",
			fmt.Sprintf("the range %d-%d is not aligned to %d-byte pages.", start, end, pageSize))
		return 0, 0, false
	}
	if end >= size {
		// Past the end is refused rather than grown. A page blob's size
		// is declared and changed only by a resize, so writing past it
		// is a client error -- unlike a READ, which is clamped because a
		// reader legitimately over-asks on the last chunk.
		WriteError(w, 416, "InvalidRange",
			fmt.Sprintf("the range %d-%d is outside the blob's %d bytes.", start, end, size))
		return 0, 0, false
	}
	return start, end, true
}

// --- reading the page list ----------------------------------------------

// getPageRanges answers `GET ...?comp=pagelist`. b may be a snapshot, in
// which case the list is the one it had when it was taken.
//
// With `prevsnapshot`, it answers the DIFF a backup tool asks for instead:
// the pages changed since that snapshot, and the pages cleared since, as
// <PageRange> and <ClearRange>. This was refused by name until snapshots
// existed, because the alternative -- the full list -- would have told a
// backup that every page had changed.
func (h *Handler) getPageRanges(w http.ResponseWriter, r *http.Request, c *Container, b *Blob) string {
	if b.BlobType != "PageBlob" {
		WriteError(w, 409, "InvalidBlobType",
			"Get Page Ranges is for page blobs; "+b.Name+" is a "+b.BlobType+".")
		return "page list: wrong blob type"
	}

	ranges, cleared := b.PageRanges(), []pageRange(nil)
	if raw := r.URL.Query().Get("prevsnapshot"); raw != "" {
		at, ok := parseSnapshotTime(raw)
		if !ok {
			WriteError(w, 400, "InvalidQueryParameterValue",
				"prevsnapshot must be a snapshot timestamp; got "+raw+".")
			return "page list: unreadable prevsnapshot"
		}
		prev := c.SnapshotOf(b.Name, at)
		if prev == nil {
			// Both the code and the status are Nimbus's choice: the code
			// is the SDK's StorageErrorCode for it; the 409 is not
			// documented by Microsoft.
			WriteError(w, http.StatusConflict, "PreviousSnapshotNotFound",
				"The prevsnapshot "+raw+" is not a snapshot of "+b.Name+".")
			return "page list: prevsnapshot not found"
		}
		if b.Snapshot != "" && prev.snapAt.After(b.snapAt) {
			WriteError(w, 400, "PreviousSnapshotCannotBeNewer",
				"prevsnapshot must be older than the snapshot being compared.")
			return "page list: prevsnapshot newer"
		}
		ranges, cleared = pageDiff(prev, b)
	}

	// A range filter narrows the answer, which a client paging a large
	// disk relies on.
	if raw := r.Header.Get("x-ms-range"); raw != "" {
		if start, end, ok := readRangeBounds(raw, int64(len(b.Content))); ok {
			ranges = clipRanges(ranges, start, end)
			cleared = clipRanges(cleared, start, end)
		}
	}

	setCommonHeaders(w)
	w.Header().Set("ETag", b.ETag)
	w.Header().Set("Last-Modified", httpTime(b.Modified))
	w.Header().Set("x-ms-blob-content-length", strconv.Itoa(len(b.Content)))
	writeXML(w, 200, struct {
		XMLName xml.Name    `xml:"PageList"`
		Ranges  []pageRange `xml:"PageRange"`
		Clear   []pageRange `xml:"ClearRange"`
	}{Ranges: ranges, Clear: cleared})
	return ""
}

// clipRanges keeps the parts of spans inside [start, end].
func clipRanges(spans []pageRange, start, end int64) []pageRange {
	var kept []pageRange
	for _, pr := range spans {
		if pr.End < start || pr.Start > end {
			continue
		}
		if pr.Start < start {
			pr.Start = start
		}
		if pr.End > end {
			pr.End = end
		}
		kept = append(kept, pr)
	}
	return kept
}

// readRangeBounds parses a read-style range, where an open end means
// "to the end of the blob".
func readRangeBounds(raw string, size int64) (int64, int64, bool) {
	spec := strings.TrimPrefix(strings.TrimSpace(raw), "bytes=")
	first, last, found := strings.Cut(spec, "-")
	if !found {
		return 0, 0, false
	}
	start, err := strconv.ParseInt(strings.TrimSpace(first), 10, 64)
	if err != nil || start < 0 {
		return 0, 0, false
	}
	if strings.TrimSpace(last) == "" {
		return start, size - 1, true
	}
	end, err := strconv.ParseInt(strings.TrimSpace(last), 10, 64)
	if err != nil || end < start {
		return 0, 0, false
	}
	return start, end, true
}

// --- appending ----------------------------------------------------------

// appendBlock handles `PUT ...?comp=appendblock`.
func (h *Handler) appendBlock(w http.ResponseWriter, r *http.Request, a *Account, c *Container, name string) string {
	b := c.Blob(name)
	if b == nil {
		notFoundBlob(w)
		return ""
	}
	if b.BlobType != "AppendBlob" {
		WriteError(w, 409, "InvalidBlobType",
			"Append Block is for append blobs; "+name+" is a "+b.BlobType+".")
		return "append block: wrong blob type"
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		WriteError(w, 400, "InvalidInput", "The request body could not be read.")
		return ""
	}

	offset := int64(len(b.Content))

	// The two conditional headers, which are the whole reason an append
	// blob is not just a file. Both answer 412, which is what a client
	// retries on.
	//
	// `appendpos` is how two writers to one log avoid interleaving: each
	// says where it believes the end is, and exactly one of them is
	// right. Ignoring it would let both appends land and the loser never
	// learn it had raced.
	if raw := r.Header.Get("x-ms-blob-condition-appendpos"); raw != "" {
		want, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			WriteError(w, 400, "InvalidHeaderValue",
				"x-ms-blob-condition-appendpos "+raw+" is not an offset.")
			return "append block: bad appendpos"
		}
		if want != offset {
			WriteError(w, 412, "AppendPositionConditionNotMet",
				fmt.Sprintf("the append position is %d, not %d.", offset, want))
			return "append block: append position"
		}
	}
	if raw := r.Header.Get("x-ms-blob-condition-maxsize"); raw != "" {
		max, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			WriteError(w, 400, "InvalidHeaderValue",
				"x-ms-blob-condition-maxsize "+raw+" is not a size.")
			return "append block: bad maxsize"
		}
		if offset+int64(len(body)) > max {
			WriteError(w, 412, "MaxBlobSizeConditionNotMet",
				fmt.Sprintf("the append would reach %d bytes, past the %d-byte limit.",
					offset+int64(len(body)), max))
			return "append block: max size"
		}
	}

	b.Content = append(b.Content, body...)
	b.CommittedBlocks++
	c.PutBlob(b)
	h.changed(a.Name, c.Name, "update")
	h.persist(a)

	setCommonHeaders(w)
	w.Header().Set("ETag", b.ETag)
	w.Header().Set("Last-Modified", httpTime(b.Modified))
	// The OFFSET this block landed at, which is what a client feeds back
	// as the next `appendpos`, and the committed count.
	w.Header().Set("x-ms-blob-append-offset", strconv.FormatInt(offset, 10))
	w.Header().Set("x-ms-blob-committed-block-count", strconv.Itoa(b.CommittedBlocks))
	w.WriteHeader(201)
	return ""
}

// --- resizing -----------------------------------------------------------

// resizePageBlob handles `x-ms-blob-content-length` on
// `PUT ...?comp=properties`, which is how a page blob grows or shrinks.
func resizePageBlob(w http.ResponseWriter, r *http.Request, b *Blob) bool {
	raw := r.Header.Get("x-ms-blob-content-length")
	if raw == "" {
		return true
	}
	// Microsoft states this one plainly: "Setting this property for a
	// block blob or an append blob returns status code 400 (Bad
	// Request)" (Set Blob Properties, read 2026-12-15). It was IGNORED
	// until 2026-12-15, so a client resizing the wrong blob type was
	// told it had worked.
	if b.BlobType != "PageBlob" {
		WriteError(w, 400, "InvalidHeaderValue",
			"x-ms-blob-content-length applies to a page blob only; "+b.Name+" is a "+b.BlobType+".")
		return false
	}
	length, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || length < 0 || length%pageSize != 0 {
		WriteError(w, 400, "InvalidHeaderValue",
			"x-ms-blob-content-length "+raw+" is not a page-aligned length.")
		return false
	}
	switch {
	case length > int64(len(b.Content)):
		b.Content = append(b.Content, make([]byte, length-int64(len(b.Content)))...)
	case length < int64(len(b.Content)):
		b.Content = b.Content[:length]
		// Shrinking DROPS the recorded ranges beyond the new end, or the
		// page list would name pages outside the blob and a reader
		// following it would ask for a range the server then refuses.
		b.truncatePages(length)
	}
	return true
}

// --- the recorded ranges ------------------------------------------------

// recordPages marks a span as written, merging into what is there.
func (b *Blob) recordPages(start, end int64) {
	b.Written = append(b.Written, pageRange{Start: start, End: end})
	b.Written = mergeRanges(b.Written)
}

// clearPages removes a span, splitting any range it cuts through.
func (b *Blob) clearPages(start, end int64) {
	var out []pageRange
	for _, pr := range b.Written {
		switch {
		case pr.End < start || pr.Start > end:
			out = append(out, pr)
		default:
			// The cleared span may take a bite out of the middle, which
			// leaves TWO ranges. Handling only the ends would silently
			// report a cleared page as still written.
			if pr.Start < start {
				out = append(out, pageRange{Start: pr.Start, End: start - 1})
			}
			if pr.End > end {
				out = append(out, pageRange{Start: end + 1, End: pr.End})
			}
		}
	}
	b.Written = mergeRanges(out)
}

func (b *Blob) truncatePages(length int64) {
	var out []pageRange
	for _, pr := range b.Written {
		if pr.Start >= length {
			continue
		}
		if pr.End >= length {
			pr.End = length - 1
		}
		out = append(out, pr)
	}
	b.Written = out
}

// PageRanges is the written spans, sorted and merged, as Azure reports
// them.
func (b *Blob) PageRanges() []pageRange {
	return mergeRanges(b.Written)
}

// mergeRanges sorts and coalesces. ADJACENT ranges merge as well as
// overlapping ones -- two consecutive page writes are one contiguous
// written span, and reporting them separately would make the page list
// grow without bound for a sequential writer.
func mergeRanges(in []pageRange) []pageRange {
	if len(in) == 0 {
		return nil
	}
	sorted := make([]pageRange, len(in))
	copy(sorted, in)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Start < sorted[j].Start })
	out := []pageRange{sorted[0]}
	for _, pr := range sorted[1:] {
		last := &out[len(out)-1]
		if pr.Start <= last.End+1 {
			if pr.End > last.End {
				last.End = pr.End
			}
			continue
		}
		out = append(out, pr)
	}
	return out
}

// --- the sequence number ------------------------------------------------

// setSequenceNumber applies x-ms-sequence-number-action on Set Blob
// Properties. It answers itself and returns false when the request must
// stop.
//
// Measured on 2026-12-15 with azure-storage-blob 12.31.1:
// set_sequence_number("update", 5) answered OK and the number read back
// None -- accepted and inert, which is the shape where the configuration
// says one thing and the emulator does another.
//
// Microsoft's Set Blob Properties page, read 2026-12-15, under "Request
// headers (page blobs only)": the action is "Optional, but required if
// the x-ms-blob-sequence-number header is set", `max` "Sets the sequence
// number to be the higher of the value included with the request and the
// value currently stored for the blob", `update` "Sets the sequence
// number to the value that's included with the request", `increment`
// "Increments the value of the sequence number by 1. If you're
// specifying this option, don't include the x-ms-blob-sequence-number
// header. Doing so returns status code 400 (Bad Request)." The value
// header is "Optional, but required if the x-ms-sequence-number-action
// property is set to max or update."
//
// Two refusals are NIMBUS'S CHOICE of status, because the page states
// none: `max` or `update` with no value (it only says the header is
// required), and either header on a blob that is not a page blob (the
// page is silent about these two, though it gives 400 for exactly that
// shape on x-ms-blob-content-length, which is the precedent used here).
// The 400 for `increment` with a value IS documented.
func setSequenceNumber(w http.ResponseWriter, r *http.Request, b *Blob) bool {
	action := strings.ToLower(strings.TrimSpace(r.Header.Get("x-ms-sequence-number-action")))
	raw := r.Header.Get("x-ms-blob-sequence-number")
	if action == "" && raw == "" {
		return true
	}
	if b.BlobType != "PageBlob" {
		WriteError(w, 400, "InvalidHeaderValue",
			"a sequence number applies to a page blob only; "+b.Name+" is a "+b.BlobType+".")
		return false
	}
	if action == "" {
		WriteError(w, 400, "MissingRequiredHeader",
			"x-ms-sequence-number-action is required when x-ms-blob-sequence-number is sent; "+
				"it must be max, update or increment.")
		return false
	}
	if action == "increment" {
		if raw != "" {
			WriteError(w, 400, "InvalidHeaderValue",
				"x-ms-blob-sequence-number must not be sent with x-ms-sequence-number-action: increment.")
			return false
		}
		b.SequenceNumber++
		return true
	}
	if action != "max" && action != "update" {
		WriteError(w, 400, "InvalidHeaderValue",
			"x-ms-sequence-number-action must be max, update or increment; got "+action+".")
		return false
	}
	if raw == "" {
		WriteError(w, 400, "MissingRequiredHeader",
			"x-ms-blob-sequence-number is required with x-ms-sequence-number-action: "+action+".")
		return false
	}
	// Refused rather than read as zero: a value that will not parse would
	// otherwise SET the number to zero under `update`, or leave it alone
	// under `max`, with nothing saying the request was malformed.
	n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || n < 0 {
		WriteError(w, 400, "InvalidHeaderValue",
			"x-ms-blob-sequence-number "+raw+" is not a sequence number.")
		return false
	}
	if action == "update" || n > b.SequenceNumber {
		b.SequenceNumber = n
	}
	return true
}
