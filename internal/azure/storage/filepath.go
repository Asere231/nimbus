package storage

import (
	"net/http"
	"strconv"
	"strings"
)

// reservedNames may not name a directory or a file, in any case. They are the
// DOS device names, which a Windows client could not open.
var reservedNames = map[string]bool{"prn": true, "aux": true, "nul": true, "con": true, "clock$": true, ".": true, "..": true}

func init() {
	for i := 1; i <= 9; i++ {
		reservedNames["lpt"+strconv.Itoa(i)] = true
		reservedNames["com"+strconv.Itoa(i)] = true
	}
}

// filePath turns the part of a URL after the share into the path it names.
//
// Windows cannot hold a name that ends in a dot, so a trailing dot is dropped
// from every part unless the request asks to keep it.
func filePath(raw, keepDots string) string {
	raw = strings.Trim(raw, "/")
	if raw == "" || strings.EqualFold(keepDots, "true") {
		return raw
	}
	parts := strings.Split(raw, "/")
	for i, p := range parts {
		if t := strings.TrimRight(p, "."); t != "" {
			parts[i] = t
		}
	}
	return strings.Join(parts, "/")
}

// goodFilePath checks a path against Microsoft's naming rules (naming and
// referencing shares, directories, files, and metadata, read 2026-12-19).
func goodFilePath(w http.ResponseWriter, path string) bool {
	if path == "" {
		return true
	}
	parts := strings.Split(path, "/")
	if len(path) > 2048 || len(parts) > 250 {
		WriteError(w, 400, "InvalidFileOrDirectoryPathName",
			"A path may have 2,048 characters and 250 subdirectories at most.")
		return false
	}
	for _, p := range parts {
		bad := ""
		switch {
		case p == "":
			bad = "has an empty part"
		case len([]rune(p)) > 255:
			bad = "has a part longer than 255 characters"
		case reservedNames[strings.ToLower(p)]:
			bad = "uses the reserved name " + p
		case strings.ContainsAny(p, `"\:|<>*?`):
			bad = `contains one of the characters " \ : | < > * ?`
		case strings.IndexFunc(p, func(c rune) bool { return c < 0x20 }) >= 0:
			bad = "contains a control character"
		}
		if bad != "" {
			WriteError(w, 400, "InvalidResourceName", "The path "+strconv.Quote(path)+" "+bad+".")
			return false
		}
	}
	return true
}

// goodShareName is the DNS rule: 3 to 63 lower-case letters, digits and single
// hyphens, with a letter or digit at each end.
func goodShareName(n string) bool {
	if len(n) < 3 || len(n) > 63 || strings.Contains(n, "--") || n[0] == '-' || n[len(n)-1] == '-' {
		return false
	}
	for _, c := range n {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}
