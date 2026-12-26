package gcp

import (
	"crypto/md5"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/authz"
	"github.com/Asere231/nimbus/internal/datadir"
	"github.com/Asere231/nimbus/internal/fsname"
)

// Where object bytes live.
//
// On disk under {DataDir}/gcs when --persist is on, in memory otherwise --
// the third time this choice has been made, after Azure's blobs and S3's
// objects, and for the same reason both times before: an emulator that
// forgets your uploads on restart is a worse tool, and one that writes to
// disk unasked is a ruder one.
//
// A name is NOT a path. "img/logo.svg" is one flat key that happens to
// contain a slash, and "../../etc/passwd" is a legal key too -- so a name
// is hashed into a filename rather than joined onto the directory. S3
// learned this with cleanKey; hashing is the simpler answer and also deals
// with the case sensitivity that a file system may not have.

// maxObject bounds a single upload. Large enough for anything a local
// example does, small enough that a runaway client cannot fill the disk.
const maxObject = 512 << 20

// objectStore holds every bucket's objects, each as its GENERATIONS.
//
// The value is a slice, OLDEST FIRST. At most one generation is LIVE --
// the one with no "timeDeleted" -- and it is the last if it is there at
// all. GCS has no delete marker: a delete against a versioned bucket
// ARCHIVES the live generation by stamping timeDeleted on it, and the
// object then reads 404 while its history is still listable with
// ?versions=true. That is a genuinely different model from S3's, which
// lays a marker over the history as a new version, and it is the kind of
// difference this project exists to show.
type objectStore struct {
	mu  sync.RWMutex
	dir string // empty = memory only
	// bucket -> name -> generations, oldest first
	data map[string]map[string][]storedObject
	// resumable upload sessions, by upload id
	uploads map[string]*uploadSession
	// events wait here until the lock is gone; see deliver.
	events []objectEvent
	notify func(objectEvent)

	// lastGen is the highest generation this store has ever ISSUED, which
	// is not the same as the highest it still holds: deleting the newest
	// generation must not let the next write reuse its number, because a
	// client uses the generation for if-generation-match and two different
	// objects comparing equal is the one thing it cannot survive. Seeded
	// from disk on load, so a restart cannot reuse one either. Found by a
	// test, after a comment claiming the opposite.
	lastGen int64
}

type storedObject struct {
	meta map[string]any
	data []byte
}

type uploadSession struct {
	mu     sync.Mutex // one request at a time
	bucket string
	name   string
	meta   map[string]any
	data   []byte
	total  int64 // -1 while the client has not said
	when   preconditions
	by     authz.Principal // who began it
	owner  string
	seal   objectSeal
	done   map[string]any // the object, once it is stored
}

func newObjectStore(dataDir string) *objectStore {
	s := &objectStore{
		data:    map[string]map[string][]storedObject{},
		uploads: map[string]*uploadSession{},
	}
	if dataDir != "" {
		s.dir = filepath.Join(dataDir, "gcs")
		_ = os.MkdirAll(s.dir, 0o755)
	}
	return s
}

// put writes a new live version. check sees the live version it replaces, nil
// for none, inside the lock that writes.
//
// The version in its way is archived in a bucket with versioning, kept for a
// while in one with a soft delete policy, and otherwise gone; a hold or a
// retention that forbids it refuses the write.
func (s *objectStore) put(b bucketRules, name string, data []byte, meta map[string]any, check func(live map[string]any) *apiError) (map[string]any, *apiError) {
	defer s.deliver()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.putLocked(b, name, data, meta, check)
}

