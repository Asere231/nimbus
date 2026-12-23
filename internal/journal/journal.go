// Package journal keeps a thing's state as a file of changes, one JSON line
// each, so that a change costs one short write however much is kept. The file
// is rewritten when it opens and when most of it is about things since gone.
package journal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
)

// File is one journal. A nil File keeps nothing, which is what Nimbus without
// --persist has. The caller holds a lock of its own.
type File struct {
	path  string
	f     io.WriteCloser
	lines int
	bad   bool // said once
	// short is that a change is missing from the file, which is therefore
	// due to be written again.
	short bool
}

// Open calls load with each line of path, in order, and is then ready to be
// added to. A line cut short by a kill is the last one and is dropped.
func Open(path string, load func(line []byte)) *File {
	j := &File{path: path}
	if old, err := os.Open(path); err == nil {
		r, whole := bufio.NewReader(old), int64(0)
		for {
			line, err := r.ReadBytes('\n')
			if err == nil {
				whole += int64(len(line))
				j.lines++
				if json.Valid(line) {
					load(line)
				}
			} else if len(line) > 0 { // or the next change would be joined to it
				_ = os.Truncate(path, whole)
			}
			if err != nil {
				if err != io.EOF {
					log.Printf("reading %s: %v", path, err)
				}
				break
			}
		}
		_ = old.Close()
	}
	return j
}

// Add appends changes. They are in the file when it returns.
func (j *File) Add(changes ...any) {
	if j == nil || len(changes) == 0 {
		return
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	for _, c := range changes {
		_ = enc.Encode(c)
	}
	if j.f == nil {
		err := os.MkdirAll(filepath.Dir(j.path), 0o755)
		if err == nil {
			j.f, err = os.OpenFile(j.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		}
		if err != nil {
			j.failed(err)
			return
		}
	}
	if n, err := j.f.Write(b.Bytes()); err != nil {
		j.failed(err)
		// The part that was written goes, or the next change would be joined
		// to it and be lost as well.
		if st, serr := os.Stat(j.path); n > 0 && serr == nil {
			_ = os.Truncate(j.path, st.Size()-int64(n))
		}
		return
	}
	j.lines += len(changes)
}

func (j *File) failed(err error) {
	if !j.bad {
		log.Printf("writing %s: %v", j.path, err)
	}
	j.bad, j.short = true, true
}

// Stale reports that the file is mostly about what is gone, given how many
// lines what is left would take, or that it misses a change.
func (j *File) Stale(live int) bool { return j != nil && (j.short || j.lines > 1000+4*live) }

// Rewrite replaces the file with these lines.
func (j *File) Rewrite(state ...any) {
	if j == nil {
		return
	}
	old := j.path
	j.Close()
	tmp := &File{path: old + ".tmp"}
	_ = os.Remove(tmp.path)
	tmp.Add(state...)
	tmp.Close()
	if tmp.bad {
		_ = os.Remove(tmp.path)
		return
	}
	if len(state) == 0 {
		_ = os.Remove(old)
	} else if err := os.Rename(tmp.path, old); err != nil {
		j.failed(err)
		return
	}
	j.lines, j.bad, j.short = len(state), false, false
}

func (j *File) Close() {
	if j != nil && j.f != nil {
		_ = j.f.Close()
		j.f = nil
	}
}

// Remove deletes the file.
func (j *File) Remove() {
	if j != nil {
		j.Close()
		_ = os.Remove(j.path)
		j.lines = 0
	}
}
