package gcp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
)

// computeBatchPath is Compute's batch endpoint: several API calls in one
// multipart/mixed POST, each part a whole HTTP request, answered by a
// multipart/mixed holding a whole HTTP response for each.
//
// gcloud uses it whenever one command makes two or more calls, measured
// with gcloud 592.0.0 on 2026-12-11: `instances list` over two zones,
// `firewall-rules delete a b`, `instances stop a b`, and `instances create
// a b`, which then batches the two waits and the two reads. One call goes
// out on its own. So this carries writes as often as reads, and until it
// existed all of those commands failed having done nothing.
//
// The format is from Google's Cloud Storage and Gmail batch pages, read
// 2026-12-11. Compute's own page no longer exists -- its address redirects
// to an index -- and the discovery document gives only the path
// (`batchPath: batch/compute/v1`). What those pages say and this follows:
//
//   - The answer is 200 even when parts fail; each part has its own status,
//     headers and body. A batch that cannot be parsed is a 400.
//   - Responses come back in request order, each under `response-` and the
//     part's own Content-ID: `<x+0>` is answered `<response-x+0>`.
//   - The outer request's headers apply to every part, except `Content-*`,
//     and a part's own header wins. gcloud sends its token only on the
//     outer request.
//   - A part names a path, never a full URL.
//
// They do not promise that parts RUN in order. Nimbus runs them in order,
// one after another, which is the stronger of the two.
const computeBatchPath = "/batch/compute/v1"

const (
	// gcloud's own bound (_BATCH_SIZE_LIMIT in api_lib/compute): it splits
	// anything larger.
	maxBatchParts = 1000
	// Cloud Storage's documented payload bound. Compute's is not stated on
	// any page found.
	maxBatchBytes = 10 << 20
)

// batchPart is one parsed call, waiting to be run.
type batchPart struct {
	id  string // its Content-ID, or empty
	req *http.Request
}

// serveComputeBatch runs a batch. Every part is parsed before any of them
// runs, so a batch that is refused has done nothing: a half-run batch of
// deletes would leave a caller not knowing which happened.
//
// The batch itself is not authorized, because it asks for nothing. Each
// part goes through ServeHTTP as a request of its own, so it is authorized
// as the batch's caller, answered and recorded exactly as if it had arrived
// alone.
func (s *Server) serveComputeBatch(w http.ResponseWriter, r *http.Request) string {
	// One bound for every `wait` in the batch, so N stuck operations hold
	// the client for one timeout and not for N of them.
	waits, cancel := context.WithTimeout(r.Context(), waitOperationTimeout)
	defer cancel()

	parts, err := readBatchParts(r)
	if err != nil {
		writeError(w, badRequest("Invalid batch request: %v. Nothing in it was run.", err))
		return "compute batch refused: " + err.Error()
	}

	var out bytes.Buffer
	mw := multipart.NewWriter(&out)
	failed := 0
	for _, part := range parts {
		req := part.req
		if strings.HasSuffix(req.URL.Path, "/wait") {
			req = req.WithContext(waits)
		}
		rec := &partRecorder{header: http.Header{}, status: http.StatusOK}
		s.ServeHTTP(rec, req)
		if rec.status >= 400 {
			failed++
		}

		head := textproto.MIMEHeader{"Content-Type": {"application/http"}}
		if part.id != "" {
			head["Content-ID"] = []string{responseID(part.id)}
		}
		pw, _ := mw.CreatePart(head) // a bytes.Buffer does not fail
		rec.header.Set("Content-Length", strconv.Itoa(rec.body.Len()))
		fmt.Fprintf(pw, "HTTP/1.1 %d %s\r\n", rec.status, http.StatusText(rec.status))
		_ = rec.header.Write(pw)
		_, _ = io.WriteString(pw, "\r\n")
		_, _ = pw.Write(rec.body.Bytes())
	}
	_ = mw.Close()

	w.Header().Set("Content-Type", "multipart/mixed; boundary="+mw.Boundary())
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out.Bytes())
	if failed > 0 {
		return fmt.Sprintf("batch of %d, %d failed", len(parts), failed)
	}
	return fmt.Sprintf("batch of %d", len(parts))
}

// responseID puts `response-` in front of a Content-ID, inside its angle
// brackets when it has them.
func responseID(id string) string {
	if strings.HasPrefix(id, "<") {
		return "<response-" + id[1:]
	}
	return "response-" + id
}