func (s *objectStore) putLocked(b bucketRules, name string, data []byte, meta map[string]any, check func(live map[string]any) *apiError) (map[string]any, *apiError) {
	now := time.Now()
	gens := s.data[b.name][name]
	if check != nil {
		if aerr := check(liveMeta(gens)); aerr != nil {
			return nil, aerr
		}
	}

	doc := map[string]any{}
	for k, v := range meta {
		if v != nil && writableObjectField(k) {
			doc[k] = v
		}
	}
	if aerr := checkStorageClass(str(doc["storageClass"])); aerr != nil {
		return nil, aerr
	}
	if b.defaultHold && doc["eventBasedHold"] == nil && doc["retention"] == nil {
		doc["eventBasedHold"] = true
	}
	doc["name"] = name
	if aerr := b.changeRetention(nil, doc, false, now); aerr != nil {
		return nil, aerr
	}
	if aerr := checkDigests(meta, data); aerr != nil {
		return nil, aerr
	}

	before := gens
	gens, aerr := b.retire(gens, now)
	if aerr != nil {
		return nil, aerr
	}
	sum := md5.Sum(data)
	generation := strconv.FormatInt(s.nextGeneration(gens), 10)
	doc["kind"] = "storage#object"
	doc["bucket"] = b.name
	doc["id"] = b.name + "/" + name + "/" + generation
	doc["selfLink"] = b.link + "/o/" + url.PathEscape(name)
	doc["mediaLink"] = b.link + "/o/" + url.PathEscape(name) + "?alt=media"
	doc["generation"] = generation
	doc["metageneration"] = "1"
	doc["size"] = strconv.Itoa(len(data))
	doc["md5Hash"] = base64MD5(sum[:])
	doc["crc32c"] = crc32cBase64(data)
	doc["etag"] = etagOf(b.name + "/" + name + "/" + generation)
	doc["storageClass"] = orDefaultString(str(doc["storageClass"]), orDefaultString(b.storageClass, "STANDARD"))
	at := now.UTC().Format("2006-01-02T15:04:05.000Z")
	for _, field := range []string{"timeCreated", "updated", "timeStorageClassUpdated", "timeFinalized"} {
		doc[field] = at
	}
	if str(doc["contentType"]) == "" {
		doc["contentType"] = "application/octet-stream"
	}
	delete(doc, "acl")
	if !b.uniform {
		doc["acl"] = b.aclFor(meta["acl"])
	}
	if b.owner != "" {
		doc[objectOwner] = b.owner
	}
	if b.components > 0 {
		// The service cannot compute the md5 of a composed object, and a
		// client that finds one compares it.
		doc["componentCount"] = b.components
		delete(doc, "md5Hash")
	}
	b.seal.onto(doc)
	event := objectEvent{kind: eventFinalize, meta: doc}
	if live := liveMeta(before); live != nil {
		event.other = str(live["generation"])
		s.emit(objectEvent{kind: goneKind(b), meta: with(live, "timeDeleted", at), other: generation})
	}
	s.emit(event)

	if s.data[b.name] == nil {
		s.data[b.name] = map[string][]storedObject{}
	}
	s.data[b.name][name] = append(gens, storedObject{meta: doc, data: data})
	s.flush(b.name, name)
	return doc, nil
}

// retire takes the live version out of the way: archived, soft-deleted or
// gone. It answers a new slice and leaves the one it was given alone, so a
// refusal later changes nothing.
func (b bucketRules) retire(gens []storedObject, now time.Time) ([]storedObject, *apiError) {
	i := liveIndex(gens)
	if i < 0 {
		return gens, nil
	}
	if b.versioned {
		// Retention does not stop a version being made noncurrent
		// (docs.cloud.google.com/storage/docs/bucket-lock); a hold does.
		unretained := b
		unretained.retention = 0
		live := cloneMap(gens[i].meta)
		delete(live, "retention")
		if aerr := unretained.mayRemove(live, now); aerr != nil {
			return nil, aerr
		}
		out := append([]storedObject{}, gens...)
		out[i].meta = with(gens[i].meta, "timeDeleted", now.UTC().Format("2006-01-02T15:04:05.000Z"))
		return out, nil
	}
	return b.remove(gens, i, now)
}

// remove takes one version away for good, or for as long as the bucket's soft
// delete policy says.
func (b bucketRules) remove(gens []storedObject, i int, now time.Time) ([]storedObject, *apiError) {
	if aerr := b.mayRemove(gens[i].meta, now); aerr != nil {
		return nil, aerr
	}
	if b.softDelete <= 0 {
		return append(append([]storedObject{}, gens[:i]...), gens[i+1:]...), nil
	}
	out := append([]storedObject{}, gens...)
	meta := with(gens[i].meta, "softDeleteTime", now.UTC().Format("2006-01-02T15:04:05.000Z"))
	meta["hardDeleteTime"] = now.Add(b.softDelete).UTC().Format("2006-01-02T15:04:05.000Z")
	out[i].meta = meta
	return out, nil
}

