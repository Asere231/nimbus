// Package datadirtest looks through a data directory for something that should
// be gone, or that should be there.
package datadirtest

import (
	"bytes"
	"encoding/base64"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Holding is the files under dir with mark in their name or in their bytes,
// as it is or in base64, which is how several stores write a client's bytes.
func Holding(t *testing.T, dir, mark string) []string {
	t.Helper()
	var out []string
	in := func(raw []byte) bool {
		if bytes.Contains(raw, []byte(mark)) {
			return true
		}
		// Base64 of the mark at each of the three places it may start.
		for lead := range 3 {
			enc := base64.RawStdEncoding.EncodeToString([]byte(strings.Repeat("x", lead) + mark))
			if bytes.Contains(raw, []byte(enc[4:len(enc)-4])) {
				return true
			}
		}
		return false
	}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		if err == nil && (strings.Contains(d.Name(), mark) || in(raw)) {
			rel, _ := filepath.Rel(dir, path)
			out = append(out, rel)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
