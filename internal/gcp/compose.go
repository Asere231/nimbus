package gcp

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Composite objects: concatenating objects server-side.
//
// `POST /storage/v1/b/{bucket}/o/{destination}/compose` with a list of
// sources. The bytes of each are joined, in the order given, and stored
// as one new object. That is the whole feature, and what makes it worth
// having is that `gcloud storage cp` uses it for a PARALLEL COMPOSITE
// upload: it splits a large file into slices, uploads them concurrently,
// composes them into the real object and deletes the slices.
//
// # Telling the verb from an object name
//
// An object name may contain slashes -- `img/logo.svg` is one object --
// so Nimbus rejoins the path segments after the `o`. That makes
// `.../o/dest/compose` ambiguous on its face: it could be the compose
// verb on `dest`, or a POST to an object genuinely called
// `dest/compose`.
//
// The ESCAPED path settles it, and real GCS relies on the same thing. In
// the JSON API an object name is URL-encoded into one segment, so a
// client addressing `dest/compose` sends `dest%2Fcompose` and the raw
// path's last segment is `dest%2Fcompose`; the verb arrives as its own
// literal `compose` segment. `r.URL.Path` has already decoded both into
// the same thing, which is why this reads `EscapedPath` instead -- the
// one place in this package where the difference matters.
//
// # What is NOT modelled
//
// A real composite object reports a `componentCount` and has no
// `md5Hash` -- GCS cannot compute one for a composition, only a `crc32c`
// -- and both of those are observable, so both are reproduced. What is
// not: the 32-source limit per call is enforced, as real GCS enforces
// it, but the 1024-component ceiling on the RESULT is not tracked across
// repeated compositions.

// composeMaxSources is GCS's own limit for one call.
const composeMaxSources = 32

// composeTarget reports the destination object when a request is a
// compose call, reading the ESCAPED path so an object named `x/compose`
// is not mistaken for the verb.
//
// `parts` is the already-decoded split, used only for the destination,
// which is why its own ambiguity does not matter: by the time this
// returns true, the final `compose` has been proven to be a segment of
// its own.
func composeTarget(r *http.Request) (string, bool) {
	if r.Method != http.MethodPost {
		return "", false
	}
	escaped := strings.Split(strings.Trim(r.URL.EscapedPath(), "/"), "/")
	if len(escaped) < 2 || escaped[len(escaped)-1] != "compose" {
		return "", false
	}
	// Everything between the `o` and the verb is the destination, rejoined
	// because the name may hold slashes, and percent-decoded segment by
	// segment for the same reason the rest of this package works on
	// decoded names.
	oAt := -1
	for i, seg := range escaped {
		if seg == "o" {
			oAt = i
		}
	}
	if oAt < 0 || oAt+1 > len(escaped)-2 {
		return "", false
	}
	name := decodeSegments(escaped[oAt+1 : len(escaped)-1])
	if name == "" {
		return "", false
	}
	return name, true
}

// decodeSegments percent-decodes each segment and rejoins with slashes,
// which is how an encoded `a%2Fb` and a literal `a/b` become one name.
func decodeSegments(segs []string) string {
	out := make([]string, 0, len(segs))
	for _, seg := range segs {
		out = append(out, unescapeSegment(seg))
	}
	return strings.Join(out, "/")
}

func unescapeSegment(seg string) string {
	// A stray `%` is legal in an object name and `url.PathUnescape`
	// refuses it, so a failed decode keeps the segment exactly as it
	// arrived rather than dropping the request.
	if decoded, err := url.PathUnescape(seg); err == nil {
		return decoded
	}
	return seg
}