// with is a copy of a document with one field more. A stored document is
// never changed in place, because a response may still be reading it.
func with(doc map[string]any, field string, value any) map[string]any {
	out := cloneMap(doc)
	out[field] = value
	return out
}

func liveMeta(gens []storedObject) map[string]any {
	if i := liveIndex(gens); i >= 0 {
		return gens[i].meta
	}
	return nil
}

// writableObjectField reports what a client may say about an object
// (docs.cloud.google.com/storage/docs/json_api/v1/objects/insert, read
// 2026-12-24). The rest is the service's to say.
func writableObjectField(field string) bool {
	switch field {
	case "acl", "cacheControl", "contentDisposition", "contentEncoding", "contentLanguage", "contentType",
		"contexts", "customTime", "eventBasedHold", "metadata", "retention", "storageClass", "temporaryHold":
		return true
	}
	return false
}

func checkStorageClass(class string) *apiError {
	switch class {
	case "", "STANDARD", "NEARLINE", "COLDLINE", "ARCHIVE", "MULTI_REGIONAL", "REGIONAL", "DURABLE_REDUCED_AVAILABILITY":
		return nil
	}
	return badRequest("The storage class %s does not exist", class)
}

// checkDigests refuses an upload whose bytes are not the ones the client says
// it sent.
func checkDigests(meta map[string]any, data []byte) *apiError {
	sum := md5.Sum(data)
	if want := str(meta["md5Hash"]); want != "" && want != base64MD5(sum[:]) {
		return badRequest("Provided MD5 hash \"%s\" doesn't match calculated MD5 hash \"%s\".", want, base64MD5(sum[:]))
	}
	if want := str(meta["crc32c"]); want != "" && want != crc32cBase64(data) {
		return badRequest("Provided CRC32C \"%s\" doesn't match calculated CRC32C \"%s\".", want, crc32cBase64(data))
	}
	return nil
}

// liveIndex is where the live generation sits, or -1 if the object has
// been deleted and only archived generations remain. At most one is ever
// live, which is what makes "the object" a well-defined thing to GET.
func liveIndex(gens []storedObject) int {
	for i := len(gens) - 1; i >= 0; i-- {
		if gens[i].meta["timeDeleted"] == nil && !softDeleted(gens[i].meta) {
			return i
		}
	}
	return -1
}

// nextGeneration issues a generation nothing has had. Called with the lock
// held.
func (s *objectStore) nextGeneration(gens []storedObject) int64 {
	next := s.lastGen
	if h := highestGeneration(gens); h > next {
		next = h
	}
	next++
	s.lastGen = next
	return next
}

func highestGeneration(gens []storedObject) int64 {
	var highest int64
	for _, o := range gens {
		if n, err := strconv.ParseInt(str(o.meta["generation"]), 10, 64); err == nil && n > highest {
			highest = n
		}
	}
	return highest
}

// get is the live generation, which is what a request naming no generation
// asks for. An object whose generations are all archived is NOT found,
// which is how a deleted object reads while its history is still listable.
func (s *objectStore) get(bucket, name string) ([]byte, map[string]any, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	gens := s.data[bucket][name]
	i := liveIndex(gens)
	if i < 0 {
		return nil, nil, false
	}
	return gens[i].data, gens[i].meta, true
}

// getGeneration is one named generation, live or archived.
func (s *objectStore) getGeneration(bucket, name, generation string) ([]byte, map[string]any, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, o := range s.data[bucket][name] {
		if str(o.meta["generation"]) == generation && !softDeleted(o.meta) {
			return o.data, o.meta, true
		}
	}
	return nil, nil, false
}

// version is the live version, or the generation named.
func (s *objectStore) version(bucket, name, generation string) ([]byte, map[string]any, bool) {
	if generation == "" {
		return s.get(bucket, name)
	}
	return s.getGeneration(bucket, name, generation)
}

func (s *objectStore) meta(bucket, name string) (map[string]any, bool) {
	_, doc, ok := s.get(bucket, name)
	return doc, ok
}

