package datadir

import (
	"os"
	"path/filepath"
)

// KeepOnly removes from a store's directory every entry that is not in names.
// It is for a Reset, which leaves nothing of a resource that is gone: also not
// a file whose owner went before anything removed it, which no store has in
// memory and which would come back with the next resource of the name.
func KeepOnly(dir string, names map[string]bool) {
	if dir == "" {
		return
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !names[e.Name()] {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}
