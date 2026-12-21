package storage

import "net/http"

// The response-header overrides of a SAS: rscc, rscd, rsce, rscl and rsct.
//
// Microsoft, create-service-sas, read 2026-12-20: "To define values for
// certain response headers to be returned when the shared access signature
// is used in a request, you can specify response headers in query
// parameters" -- for Blob Storage and Azure Files only -- and with rsct=binary
// "the Content-Type response header is set to binary. This value overrides
// the Content-Type header value that's stored for the blob for a request
// that uses this shared access signature only."
//
// They were part of the signed string from the start and changed nothing in
// the answer until 2026-12-20. Applied to a successful GET or HEAD only,
// which is a read of the resource; a refusal or another operation keeps its
// own headers (Nimbus's reading: the page speaks of the headers "returned"
// for the resource).

type overrideWriter struct {
	http.ResponseWriter
	set   map[string]string
	wrote bool
}

func withHeaderOverrides(w http.ResponseWriter, r *http.Request, svc Service, tok *sasToken) http.ResponseWriter {
	if tok == nil || (svc != ServiceBlob && svc != ServiceFile) ||
		(r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return w
	}
	set := map[string]string{}
	for name, v := range map[string]string{
		"Cache-Control": tok.rscc, "Content-Disposition": tok.rscd, "Content-Encoding": tok.rsce,
		"Content-Language": tok.rscl, "Content-Type": tok.rsct,
	} {
		if v != "" {
			set[name] = v
		}
	}
	if len(set) == 0 {
		return w
	}
	return &overrideWriter{ResponseWriter: w, set: set}
}

func (o *overrideWriter) WriteHeader(status int) {
	if !o.wrote {
		o.wrote = true
		if status >= 200 && status < 300 {
			for name, v := range o.set {
				o.Header().Set(name, v)
			}
		}
	}
	o.ResponseWriter.WriteHeader(status)
}

func (o *overrideWriter) Write(p []byte) (int, error) {
	if !o.wrote {
		o.WriteHeader(http.StatusOK)
	}
	return o.ResponseWriter.Write(p)
}

func (o *overrideWriter) Unwrap() http.ResponseWriter { return o.ResponseWriter }