// readBatchParts parses the whole batch, or says what is wrong with it.
func readBatchParts(r *http.Request) ([]batchPart, error) {
	kind, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "multipart/mixed" {
		return nil, fmt.Errorf("its Content-Type is %q, not multipart/mixed", r.Header.Get("Content-Type"))
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBatchBytes+1))
	if err != nil {
		return nil, fmt.Errorf("its body could not be read: %v", err)
	}
	if len(raw) > maxBatchBytes {
		return nil, fmt.Errorf("it is larger than 10 MB")
	}

	var parts []batchPart
	mr := multipart.NewReader(bytes.NewReader(raw), params["boundary"])
	for n := 1; ; n++ {
		p, err := mr.NextRawPart()
		if n == 1 && errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("it has no parts")
		}
		// io.EOF itself is the closing boundary; a batch cut short wraps it.
		if err == io.EOF {
			return parts, nil
		}
		if err != nil {
			return nil, fmt.Errorf("part %d: %v", n, err)
		}
		if n > maxBatchParts {
			return nil, fmt.Errorf("it has more than %d parts", maxBatchParts)
		}
		req, err := readBatchPart(r, p)
		if err != nil {
			return nil, fmt.Errorf("part %d: %v", n, err)
		}
		parts = append(parts, batchPart{id: p.Header.Get("Content-ID"), req: req})
	}
}

// readBatchPart reads the HTTP request inside one part.
//
// By hand rather than with http.ReadRequest, which refuses a request line
// with no HTTP version -- how Google's own example writes one -- and drops
// a body that states no Content-Length.
func readBatchPart(outer *http.Request, p *multipart.Part) (*http.Request, error) {
	if kind, _, _ := mime.ParseMediaType(p.Header.Get("Content-Type")); kind != "application/http" {
		return nil, fmt.Errorf("its Content-Type is %q, not application/http", p.Header.Get("Content-Type"))
	}
	br := bufio.NewReader(p)
	tr := textproto.NewReader(br)
	line, err := tr.ReadLine()
	if err != nil {
		return nil, fmt.Errorf("it holds no request: %v", err)
	}
	words := strings.Fields(line)
	if len(words) < 2 || len(words) > 3 || (len(words) == 3 && !strings.HasPrefix(words[2], "HTTP/")) {
		return nil, fmt.Errorf("%q is not a request line", line)
	}
	target, err := url.ParseRequestURI(words[1])
	if err != nil || !strings.HasPrefix(words[1], "/") || strings.HasPrefix(words[1], "//") {
		return nil, fmt.Errorf("%q is not a path; a part names a path, not a full URL", words[1])
	}
	if apiFor(pathParts(target.Path)) != apiCompute {
		return nil, fmt.Errorf("%s is not a Compute path", target.Path)
	}

	// A GET with nothing after its request line ends in io.EOF, which is
	// the end of its headers and not a fault.
	inner, err := tr.ReadMIMEHeader()
	if err != nil && err != io.EOF {
		return nil, fmt.Errorf("its headers could not be read: %v", err)
	}
	body, err := io.ReadAll(br)
	if err != nil {
		return nil, err
	}
	if v := inner.Get("Content-Length"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > len(body) {
			return nil, fmt.Errorf("its Content-Length is %q and its body is %d bytes", v, len(body))
		}
		body = body[:n]
	}

	header := http.Header{}
	for k, v := range outer.Header {
		if !strings.HasPrefix(k, "Content-") {
			header[k] = v
		}
	}
	for k, v := range inner {
		header[k] = v
	}
	host := outer.Host
	if h := header.Get("Host"); h != "" {
		host = h
	}
	header.Del("Host") // net/http keeps it in Request.Host
	req := &http.Request{
		Method: words[0], URL: target, RequestURI: words[1], Host: host,
		Proto: outer.Proto, ProtoMajor: outer.ProtoMajor, ProtoMinor: outer.ProtoMinor,
		Header: header, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body)),
		RemoteAddr: outer.RemoteAddr, TLS: outer.TLS,
	}
	return req.WithContext(outer.Context()), nil
}

// partRecorder holds a part's response until it is written into the batch's.
type partRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (p *partRecorder) Header() http.Header         { return p.header }
func (p *partRecorder) WriteHeader(code int)        { p.status = code }
func (p *partRecorder) Write(b []byte) (int, error) { return p.body.Write(b) }