// composeObject joins the sources into the destination.
func (s *Server) composeObject(w http.ResponseWriter, r *http.Request, bucket, dest string) string {
	var req struct {
		Destination   map[string]any `json:"destination"`
		SourceObjects []struct {
			Name                string `json:"name"`
			Generation          any    `json:"generation"`
			ObjectPreconditions *struct {
				IfGenerationMatch any `json:"ifGenerationMatch"`
			} `json:"objectPreconditions"`
		} `json:"sourceObjects"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, badRequest("the compose request is not readable JSON: %v", err))
		return "compose: bad body"
	}
	if _, aerr := s.loadBucket(bucket); aerr != nil {
		writeError(w, aerr)
		return "compose: no bucket"
	}
	if denial := s.mayOverwrite(r, bucket, dest); denial != nil {
		writeError(w, denial)
		return "denied: storage.objects.delete, to overwrite " + bucket + "/" + dest
	}
	// An EMPTY source list is refused. The tempting reading is "compose
	// nothing into an empty object", which would silently replace the
	// destination with nothing -- destructive, and nobody asks for it on
	// purpose.
	if len(req.SourceObjects) == 0 {
		writeError(w, badRequest("compose needs at least one source object"))
		return "compose: no sources"
	}
	if len(req.SourceObjects) > composeMaxSources {
		writeError(w, badRequest(
			"compose takes at most %d source objects, not %d",
			composeMaxSources, len(req.SourceObjects)))
		return "compose: too many sources"
	}

	// Every source is read BEFORE anything is written, so a missing one
	// leaves the destination untouched. Composing what was found and
	// reporting success would produce a short object that looks complete,
	// which for a parallel composite upload means a silently truncated
	// file -- the same failure the ranged-GET bug produced on the S3 side.
	var joined []byte
	components := 0
	for _, src := range req.SourceObjects {
		if src.Name == "" {
			writeError(w, badRequest("a source object has no name"))
			return "compose: unnamed source"
		}
		var data []byte
		var meta map[string]any
		var ok bool
		if gen := asDecimal(src.Generation); gen != "" {
			data, meta, ok = s.objects.getGeneration(bucket, src.Name, gen)
		} else {
			data, meta, ok = s.objects.get(bucket, src.Name)
		}
		if !ok {
			writeError(w, notFound("No such object: %s/%s", bucket, src.Name))
			return "compose: missing source " + src.Name
		}
		// A precondition is HONOURED rather than ignored: it is how a
		// client says "only if this is still the slice I uploaded", and
		// ignoring it would compose a slice somebody has since replaced.
		if src.ObjectPreconditions != nil {
			want := asDecimal(src.ObjectPreconditions.IfGenerationMatch)
			if want != "" && want != asDecimal(meta["generation"]) {
				writeError(w, preconditionFailed(
					"source %s is generation %v, not %s", src.Name, meta["generation"], want))
				return "compose: precondition failed on " + src.Name
			}
		}
		joined = append(joined, data...)
		// A source that is ITSELF composite contributes its components,
		// not one -- which is what makes the 1024-component ceiling a
		// ceiling in real GCS. Counted the same way here even though the
		// ceiling is not enforced, so the number a client reads is right.
		if n, err := strconv.Atoi(asDecimal(meta["componentCount"])); err == nil && n > 0 {
			components += n
		} else {
			components++
		}
	}

	// The destination's own metadata comes from the request, so a
	// contentType set there survives -- a composed object with no type is
	// served as a download rather than as what it is.
	meta := map[string]any{}
	for k, v := range req.Destination {
		meta[k] = v
	}
	out, aerr := s.objects.put(s, bucket, dest, joined, meta, s.bucketVersioned(bucket))
	if aerr != nil {
		writeError(w, aerr)
		return "compose: " + aerr.Message
	}

	// Two things a composite object reports differently, and both are
	// observable: it carries a `componentCount`, and it has NO `md5Hash`
	// -- real GCS cannot compute one for a composition and omits it,
	// while `crc32c` is composable and is still reported. A client that
	// verifies an md5 it was given will find none, which is correct; one
	// that finds an invented md5 would compare it against its own and
	// report corruption that is not there.
	if updated, ok := s.objects.markComposite(bucket, dest, components); ok {
		out = updated
	}
	writeJSON(w, http.StatusOK, s.relinked(r, out))
	return ""
}

// asDecimal reads a JSON number or string as a decimal string.
//
// GCP sends numbers as STRINGS on the wire -- a generation is `"1234"`
// -- which is why `numberString` in rest.go is an alias for `string`.
// But a hand-written client may send a real JSON number, and both forms
// have to resolve to the same thing or a precondition silently never
// matches.
func asDecimal(v any) string {
	switch n := v.(type) {
	case string:
		return n
	case float64:
		return strconv.FormatInt(int64(n), 10)
	case int:
		return strconv.Itoa(n)
	case int64:
		return strconv.FormatInt(n, 10)
	}
	return ""
}