// generations is every generation of every object in a bucket, objects in
// name order and generations oldest first -- which is the order GCS lists
// them in with versions=true.
func (s *objectStore) generations(bucket string, soft bool) []map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []map[string]any{}
	for _, name := range sortedNames(s.namesLocked(bucket)) {
		for _, o := range s.data[bucket][name] {
			if softDeleted(o.meta) == soft {
				out = append(out, o.meta)
			}
		}
	}
	return out
}

// change replaces one version's document with what fn answers. generation ""
// is the live version.
func (s *objectStore) change(bucket, name, generation string, fn func(meta map[string]any) (map[string]any, *apiError)) (map[string]any, *apiError) {
	defer s.deliver()
	s.mu.Lock()
	defer s.mu.Unlock()
	gens := s.data[bucket][name]
	i := findGeneration(gens, generation)
	if i < 0 {
		return nil, noSuchObject(bucket, name)
	}
	next, aerr := fn(gens[i].meta)
	if aerr != nil {
		return nil, aerr
	}
	out := append([]storedObject{}, gens...)
	out[i].meta = next
	s.data[bucket][name] = out
	s.flush(bucket, name)
	s.emit(objectEvent{kind: eventMetadata, meta: next})
	return next, nil
}

func findGeneration(gens []storedObject, generation string) int {
	if generation == "" {
		return liveIndex(gens)
	}
	for i, o := range gens {
		if str(o.meta["generation"]) == generation && !softDeleted(o.meta) {
			return i
		}
	}
	return -1
}

func softDeleted(meta map[string]any) bool { return meta["softDeleteTime"] != nil }

func noSuchObject(bucket, name string) *apiError {
	return notFound("No such object: %s/%s", bucket, name)
}

// delete removes the live version, or the one named.
func (s *objectStore) delete(b bucketRules, name, generation string, check func(meta map[string]any) *apiError) *apiError {
	defer s.deliver()
	s.mu.Lock()
	defer s.mu.Unlock()
	gens := s.data[b.name][name]
	i := findGeneration(gens, generation)
	if i < 0 {
		return noSuchObject(b.name, name)
	}
	if check != nil {
		if aerr := check(gens[i].meta); aerr != nil {
			return aerr
		}
	}
	var next []storedObject
	var aerr *apiError
	if generation == "" {
		next, aerr = b.retire(gens, time.Now())
	} else {
		next, aerr = b.remove(gens, i, time.Now())
	}
	if aerr != nil {
		return aerr
	}
	kind := eventDelete
	if generation == "" {
		kind = goneKind(b)
	}
	s.emit(objectEvent{kind: kind, meta: with(gens[i].meta, "timeDeleted", timestamp())})
	s.keep(b.name, name, next)
	return nil
}

func (s *objectStore) keep(bucket, name string, gens []storedObject) {
	if len(gens) == 0 {
		delete(s.data[bucket], name)
	} else {
		s.data[bucket][name] = gens
	}
	s.flush(bucket, name)
}

// restore makes a soft-deleted version live again, as a new generation
// (docs.cloud.google.com/storage/docs/json_api/v1/objects/restore, read
// 2026-12-24).
func (s *objectStore) restore(b bucketRules, name, generation string, keepACL bool, check func(live map[string]any) *apiError) (map[string]any, *apiError) {
	defer s.deliver()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.data[b.name][name] {
		if str(o.meta["generation"]) == generation && softDeleted(o.meta) {
			meta := o.meta
			if !keepACL {
				meta = with(meta, "acl", nil)
			}
			if b.seal = sealOf(meta); b.seal.allowedIn(b) != nil {
				return nil, b.seal.allowedIn(b)
			}
			b.components, _ = strconv.Atoi(asDecimal(meta["componentCount"]))
			return s.putLocked(b, name, o.data, meta, check)
		}
	}
	return nil, noSuchObject(b.name, name)
}

// purge drops what a soft delete policy has kept long enough.
func (s *objectStore) purge(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for bucket, names := range s.data {
		for name, gens := range names {
			var next []storedObject
			for _, o := range gens {
				if t, err := time.Parse(time.RFC3339, str(o.meta["hardDeleteTime"])); err != nil || now.Before(t) {
					next = append(next, o)
				}
			}
			if len(next) != len(gens) {
				s.keep(bucket, name, next)
			}
		}
	}
}

