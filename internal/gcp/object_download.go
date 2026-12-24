package gcp

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// serveContent answers an object's bytes, or the part of them asked for.
func serveContent(w http.ResponseWriter, r *http.Request, data []byte, meta map[string]any) *apiError {
	h := w.Header()
	h.Set("Content-Type", orDefaultString(str(meta["contentType"]), "application/octet-stream"))
	for field, header := range map[string]string{
		"cacheControl": "Cache-Control", "contentDisposition": "Content-Disposition",
		"contentEncoding": "Content-Encoding", "contentLanguage": "Content-Language",
		"etag": "ETag", "generation": "X-Goog-Generation", "metageneration": "X-Goog-Metageneration",
		"storageClass": "X-Goog-Storage-Class",
	} {
		if v := str(meta[field]); v != "" {
			h.Set(header, v)
		}
	}
	if t, err := time.Parse(time.RFC3339, str(meta["updated"])); err == nil {
		h.Set("Last-Modified", t.UTC().Format(http.TimeFormat))
	}
	for k, v := range mapOf(meta["metadata"]) {
		h.Set("X-Goog-Meta-"+k, str(v))
	}
	if seal := sealOf(meta); seal.csek != "" {
		h.Set("X-Goog-Encryption-Algorithm", "AES256")
		h.Set("X-Goog-Encryption-Key-Sha256", seal.csek)
		h.Set("Cache-Control", "private, max-age=0")
	}
	// A composed object has no md5Hash, and saying it is empty is worse than
	// not saying it.
	hashes := []string{"crc32c=" + str(meta["crc32c"])}
	if sum := str(meta["md5Hash"]); sum != "" {
		hashes = append(hashes, "md5="+sum)
	}
	h.Set("X-Goog-Hash", strings.Join(hashes, ","))
	h.Set("X-Goog-Stored-Content-Length", strconv.Itoa(len(data)))

	// A gzip object goes out unpacked to a client that does not take gzip,
	// and whole: a range of it means nothing
	// (docs.cloud.google.com/storage/docs/transcoding, read 2026-12-24).
	if str(meta["contentEncoding"]) == "gzip" && !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") &&
		!strings.Contains(str(meta["cacheControl"]), "no-transform") {
		if plain, err := gunzip(data); err == nil {
			h.Del("Content-Encoding")
			h.Set("Content-Length", strconv.Itoa(len(plain)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(plain)
			return nil
		}
	}

	h.Set("Accept-Ranges", "bytes")
	first, last, asked, ok := byteRange(r.Header.Get("Range"), int64(len(data)))
	if asked && !ok {
		h.Set("Content-Range", "bytes */"+strconv.Itoa(len(data)))
		return errorf(http.StatusRequestedRangeNotSatisfiable, "requestedRangeNotSatisfiable", "OUT_OF_RANGE",
			"Request range not satisfiable")
	}
	status := http.StatusOK
	if asked {
		status = http.StatusPartialContent
		h.Set("Content-Range", "bytes "+strconv.FormatInt(first, 10)+"-"+strconv.FormatInt(last, 10)+"/"+strconv.Itoa(len(data)))
		data = data[first : last+1]
	}
	h.Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(status)
	_, _ = w.Write(data)
	return nil
}

func gunzip(data []byte) ([]byte, error) {
	z, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(z, maxObject))
}

// byteRange reads a Range header. asked is false for none, and for one that
// cannot be read, which is served whole as RFC 9110 says. ok is false for one
// that begins past the end.
func byteRange(header string, size int64) (first, last int64, asked, ok bool) {
	spec, found := strings.CutPrefix(strings.TrimSpace(header), "bytes=")
	a, z, dash := strings.Cut(spec, "-")
	if !found || !dash || strings.Contains(spec, ",") {
		return 0, 0, false, false
	}
	a, z = strings.TrimSpace(a), strings.TrimSpace(z)
	if a == "" { // the last n bytes
		n, err := strconv.ParseInt(z, 10, 64)
		if err != nil || n < 0 {
			return 0, 0, false, false
		}
		if n == 0 || size == 0 {
			return 0, 0, true, false
		}
		return max(0, size-n), size - 1, true, true
	}
	first, err := strconv.ParseInt(a, 10, 64)
	if err != nil || first < 0 {
		return 0, 0, false, false
	}
	last = size - 1
	if z != "" {
		if last, err = strconv.ParseInt(z, 10, 64); err != nil || last < first {
			return 0, 0, false, false
		}
	}
	return first, min(last, size-1), true, first < size
}
