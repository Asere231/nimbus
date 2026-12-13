package aws

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/Asere231/nimbus/internal/datadir"
	"github.com/Asere231/nimbus/internal/fsname"
)

// Getting an object's HISTORY onto a disk, and back off it.
//
// The layout is deliberately conservative: the current version keeps the
// plain "{bucket}/{key}" path it has always had, and noncurrent versions
// sit beside it as "{key}.v0%", "{key}.v1%", in history order. So a data
// directory written before versioning existed loads unchanged, and a
// bucket with one version of everything -- which is every bucket until
// somebody turns versioning on -- is byte-for-byte what it was.
//
// A whole key is rewritten on every change rather than appended to. That
// is more work than it needs to be and it is the only way to keep the
// ordinals meaningful after a version in the middle is deleted, which is
// what a client emptying a versioned bucket does over and over.

// pathFor keeps the key's own shape on disk, so "img/logo.svg" is a file in
// a directory rather than a file with a slash in its name. A key that tries
// to climb out with ".." is refused by cleanKey before it ever gets here.
//
// The name goes through fsname.Encode, which is the identity for an ordinary
// lowercase key and escapes what a filesystem cannot hold. Without it, NTFS
// and APFS -- both case-insensitive by default -- merged two keys differing
// only in case onto one file, ":" opened an alternate data stream, and "?",
// "*" and "|" failed the write entirely. See internal/fsname.
func (s *objectStore) pathFor(bucket, key string) string {
	return filepath.Join(s.dir, fsname.Encode(bucket), filepath.FromSlash(fsname.Encode(key)))
}

// hashedSuffix ends the name of a file that could not have its key's own.
//
// S3 keys are flat and a filesystem is not: "a" and "a/b" are two objects, and
// "a" cannot be both a file and a directory. Nor can a name pass 255 bytes,
// where a key may have 1,024. Such an object is kept under a digest of its
// key, in the bucket's own directory, and its metadata file says what the key
// is. The trailing "%" keeps it apart from every encoded key, like metaSuffix.
const hashedSuffix = ".key%"

func (s *objectStore) hashedPathFor(bucket, key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(s.dir, fsname.Encode(bucket), hex.EncodeToString(sum[:])+hashedSuffix)
}

// writeKey persists a key's whole version history, current version last.
// Called with the store's lock held.
func (s *objectStore) writeKey(bucket, key string, versions []storedObject) {
	if s.dir == "" {
		return
	}
	// Both places, because which one a key is in depends on what else was
	// there when it was last written.
	own, hashed := s.pathFor(bucket, key), s.hashedPathFor(bucket, key)
	clearKey(own)
	clearKey(hashed)
	if len(versions) == 0 {
		return
	}
	if writeVersions(own, versions) == nil {
		return
	}
	clearKey(own)
	// A failed write is REPORTED, not swallowed. It used to return quietly,
	// so an object whose name the filesystem refused served perfectly from
	// memory and then was simply gone after a restart, with nothing anywhere
	// saying why. No name is refused twice, so a failure here means something
	// real -- a full disk, a permission -- and is worth saying out loud.
	if err := writeVersions(hashed, versions); err != nil {
		log.Printf("nimbus: could not persist s3://%s/%s: %v", bucket, key, err)
	}
}

// clearKey removes every file of a key, and of that key only: "app.v1" is an
// ordinary key, and its own files begin the way the old versions of "app" do.
// Globbing is safe because fsname.Encode emits only lowercase letters, digits,
// "-", "_", "." and "%XX" -- none of which is a glob metacharacter.
func clearKey(path string) {
	_ = os.Remove(path)
	_ = os.Remove(path + metaSuffix)
	stale, _ := filepath.Glob(path + versionPrefix + "*%")
	for _, p := range stale {
		if ordinalFile.MatchString(p[len(path+versionPrefix):]) {
			_ = os.Remove(p)
		}
	}
}