// forget drops everything a deleted bucket still kept.
func (s *objectStore) forget(bucket string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name := range s.data[bucket] {
		s.keep(bucket, name, nil)
	}
	delete(s.data, bucket)
}

// keepOnly removes what every bucket but these held, uploads under way too.
func (s *objectStore) keepOnly(buckets map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	files := map[string]bool{}
	for name := range buckets {
		files[fsname.EncodeFlat(name)] = true
	}
	maps.DeleteFunc(s.data, func(name string, _ map[string][]storedObject) bool { return !buckets[name] })
	maps.DeleteFunc(s.uploads, func(_ string, up *uploadSession) bool { return !buckets[up.bucket] })
	datadir.KeepOnly(s.dir, files)
}

// names is the LIVE objects, which is what an ordinary listing shows. An
// object with nothing but archived generations is absent from it, exactly
// as a deleted one should be.
func (s *objectStore) names(bucket string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.data[bucket]))
	for name, gens := range s.data[bucket] {
		if liveIndex(gens) >= 0 {
			out = append(out, name)
		}
	}
	return out
}

// namesLocked is every name with any generation at all. Called with the
// lock held.
func (s *objectStore) namesLocked(bucket string) []string {
	out := make([]string, 0, len(s.data[bucket]))
	for name := range s.data[bucket] {
		out = append(out, name)
	}
	return out
}

// count is every generation in the bucket, archived ones included.
//
// Archived generations count because GCS refuses to delete a bucket that
// still holds any, and force_destroy depends on being told so: it lists
// with versions=true and deletes each generation by number, so reporting
// the bucket as empty after the live objects were deleted would stop it
// one pass early and the bucket delete would then fail with nothing
// connecting the two.
func (s *objectStore) count(bucket string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, gens := range s.data[bucket] {
		for _, o := range gens {
			if !softDeleted(o.meta) {
				n++
			}
		}
	}
	return n
}

// --- resumable sessions ----------------------------------------------------

func (s *objectStore) newUpload(up *uploadSession) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := hexID(32)
	up.total = -1
	s.uploads[id] = up
	return id
}

func (s *objectStore) upload(id string) *uploadSession {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.uploads[id]
}

func (s *objectStore) finishUpload(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.uploads, id)
}

// --- disk ------------------------------------------------------------------

// pathFor hashes the object's name into a filename. The name is a key, not
// a path: hashing means a slash, a "..", or two names differing only in
// case can never collide or escape the directory.
//
// A generation gets its own file, suffixed "-g{n}". The LIVE generation
// keeps the unsuffixed name it has always had -- which is why a data
// directory written before versioning existed loads unchanged. Nothing
// parses these names back: load reads the bucket, the name and the
// generation out of the metadata, so the filename only has to be unique.
func (s *objectStore) pathFor(bucket, name string) string {
	return filepath.Join(s.dir, fsname.EncodeFlat(bucket), numericID(name)+".obj")
}

func (s *objectStore) pathForGeneration(bucket, name, generation string) string {
	return filepath.Join(s.dir, fsname.EncodeFlat(bucket),
		numericID(name)+"-g"+generation+".obj")
}

func sanitise(name string) string {
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "bucket"
	}
	return b.String()
}

// flush writes an object's whole generation history out, live generation
// in the unsuffixed file. Called with the lock held.
//
// The key is rewritten rather than appended to, because the live
// generation moves: the file that held it a moment ago now holds an
// archived one, and leaving both would load the same generation twice.
func (s *objectStore) flush(bucket, name string) {
	if s.dir == "" {
		return
	}
	base := s.pathFor(bucket, name)
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		return
	}
	// Clear what was there. Globbing is safe because numericID is decimal
	// digits and the bucket directory is sanitised to letters, digits, "-"
	// and "_" -- so no name a client chooses can smuggle in a glob
	// metacharacter.
	for _, p := range globOf(base, strings.TrimSuffix(base, ".obj")+"-g*.obj") {
		_ = os.Remove(p)
		_ = os.Remove(p + ".json")
	}
	gens := s.data[bucket][name]
	live := liveIndex(gens)
	for i, o := range gens {
		path := base
		if i != live {
			path = s.pathForGeneration(bucket, name, str(o.meta["generation"]))
		}
		_ = os.WriteFile(path, o.data, 0o644)
		if meta, err := json.Marshal(o.meta); err == nil {
			_ = os.WriteFile(path+".json", meta, 0o644)
		}
	}
}

