package storage

import (
	"bytes"
	"crypto/md5"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// Put Range, Put Range From URL and List Ranges.

// prepareRange reads what a Put Range writes, before the lock.
func (c *fileCall) prepareRange() (func() func(), bool) {
	raw := c.r.Header.Get("x-ms-range")
	if raw == "" {
		raw = c.r.Header.Get("Range")
	}
	start, end, ok := exactRange(raw)
	if !ok {
		WriteError(c.w, 400, "InvalidHeaderValue", "Put Range needs x-ms-range: bytes={start}-{end}; got "+strconv.Quote(raw)+".")
		return nil, false
	}
	keep := strings.EqualFold(c.r.Header.Get("x-ms-file-last-write-time"), "preserve")
	fromURL := c.r.Header.Get(copySourceHeader) != ""

	if strings.EqualFold(c.r.Header.Get("x-ms-write"), "clear") {
		if fromURL || !emptyBody(c.w, c.r) {
			if fromURL {
				WriteError(c.w, 400, "InvalidHeaderValue", "x-ms-write: clear writes no bytes, so it takes no copy source.")
			}
			return nil, false
		}
		return c.writeRange(start, end, nil, keep), true
	}
	if !strings.EqualFold(c.r.Header.Get("x-ms-write"), "update") {
		WriteError(c.w, 400, "InvalidHeaderValue", "x-ms-write must be update or clear; got "+strconv.Quote(c.r.Header.Get("x-ms-write"))+".")
		return nil, false
	}
	if end-start+1 > putRangeMax {
		WriteError(c.w, http.StatusRequestEntityTooLarge, "RequestBodyTooLarge", "Put Range writes 4 MiB at most.")
		return nil, false
	}
	var body []byte
	if fromURL {
		if body, ok = c.rangeFromURL(); !ok {
			return nil, false
		}
	} else if body, ok = readBody(c.w, c.r, putRangeMax); !ok || !checkBodyMD5(c.w, c.r, body) {
		return nil, false
	}
	if int64(len(body)) != end-start+1 {
		WriteError(c.w, 400, "InvalidHeaderValue",
			fmt.Sprintf("x-ms-range names %d bytes and the request carries %d.", end-start+1, len(body)))
		return nil, false
	}
	if !fromURL {
		sum := md5.Sum(body)
		c.w.Header().Set("Content-MD5", base64.StdEncoding.EncodeToString(sum[:]))
	}
	return c.writeRange(start, end, body, keep), true
}

// writeRange writes a range, or clears it when body is nil.
func (c *fileCall) writeRange(start, end int64, body []byte, keepTime bool) func() func() {
	return func() func() {
		_, n, ok := c.file()
		if !ok {
			return nil
		}
		if end >= n.Size {
			WriteError(c.w, http.StatusRequestedRangeNotSatisfiable, "InvalidRange", fmt.Sprintf(
				"The range ends at byte %d and the file is %d bytes long. Resize it with Set File Properties first.", end, n.Size))
			return nil
		}
		if body != nil {
			n.put(start, body)
		} else {
			n.clear(start, end+1)
		}
		n.forgetCopy()
		n.touch()
		if !keepTime {
			n.LastWrite = n.Modified
		}
		etag, modified := n.ETag, n.Modified
		c.w.Header().Set("x-ms-request-server-encrypted", "true")
		c.w.Header().Set("x-ms-file-last-write-time", fileTime(n.LastWrite))
		return func() {
			c.h.store.SaveShares(c.a)
			c.wrote(201, etag, modified)
		}
	}
}

const clearUnit = 512

// clear frees [start, end). Only whole 512-byte units are freed; what is left
// of the range at either end is written with zeros instead, and stays listed.
func (n *node) clear(start, end int64) {
	from := (start + clearUnit - 1) / clearUnit * clearUnit
	to := end / clearUnit * clearUnit
	if from >= to {
		n.put(start, make([]byte, end-start))
		return
	}
	n.put(start, make([]byte, from-start))
	n.put(to, make([]byte, end-to))
	n.data = n.data.cut(from, to)
}

// exactRange reads bytes=a-b, with both ends given.
func exactRange(raw string) (start, end int64, ok bool) {
	a, b, cut := strings.Cut(strings.TrimPrefix(raw, "bytes="), "-")
	if !cut || !strings.HasPrefix(raw, "bytes=") {
		return 0, 0, false
	}
	start, err1 := strconv.ParseInt(a, 10, 64)
	end, err2 := strconv.ParseInt(b, 10, 64)
	return start, end, err1 == nil && err2 == nil && start >= 0 && end >= start
}

// rangeFromURL reads the bytes a Put Range From URL copies.
func (c *fileCall) rangeFromURL() ([]byte, bool) {
	if !emptyBody(c.w, c.r) {
		return nil, false
	}
	blob, src, ok := c.h.openCopySource(c.w, c.r, c.a, false)
	if !ok {
		return nil, false
	}
	if blob != nil {
		src = nodeOfBlob(blob)
	}
	raw := c.r.Header.Get("x-ms-source-range")
	start, end, ok := sourceRange(raw, src.Size, true)
	if !ok {
		WriteError(c.w, http.StatusRequestedRangeNotSatisfiable, "InvalidRange",
			fmt.Sprintf("x-ms-source-range %q is not a range of the copy source, which has %d bytes.", raw, src.Size))
		return nil, false
	}
	if end-start+1 > putRangeMax {
		WriteError(c.w, http.StatusRequestEntityTooLarge, "RequestBodyTooLarge", "Put Range From URL writes 4 MiB at most.")
		return nil, false
	}
	var data bytes.Buffer
	_ = src.data.read(&data, start, end+1)
	got := crc64Header(data.Bytes())
	if want := c.r.Header.Get("x-ms-source-if-match-crc64"); want != "" && want != got {
		WriteError(c.w, http.StatusPreconditionFailed, "SourceConditionNotMet", "The CRC64 of the source range is "+got+".")
		return nil, false
	}
	if not := c.r.Header.Get("x-ms-source-if-none-match-crc64"); not != "" && not == got {
		WriteError(c.w, http.StatusPreconditionFailed, "SourceConditionNotMet", "The CRC64 of the source range is "+got+".")
		return nil, false
	}
	return data.Bytes(), checkSourceHash(c.w, c.r, data.Bytes())
}

type rangesXML struct {
	XMLName xml.Name    `xml:"Ranges"`
	Ranges  []pageRange `xml:"Range"`
	Cleared []pageRange `xml:"ClearRange"`
	Next    string      `xml:"NextMarker,omitempty"`
}

func (c *fileCall) listRanges() func() {
	_, n, ok := c.file()
	if !ok {
		return nil
	}
	q := c.r.URL.Query()
	doc := rangesXML{Ranges: n.data.ranges()}
	support := strings.EqualFold(c.r.Header.Get("x-ms-file-support-rename"), "true")
	if raw := q.Get("prevsharesnapshot"); raw != "" {
		prev, ok := c.previous(raw, n, support)
		if !ok {
			return nil
		}
		doc.Ranges, doc.Cleared = fileDiff(prev, n)
	} else if c.r.Header.Get("x-ms-file-support-rename") != "" {
		WriteError(c.w, 400, "InvalidHeaderValue", "x-ms-file-support-rename is allowed only with prevsharesnapshot.")
		return nil
	}

	raw := c.r.Header.Get("x-ms-range")
	if raw == "" {
		raw = c.r.Header.Get("Range")
	}
	if raw != "" {
		start, end, ok := parseRange(raw, n.Size)
		if !ok {
			WriteError(c.w, http.StatusRequestedRangeNotSatisfiable, "InvalidRange",
				"The range specified is invalid for the current size of the resource.")
			return nil
		}
		doc.Ranges, doc.Cleared = clipRanges(doc.Ranges, start, end), clipRanges(doc.Cleared, start, end)
	}
	if raw := q.Get("marker"); raw != "" {
		from, err := strconv.ParseInt(decodeToken(raw), 10, 64)
		if err != nil || from >= n.Size {
			WriteError(c.w, 400, "InvalidContinuationToken", "The specified continuation token is invalid.")
			return nil
		}
		doc.Ranges, doc.Cleared = clipRanges(doc.Ranges, from, n.Size-1), clipRanges(doc.Cleared, from, n.Size-1)
	}
	if raw := q.Get("maxresults"); raw != "" {
		max, ok := listMax(c.w, raw)
		if !ok {
			return nil
		}
		doc.limit(max)
	}
	setNodeHeaders(c.w, nil, n)
	c.w.Header().Set("x-ms-content-length", strconv.FormatInt(n.Size, 10))
	writeXML(c.w, 200, doc)
	return nil
}

// limit keeps the first max ranges of both lists together, by address.
func (d *rangesXML) limit(max int) {
	r, cl := 0, 0
	for r+cl < max && (r < len(d.Ranges) || cl < len(d.Cleared)) {
		if cl == len(d.Cleared) || (r < len(d.Ranges) && d.Ranges[r].Start < d.Cleared[cl].Start) {
			r++
		} else {
			cl++
		}
	}
	next := int64(-1)
	if r < len(d.Ranges) {
		next = d.Ranges[r].Start
	}
	if cl < len(d.Cleared) && (next < 0 || d.Cleared[cl].Start < next) {
		next = d.Cleared[cl].Start
	}
	d.Ranges, d.Cleared = d.Ranges[:r], d.Cleared[:cl]
	if next >= 0 {
		d.Next = encodeToken(strconv.FormatInt(next, 10))
	}
}

// previous finds the file as it was in an older snapshot of the share.
func (c *fileCall) previous(raw string, n *node, renamed bool) (*node, bool) {
	at, ok := parseSnapshotTime(raw)
	if !ok {
		WriteError(c.w, 400, "InvalidQueryParameterValue", "prevsharesnapshot "+strconv.Quote(raw)+" is not a time.")
		return nil, false
	}
	prev := c.base.at(at)
	if prev == nil {
		WriteError(c.w, http.StatusConflict, "PreviousSnapshotNotFound", "The previous snapshot wasn't found.")
		return nil, false
	}
	if c.s != c.base && !prev.snapAt.Before(c.s.snapAt) {
		WriteError(c.w, 400, "PreviousSnapshotCannotBeNewer",
			"The previous snapshot can't be equal or newer than the target snapshot.")
		return nil, false
	}
	_, old := prev.find(c.path)
	if old == nil || old.dir() || old.ID != n.ID {
		var same *node
		prev.root.walk("", func(_ string, o *node) {
			if o.ID == n.ID {
				same = o
			}
		})
		switch {
		case same != nil && renamed:
			old = same
		case same != nil:
			WriteError(c.w, http.StatusConflict, "FileGenerationMismatch", "The file was at another path when the previous "+
				"snapshot was taken. Send x-ms-file-support-rename: true to compare it all the same.")
			return nil, false
		case old == nil || old.dir():
			WriteError(c.w, http.StatusNotFound, "ResourceNotFound", "The file does not exist in the previous snapshot.")
			return nil, false
		default:
			WriteError(c.w, http.StatusConflict, "FileGenerationMismatch",
				"The file has been recreated since the previous snapshot was taken.")
			return nil, false
		}
	}
	if old.Copies != n.Copies {
		WriteError(c.w, http.StatusConflict, "FileGenerationMismatch",
			"The file has been overwritten by a copy since the previous snapshot was taken.")
		return nil, false
	}
	return old, true
}

// fileDiff is the ranges written since prev, and those cleared since, in units
// of 512 bytes. A unit rewritten with the bytes it had is not a difference.
func fileDiff(prev, n *node) (changed, cleared []pageRange) {
	add := func(to []pageRange, start, end int64) []pageRange {
		if k := len(to); k > 0 && to[k-1].End+1 == start {
			to[k-1].End = end - 1
			return to
		}
		return append(to, pageRange{start, end - 1})
	}
	visit := func(ranges []pageRange, f func(start, end int64)) {
		last := int64(-1)
		for _, r := range ranges {
			for u := r.Start / clearUnit; u <= r.End/clearUnit; u++ {
				if u > last {
					f(u*clearUnit, min(u*clearUnit+clearUnit, n.Size))
					last = u
				}
			}
		}
	}
	visit(n.data.ranges(), func(start, end int64) {
		var a, b bytes.Buffer
		_ = prev.data.read(&a, start, end)
		_ = n.data.read(&b, start, end)
		if !prev.data.touches(start, end) || !bytes.Equal(a.Bytes(), b.Bytes()) {
			changed = add(changed, start, end)
		}
	})
	visit(prev.data.ranges(), func(start, end int64) {
		if start < n.Size && !n.data.touches(start, end) {
			cleared = add(cleared, start, end)
		}
	})
	return changed, cleared
}