// ordinalFile is what follows versionPrefix in the name of a version's file
// and of its metadata.
var ordinalFile = regexp.MustCompile(`^[0-9]+%(` + regexp.QuoteMeta(metaSuffix) + `)?$`)

// versionPath is where version i of n is: the last is the current one, and
// keeps the plain name.
func versionPath(path string, i, n int) string {
	if i == n-1 {
		return path
	}
	return path + versionPrefix + strconv.Itoa(i) + "%"
}

func writeVersions(path string, versions []storedObject) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	for i, o := range versions {
		// A delete marker has no bytes, and its file is empty. The sidecar
		// is what says it is a marker.
		p := versionPath(path, i, len(versions))
		if err := os.WriteFile(p, o.data, 0o644); err != nil {
			return err
		}
		if err := writeSidecar(p, o.info); err != nil {
			return err
		}
	}
	return nil
}

// writeSidecar replaces a version's metadata in one step, so that a Nimbus
// killed here leaves the old one rather than half of the new.
func writeSidecar(path string, info objectInfo) error {
	meta, err := json.Marshal(info)
	if err != nil {
		return err
	}
	next := path + ".next" + metaSuffix // load passes over it, like any sidecar
	if err := os.WriteFile(next, meta, 0o644); err != nil {
		_ = os.Remove(next)
		return err
	}
	return os.Rename(next, path+metaSuffix)
}

// writeInfo persists a change to one version's metadata, leaving its bytes
// alone. Called with the store's lock held.
func (s *objectStore) writeInfo(bucket, key string, versions []storedObject, i int) {
	if s.dir == "" {
		return
	}
	path := s.pathFor(bucket, key)
	if _, err := os.Stat(s.hashedPathFor(bucket, key)); err == nil {
		path = s.hashedPathFor(bucket, key)
	}
	if err := writeSidecar(versionPath(path, i, len(versions)), versions[i].info); err != nil {
		log.Printf("nimbus: could not persist metadata for s3://%s/%s: %v", bucket, key, err)
	}
}

// loadedVersion is one file found on disk, with where it belongs in the
// history. ordinal is -1 for the current version, whose file has no suffix.
type loadedVersion struct {
	ordinal int
	object  storedObject
}

// load reads everything back off disk at startup.
func (s *objectStore) load() {
	if s.dir == "" {
		return
	}
	// Before anything is read: make the on-disk spelling unambiguous, or
	// the walk below decides a legacy/encoded collision by lexical order.
	s.reconcileLegacyNames()

	s.mu.Lock()
	defer s.mu.Unlock()

	ignored := 0
	found := map[string]map[string][]loadedVersion{}
	_ = filepath.WalkDir(s.dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(path, metaSuffix) {
			return nil
		}
		rel, err := filepath.Rel(s.dir, path)
		if err != nil {
			return nil
		}
		parts := strings.SplitN(filepath.ToSlash(rel), "/", 2)
		if len(parts) != 2 {
			ignored++
			return nil
		}
		// The path is an ENCODED name, so the key is what it decodes back
		// to. A file that does not decode is not one we wrote -- something
		// a person dropped in the data directory -- and is skipped rather
		// than loaded under an invented name.
		bucket, ok := fsname.Decode(parts[0])
		if !ok {
			ignored++
			return nil
		}
		encoded, ordinal := splitVersionSuffix(parts[1])
		info := objectInfo{VersionID: nullVersionID}
		meta, err := os.ReadFile(path + metaSuffix)
		described := err == nil && json.Unmarshal(meta, &info) == nil
		key, ok := fsname.Decode(encoded)
		if strings.HasSuffix(encoded, hashedSuffix) {
			// The name is a digest, so only the metadata knows the key.
			key, ok = info.Key, described && info.Key != ""
		}
		if !ok {
			ignored++
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			ignored++
			return nil
		}
		info.Key, info.Size = key, int64(len(data))
		if found[bucket] == nil {
			found[bucket] = map[string][]loadedVersion{}
		}
		found[bucket][key] = append(found[bucket][key],
			loadedVersion{ordinal: ordinal, object: storedObject{info: info, data: data}})
		return nil
	})

	for bucket, keys := range found {
		s.mem[bucket] = map[string][]storedObject{}
		for key, vs := range keys {
			// Oldest first, with the unsuffixed file -- the current
			// version -- last. Sorting on the ordinal rather than on
			// LastModified for the reason the slice exists at all: two
			// versions of one key can share a second.
			sort.SliceStable(vs, func(i, j int) bool {
				if vs[i].ordinal == -1 {
					return false
				}
				if vs[j].ordinal == -1 {
					return true
				}
				return vs[i].ordinal < vs[j].ordinal
			})
			out := make([]storedObject, 0, len(vs))
			for _, v := range vs {
				out = append(out, v.object)
			}
			s.mem[bucket][key] = out
		}
	}
	datadir.ReportIgnored("s3", s.dir, ignored)
}