// globOf is the files a key owns: the unsuffixed one and every "-g{n}" one.
func globOf(base, pattern string) []string {
	out := []string{base}
	matches, _ := filepath.Glob(pattern)
	return append(out, matches...)
}

// load reads every object back, so a restart with --persist still has them.
func (s *objectStore) load() {
	if s.dir == "" {
		return
	}
	buckets, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ignored := 0
	// Files under the directory name an older Nimbus used, which left out
	// every dot: "my.bucket" and "mybucket" shared one directory, and an
	// object of one name in both was one file.
	var moved [][3]string
	for _, b := range buckets {
		if !b.IsDir() {
			ignored++
			continue
		}
		files, err := os.ReadDir(filepath.Join(s.dir, b.Name()))
		if err != nil {
			ignored++
			continue
		}
		for _, f := range files {
			// An object is a metadata file and a content file beside it.
			// The content file is reached from the metadata, so it is not
			// an orphan on its own account -- only a .json with nothing
			// behind it, or a file that is neither, is unaccounted for.
			if !strings.HasSuffix(f.Name(), ".json") {
				if _, err := os.Stat(filepath.Join(s.dir, b.Name(), f.Name()+".json")); err != nil {
					ignored++
				}
				continue
			}
			metaPath := filepath.Join(s.dir, b.Name(), f.Name())
			raw, err := os.ReadFile(metaPath)
			if err != nil {
				ignored++
				continue
			}
			var meta map[string]any
			if json.Unmarshal(raw, &meta) != nil {
				ignored++
				continue
			}
			data, err := os.ReadFile(strings.TrimSuffix(metaPath, ".json"))
			if err != nil {
				ignored++
				continue
			}
			// The bucket comes from the METADATA, not from the directory
			// name: the directory is a sanitised version and cannot be
			// turned back into the real name.
			bucket, name := str(meta["bucket"]), str(meta["name"])
			if bucket == "" || name == "" {
				ignored++
				continue
			}
			if s.data[bucket] == nil {
				s.data[bucket] = map[string][]storedObject{}
			}
			s.data[bucket][name] = append(s.data[bucket][name],
				storedObject{meta: meta, data: data})
			if b.Name() != fsname.EncodeFlat(bucket) {
				moved = append(moved, [3]string{metaPath, bucket, name})
			}
		}
	}
	// Oldest generation first, which is the order every reader assumes --
	// recovered from the generation NUMBER rather than from the filename or
	// a timestamp, because the number is the thing a client orders by and
	// the directory hands files back in whatever order it likes.
	for _, names := range s.data {
		for _, gens := range names {
			if h := highestGeneration(gens); h > s.lastGen {
				s.lastGen = h
			}
			sort.SliceStable(gens, func(i, j int) bool {
				a, _ := strconv.ParseInt(str(gens[i].meta["generation"]), 10, 64)
				b, _ := strconv.ParseInt(str(gens[j].meta["generation"]), 10, 64)
				return a < b
			})
		}
	}
	for _, m := range moved {
		s.flush(m[1], m[2])
		_ = os.Remove(m[0])
		_ = os.Remove(strings.TrimSuffix(m[0], ".json"))
	}
	datadir.ReportIgnored("cloud storage", s.dir, ignored)
}

// crc32cBase64 is the other digest GCS reports: CRC-32C (Castagnoli, not
// the CRC-32 everything else uses), big-endian, base64. A client that
// checks it against its own will catch a corrupted upload; one given the
// wrong polynomial's answer rejects a perfectly good one.
func crc32cBase64(data []byte) string {
	table := crc32.MakeTable(crc32.Castagnoli)
	sum := crc32.Checksum(data, table)
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], sum)
	return base64.StdEncoding.EncodeToString(b[:])
}
