package gcp

import (
	"encoding/base64"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Listing objects (docs.cloud.google.com/storage/docs/json_api/v1/objects/list,
// read 2026-12-24). Objects and the prefixes a delimiter makes are one ordered
// list, cut into pages together, so that a client that asks for ten gets ten
// and the page after them, and not everything every time.

const listPage = 1000

// listEntry is an object or a prefix.
type listEntry struct {
	key        string
	generation int64
	meta       map[string]any // nil for a prefix
}

func (s *Server) listObjects(w http.ResponseWriter, r *http.Request, b bucketRules) *apiError {
	q := r.URL.Query()
	soft, versions := q.Get("softDeleted") == "true", q.Get("versions") == "true"
	if soft && versions {
		return badRequest("softDeleted and versions cannot both be set")
	}
	if soft && b.softDelete <= 0 {
		return badRequest("The bucket %s has no soft delete policy", b.name)
	}
	prefix, delimiter := q.Get("prefix"), q.Get("delimiter")
	start, end := q.Get("startOffset"), q.Get("endOffset")
	var glob *regexp.Regexp
	if pattern := q.Get("matchGlob"); pattern != "" {
		if delimiter != "" && delimiter != "/" {
			return badRequest("With matchGlob the delimiter must be /")
		}
		var ok bool
		if glob, ok = globPattern(pattern); !ok {
			return badRequest("Invalid matchGlob %q", pattern)
		}
	}

	var entries []listEntry
	seen := map[string]bool{}
	for _, meta := range s.objects.generations(b.name, soft) {
		name := str(meta["name"])
		if !versions && !soft && meta["timeDeleted"] != nil || !strings.HasPrefix(name, prefix) ||
			name < start || end != "" && name >= end {
			continue
		}
		if delimiter != "" {
			if i := strings.Index(name[len(prefix):], delimiter); i >= 0 {
				folder := name[:len(prefix)+i+len(delimiter)]
				if !seen[folder] && (glob == nil || glob.MatchString(folder)) {
					seen[folder] = true
					entries = append(entries, listEntry{key: folder})
				}
				if folder != name || q.Get("includeTrailingDelimiter") != "true" {
					continue
				}
			}
		}
		if glob == nil || glob.MatchString(name) {
			entries = append(entries, listEntry{key: name, generation: decimalOf(meta["generation"]), meta: meta})
		}
	}
	page, next, aerr := objectPage(entries, q.Get("maxResults"), q.Get("pageToken"))
	if aerr != nil {
		return aerr
	}
	out := map[string]any{"kind": "storage#objects"}
	var items []map[string]any
	var prefixes []string
	for _, e := range page {
		if e.meta == nil {
			prefixes = append(prefixes, e.key)
		} else {
			doc := s.objectDoc(r, b, e.meta)
			withoutHashes(doc)
			items = append(items, doc)
		}
	}
	if len(items) > 0 {
		out["items"] = items
	}
	if len(prefixes) > 0 {
		out["prefixes"] = prefixes
	}
	if next != "" {
		out["nextPageToken"] = next
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// objectPage sorts the entries and cuts out one page. The token names the last
// entry given, so an object deleted between two pages costs nothing.
func objectPage(entries []listEntry, maxResults, token string) (page []listEntry, next string, aerr *apiError) {
	limit := listPage
	if maxResults != "" {
		n, err := strconv.Atoi(maxResults)
		if err != nil || n < 0 {
			return nil, "", badRequest("Invalid value %q for maxResults", maxResults)
		}
		if n > 0 && n < limit {
			limit = n
		}
	}
	// A prefix sorts before the object of the same name.
	before := func(a, b listEntry) bool {
		if a.key != b.key {
			return a.key < b.key
		}
		return a.generation < b.generation
	}
	sort.SliceStable(entries, func(i, j int) bool { return before(entries[i], entries[j]) })
	if token != "" {
		raw, err := base64.RawURLEncoding.DecodeString(token)
		gen, key, ok := strings.Cut(string(raw), " ")
		n, nerr := strconv.ParseInt(gen, 10, 64)
		if err != nil || !ok || nerr != nil {
			return nil, "", badRequest("Invalid value for pageToken")
		}
		last := listEntry{key: key, generation: n}
		entries = entries[sort.Search(len(entries), func(i int) bool { return before(last, entries[i]) }):]
	}
	if len(entries) > limit {
		last := entries[limit-1]
		next = base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(last.generation, 10) + " " + last.key))
		entries = entries[:limit]
	}
	return entries, next, nil
}

// globPattern turns a matchGlob into a regular expression.
func globPattern(glob string) (*regexp.Regexp, bool) {
	var b strings.Builder
	b.WriteString("^")
	depth := 0
	for i := 0; i < len(glob); i++ {
		c := glob[i]
		switch {
		case strings.HasPrefix(glob[i:], "**/") && (i == 0 || glob[i-1] == '/'):
			b.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(glob[i:], "**"):
			b.WriteString(".*")
			i++
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		case c == '\\' && i+1 < len(glob):
			i++
			b.WriteString(regexp.QuoteMeta(glob[i : i+1]))
		case c == '[':
			end := strings.IndexByte(glob[i:], ']')
			if end < 2 {
				return nil, false
			}
			class := glob[i+1 : i+end]
			negate := class[0] == '!' || class[0] == '^'
			if negate {
				class = class[1:]
			}
			class = strings.NewReplacer(`\`, `\\`, `[`, `\[`, `^`, `\^`).Replace(class)
			b.WriteString("[")
			if negate {
				b.WriteString("^")
			}
			b.WriteString(class + "]")
			i += end
		case c == '{':
			depth++
			b.WriteString("(?:")
		case c == '}' && depth > 0:
			depth--
			b.WriteString(")")
		case c == ',' && depth > 0:
			b.WriteString("|")
		default:
			b.WriteString(regexp.QuoteMeta(glob[i : i+1]))
		}
	}
	re, err := regexp.Compile("(?s)" + b.String() + "$")
	return re, err == nil && depth == 0
}