// splitVersionSuffix separates an encoded key from a ".v{n}%" suffix,
// returning -1 for a path that has none -- the current version.
//
// Safe because an encoded name never ENDS in "%": fsname.Encode only ever
// emits "%" followed by two hex digits. So a trailing "%" was appended
// here, and nothing a client can name will be mistaken for one.
func splitVersionSuffix(encoded string) (string, int) {
	if !strings.HasSuffix(encoded, "%") {
		return encoded, -1
	}
	trimmed := strings.TrimSuffix(encoded, "%")
	i := strings.LastIndex(trimmed, versionPrefix)
	if i < 0 {
		return encoded, -1
	}
	n, err := strconv.Atoi(trimmed[i+len(versionPrefix):])
	if err != nil {
		return encoded, -1
	}
	return trimmed[:i], n
}

// cleanKey refuses a key that would escape the bucket's directory.
//
// Nothing a client sends is trusted with a path. "../../etc/passwd" is a
// legal S3 key -- S3 stores it flat and it means nothing -- but written
// through filepath.Join it would leave the data directory entirely.
// A key knows only "/", so anything the HOST filesystem would read as a
// separator has to be refused here, while it is still just a character.
// `a\..\..\x` is one harmless segment to a "/"-split check and three
// levels up to filepath.Join on Windows; "C:/x" is an ordinary name on Unix
// and absolute on Windows. Judging the key by S3's own rules makes the same
// request refused on every machine, which is what a client's key deserves.
func cleanKey(key string) (string, bool) {
	if key == "" || strings.HasPrefix(key, "/") || strings.Contains(key, `\`) {
		return "", false
	}
	// A single letter then a colon, at the end of the first segment: a
	// Windows drive. Narrow, because a colon elsewhere is a legal character
	// in a key -- a timestamp has two of them.
	if len(key) >= 2 && key[1] == ':' && isASCIILetter(key[0]) &&
		(len(key) == 2 || key[2] == '/') {
		return "", false
	}
	for _, part := range strings.Split(key, "/") {
		if part == ".." {
			return "", false
		}
	}
	return key, true
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// reconcileLegacyNames makes the on-disk spelling of every file canonical,
// BEFORE load reads any of it.
//
// A path written before internal/fsname existed decodes to itself, which is
// deliberately what lets an old data directory load unchanged. The price is
// that a legacy path and an encoded one can decode to the SAME name, and
// load recovers a key from the path -- so "Readme.txt" and "%52eadme.txt"
// arrive as two versions of one key, both carrying ordinal -1, which means
// "unsuffixed, so this is the current version". There is no rule for two
// current versions and the sort is stable, so the winner is whichever
// filepath.WalkDir reached last. It walks in lexical order and "%" (0x25)
// sorts before "R" (0x52), so the LEGACY file wins: a write made after the
// upgrade lands on the encoded name and the next start serves the bytes it
// replaced, with the newer ones still sitting on disk.
//
// So there are two cases and they want opposite things:
//
//   - A legacy file with an encoded twin is STALE -- the twin is where
//     every write since the upgrade has gone. Remove it.
//   - A legacy file with no twin is the ONLY copy, and nothing is wrong
//     with it yet. Rename it, which is the upgrade happening once while
//     there is still no question which copy is current. Leaving it is what
//     lets the first case form later.
//
// Deciding on the WHOLE relative path covers a legacy bucket DIRECTORY too
// ("OldBucket" beside "%4fld%42ucket" collides the same way), without
// needing a separate rule for merging directories: a file is simply moved to
// where its canonical path says it belongs, and emptied legacy directories
// are pruned afterwards.
//
// Nothing here is a safety check. A path that does not decode is left
// completely alone -- load counts it as a file Nimbus did not write and says
// so, which is the right answer for something a person dropped in the data
// directory and not an invitation to rename it.
func (s *objectStore) reconcileLegacyNames() (migrated, removed int) {
	type action struct{ from, to string }
	var actions []action
	var stale []string

	_ = filepath.WalkDir(s.dir, func(path string, d os.DirEntry, err error) error {
		// The sidecar travels with its data file rather than being
		// considered on its own, or a rename would separate them.
		if err != nil || d.IsDir() || strings.HasSuffix(path, metaSuffix) {
			return nil
		}
		rel, err := filepath.Rel(s.dir, path)
		if err != nil {
			return nil
		}
		slashed := filepath.ToSlash(rel)
		parts := strings.SplitN(slashed, "/", 2)
		if len(parts) != 2 {
			return nil // no bucket segment: not ours, and load will say so
		}
		bucket, ok := fsname.Canonical(parts[0])
		if !ok {
			return nil
		}
		// The version suffix is appended by this package and is not part of
		// any name, so it is carried across untouched.
		stem, _ := splitVersionSuffix(parts[1])
		suffix := parts[1][len(stem):]
		key, ok := fsname.Canonical(stem)
		if !ok {
			return nil
		}
		want := bucket + "/" + key + suffix
		if want == slashed {
			return nil
		}
		target := filepath.Join(s.dir, filepath.FromSlash(want))
		if _, err := os.Stat(target); err == nil {
			stale = append(stale, path)
			return nil
		}
		actions = append(actions, action{from: path, to: target})
		return nil
	})

	// Applied after the walk, not during it: renaming a file into a
	// directory the walk has yet to reach would have it visited twice.
	for _, a := range actions {
		if err := os.MkdirAll(filepath.Dir(a.to), 0o755); err != nil {
			continue
		}
		if err := os.Rename(a.from, a.to); err != nil {
			continue
		}
		_ = os.Rename(a.from+metaSuffix, a.to+metaSuffix)
		migrated++
		log.Printf("nimbus: s3: migrated %s to its encoded name %s",
			relOrPath(s.dir, a.from), relOrPath(s.dir, a.to))
	}
	for _, p := range stale {
		if err := os.Remove(p); err != nil {
			continue
		}
		_ = os.Remove(p + metaSuffix)
		removed++
		log.Printf("nimbus: s3: removed %s, superseded by its encoded name",
			relOrPath(s.dir, p))
	}
	if migrated > 0 || removed > 0 {
		pruneEmptyDirs(s.dir)
	}
	return migrated, removed
}

// relOrPath names a file the way somebody looking for it would, relative to
// the data directory, falling back to the full path rather than to nothing.
func relOrPath(dir, path string) string {
	if rel, err := filepath.Rel(dir, path); err == nil {
		return filepath.ToSlash(rel)
	}
	return path
}

// pruneEmptyDirs removes directories a migration emptied, deepest first, so
// a legacy bucket directory does not linger looking like a bucket.
func pruneEmptyDirs(root string) {
	var dirs []string
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() && path != root {
			dirs = append(dirs, path)
		}
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		entries, err := os.ReadDir(dirs[i])
		if err == nil && len(entries) == 0 {
			_ = os.Remove(dirs[i])
		}
	}
}
