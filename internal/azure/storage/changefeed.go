package storage

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/avro"
)

// The blob change feed: a log of what changed in an account, kept rather than
// delivered, which is what separates it from Event Grid.
//
// The rules are from Microsoft's "Change feed in Azure Blob Storage" page and
// from the two clients that read a feed, azure-storage-blob-changefeed
// 12.0.0b5 (Python) and @azure/storage-blob-changefeed 12.0.0-preview.4
// (JavaScript), all read 2026-12-22. BOTH clients are needed, because they
// find a segment differently:
//
//   - Python lists idx/segments/ and parses every manifest it finds there.
//   - JavaScript first reads meta/segments.json and takes only the segments
//     before its lastConsumable. With that file missing it reports an empty
//     feed and no error.
//
// An hourly segment is described by idx/segments/{yyyy}/{MM}/{dd}/{HHmm}/meta.json.
// Its chunkFilePaths are DIRECTORIES that carry the container's name, which a
// client strips before listing the Avro append blobs under each.
//
// Where this differs from Azure: records appear at once rather than within
// minutes, and there is one shard, so the order is total.

// ChangeFeedContainer is where the feed lives. "You currently cannot see the
// $blobchangefeed container when you call the ListContainers API", and its
// logs are "immutable, read-only".
const ChangeFeedContainer = "$blobchangefeed"

const (
	segmentPrefix = "idx/segments/"
	// initSegmentPath is made when the feed is switched on. The page calls it
	// "always empty" and lists it at 584 bytes: it is a manifest with no
	// chunks. A zero-byte one crashes the Python client, which parses it.
	initSegmentPath    = segmentPrefix + "1601/01/01/0000/meta.json"
	lastConsumablePath = "meta/segments.json"
	// recordsPerChunk is Nimbus's. A chunk is copied on every append, so that
	// a reader never sees one change, and this bounds the copy.
	recordsPerChunk = 1000

	segmentPublishing = "Publishing"
	segmentFinalized  = "Finalized"
	feedTime          = "2006-01-02T15:04:05.000Z"
)

var initSegmentBegin = time.Date(1601, 1, 1, 0, 0, 0, 0, time.UTC)

// changeFeedSchema is Microsoft's event schema version 4, the first with
// BlobTierChanged. The page prints it as JSON, so the Avro types are Nimbus's.
const changeFeedSchema = `{"type":"record","name":"BlobChangeEvent","fields":[
{"name":"schemaVersion","type":"int"},
{"name":"topic","type":"string"},
{"name":"subject","type":"string"},
{"name":"eventType","type":"string"},
{"name":"eventTime","type":"string"},
{"name":"id","type":"string"},
{"name":"data","type":{"type":"record","name":"BlobChangeEventData","fields":[
{"name":"api","type":"string"},
{"name":"clientRequestId","type":"string"},
{"name":"requestId","type":"string"},
{"name":"etag","type":"string"},
{"name":"contentType","type":"string"},
{"name":"contentLength","type":"long"},
{"name":"blobType","type":"string"},
{"name":"blobVersion","type":["null","string"]},
{"name":"blobTier","type":["null","string"]},
{"name":"url","type":"string"},
{"name":"sequencer","type":"string"},
{"name":"previousInfo","type":["null",{"type":"map","values":"string"}]},
{"name":"snapshot","type":["null","string"]},
{"name":"blobPropertiesUpdated","type":["null",{"type":"map","values":{"type":"record","name":"BlobPropertyChange","fields":[
{"name":"current","type":"string"},
{"name":"previous","type":"string"}]}}]},
{"name":"storageDiagnostics","type":{"type":"map","values":"string"}}
]}}
]}`

// changeFeedRefuses answers a client's write to the feed. The page says the
// logs are read-only and prints no error, so the code is Nimbus's choice from
// the SDK's StorageErrorCode list.
func changeFeedRefuses(w http.ResponseWriter, r *http.Request, container string) bool {
	if !strings.EqualFold(container, ChangeFeedContainer) || r.Method == http.MethodGet || r.Method == http.MethodHead {
		return false
	}
	WriteError(w, http.StatusForbidden, "InsufficientAccountPermissions",
		"The "+ChangeFeedContainer+" container is read-only: only the change feed writes to it.")
	return true
}

// EnsureChangeFeed makes the container and what a new feed holds, which is
// what switching the feature on does.
func (h *Handler) EnsureChangeFeed(account string) {
	a := h.store.Account(account)
	if a == nil {
		return
	}
	h.feedMu.Lock()
	ensureChangeFeed(a)
	h.feedMu.Unlock()
	h.persist(a)
}

func ensureChangeFeed(a *Account) *Container {
	if c := a.Container(ChangeFeedContainer); c != nil {
		return c
	}
	c, _ := a.CreateContainer(ChangeFeedContainer, nil, "")
	c.putManifest(initSegmentBegin, segmentFinalized, false)
	c.putLastConsumable(initSegmentBegin)
	return c
}

// putFeed stores a blob of the feed. It does not go through PutBlob, which
// would keep a version or a soft-deleted copy of the manifest at every event
// in an account that has those on.
func (c *Container) putFeed(b *Blob) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b.ETag, b.Modified, b.Metadata = newETag(), time.Now().UTC(), map[string]string{}
	b.Created = b.Modified
	if old := c.blobs[b.Name]; old != nil {
		b.Created = old.Created
	}
	c.blobs[b.Name] = b
}

func segmentHour(at time.Time) time.Time { return at.UTC().Truncate(time.Hour) }

func manifestPath(hour time.Time) string {
	return segmentPrefix + hour.Format("2006/01/02/1504") + "/meta.json"
}

func shardDir(hour time.Time) string { return "log/00/" + hour.Format("2006/01/02/1504") + "/" }

func (c *Container) putManifest(hour time.Time, status string, chunks bool) {
	paths := []string{}
	if chunks {
		paths = append(paths, ChangeFeedContainer+"/"+shardDir(hour))
	}
	c.putFeedJSON(manifestPath(hour), map[string]any{
		"version": 0, "begin": hour.Format(feedTime), "intervalSecs": 3600, "status": status,
		"config": map[string]any{"version": 0, "configVersionEtag": "0x0", "numShards": 1,
			"recordsFormat": "avro", "formatSchemaVersion": 1, "shardDistFnVersion": 1},
		"chunkFilePaths": paths,
	})
}

// putLastConsumable says how far a client may read. Azure moves it once a
// segment is finalized, which is up to an hour after the change. Nimbus moves
// it as soon as a segment exists, or nothing could be read in the session
// that wrote it.
func (c *Container) putLastConsumable(until time.Time) {
	c.putFeedJSON(lastConsumablePath, map[string]any{"version": 0, "lastConsumable": until.Format(feedTime)})
}

func (c *Container) putFeedJSON(name string, doc map[string]any) {
	doc["storageDiagnostics"] = map[string]any{"version": 0,
		"lastModifiedTime": time.Now().UTC().Format(feedTime), "data": map[string]any{"aid": "nimbus"}}
	body, _ := json.Marshal(doc)
	c.putFeed(&Blob{Name: name, BlobType: "BlockBlob", ContentType: "application/json", Content: body})
}

// chunkSync is a chunk's Avro sync marker. Every append must end with the one
// the header declared, also after a restart, so it is derived from the path.
func chunkSync(account, chunk string) (out [avro.SyncSize]byte) {
	sum := sha256.Sum256([]byte("nimbus/changefeed/" + account + "/" + chunk))
	copy(out[:], sum[:])
	return out
}

// recordChange appends one event to the feed, if the account has it on.
func (h *Handler) recordChange(ev BlobEvent, at time.Time) {
	switch ev.API {
	case "CreateFile", "FlushWithClose", "DeleteFile":
		// "Changes that result from requests to the Data Lake Storage
		// endpoint aren't logged."
		return
	}
	a := h.store.Account(ev.Account)
	if a == nil || !h.settings(a).ChangeFeed {
		return
	}
	if h.appendChange(a, ev, at) {
		h.persist(a)
	}
}

func (h *Handler) appendChange(a *Account, ev BlobEvent, at time.Time) bool {
	h.feedMu.Lock()
	defer h.feedMu.Unlock()
	feed := ensureChangeFeed(a)
	hour := segmentHour(at)

	number := 0
	for feed.Blob(chunkName(hour, number+1)) != nil {
		number++
	}
	old := feed.Blob(chunkName(hour, number))
	if old != nil && old.CommittedBlocks >= recordsPerChunk {
		old, number = nil, number+1
	}
	name, blocks := chunkName(hour, number), 0
	var content []byte
	if old != nil {
		content, blocks = old.Content, old.CommittedBlocks
	}

	// The sequencer must rise and never repeat. It is made of where the
	// record is, so a restart cannot start it again.
	seq := uint64(hour.Unix())<<24 | uint64(number*recordsPerChunk+blocks)

	var out bytes.Buffer
	out.Write(content)
	open := avro.NewWriterWithSync
	if old != nil {
		open = avro.NewBlockWriter
	}
	w, err := open(&out, changeFeedSchema, chunkSync(a.Name, name))
	if err == nil {
		err = w.Append(h.changeFeedRecord(ev, at, seq))
	}
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		fmt.Printf("nimbus: the change feed of %s missed %s of %s/%s: %v\n", a.Name, ev.Type, ev.Container, ev.Blob, err)
		return false
	}
	next := &Blob{Name: name, BlobType: "AppendBlob", ContentType: "avro/binary", Content: out.Bytes(), CommittedBlocks: blocks + 1}
	if old != nil {
		next.Created = old.Created
	}
	feed.putFeed(next)

	if feed.Blob(manifestPath(hour)) == nil {
		feed.putManifest(hour, segmentPublishing, true)
		if newest := feed.newestSegment(); !newest.After(hour) {
			feed.putLastConsumable(hour.Add(time.Hour))
		}
	}
	return true
}

func chunkName(hour time.Time, number int) string {
	return fmt.Sprintf("%s%05d.avro", shardDir(hour), number)
}

// segments lists the hours the feed has, oldest first.
func (c *Container) segments() []time.Time {
	var out []time.Time
	for _, b := range c.Blobs(segmentPrefix) {
		if t, err := time.Parse(segmentPrefix+"2006/01/02/1504/meta.json", b.Name); err == nil && t.Year() != 1601 {
			out = append(out, t)
		}
	}
	return out
}

func (c *Container) newestSegment() (t time.Time) {
	if all := c.segments(); len(all) > 0 {
		t = all[len(all)-1]
	}
	return t
}

// SweepChangeFeeds finalizes each segment whose hour is over, and deletes
// those older than changeFeed.retentionInDays. The retention counts with the
// feed switched off too: the page's way to delete a whole feed is to set one
// day and then disable it.
func (h *Handler) SweepChangeFeeds(now time.Time) {
	for _, a := range h.store.Accounts() {
		if feed := a.Container(ChangeFeedContainer); feed != nil && h.sweepFeed(feed, h.settings(a).ChangeFeedRetention, now) {
			h.persist(a)
		}
	}
}

func (h *Handler) sweepFeed(feed *Container, days int, now time.Time) (changed bool) {
	h.feedMu.Lock()
	defer h.feedMu.Unlock()
	for _, hour := range feed.segments() {
		end := hour.Add(time.Hour)
		switch {
		case days > 0 && !now.Before(end.AddDate(0, 0, days)):
			feed.mu.Lock()
			delete(feed.blobs, manifestPath(hour))
			for name := range feed.blobs {
				if strings.HasPrefix(name, shardDir(hour)) {
					delete(feed.blobs, name)
				}
			}
			feed.mu.Unlock()
			changed = true
		case !now.Before(end) && bytes.Contains(feed.Blob(manifestPath(hour)).Content, []byte(`"`+segmentPublishing+`"`)):
			feed.putManifest(hour, segmentFinalized, true)
			changed = true
		}
	}
	return changed
}

func (h *Handler) changeFeedRecord(ev BlobEvent, at time.Time, seq uint64) map[string]any {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s/%d", ev.Account, seq))
	x := hex.EncodeToString(sum[:16])
	id := x[:8] + "-" + x[8:12] + "-" + x[12:16] + "-" + x[16:20] + "-" + x[20:]

	topic, url := ev.Account, ""
	if h.ChangeFeedTopic != nil {
		topic = h.ChangeFeedTopic(ev.Account)
	}
	if h.ChangeFeedURL != nil {
		url = h.ChangeFeedURL(ev.Account, ev.Container, ev.Blob)
	}
	var previous, updated any
	if ev.PreviousTier != "" {
		previous = map[string]string{"PreviousTier": ev.PreviousTier}
	}
	if len(ev.Updated) > 0 {
		m := map[string]any{}
		for name, v := range ev.Updated {
			m[name] = map[string]any{"previous": v[0], "current": v[1]}
		}
		updated = m
	}
	return map[string]any{
		"schemaVersion": 4,
		"topic":         topic,
		"subject":       "/blobServices/default/containers/" + ev.Container + "/blobs/" + ev.Blob,
		"eventType":     ev.Type,
		"eventTime":     at.UTC().Format("2006-01-02T15:04:05.0000000Z"),
		"id":            id,
		"data": map[string]any{
			"api": ev.API, "clientRequestId": "", "requestId": id,
			"etag": ev.ETag, "contentType": ev.ContentType, "contentLength": ev.ContentLength,
			"blobType": ev.BlobType, "blobVersion": orNull(ev.Version), "blobTier": orNull(ev.AccessTier),
			"url": url, "sequencer": fmt.Sprintf("%048x", seq),
			"previousInfo": previous, "snapshot": orNull(ev.Snapshot), "blobPropertiesUpdated": updated,
			"storageDiagnostics": map[string]string{},
		},
	}
}

func orNull(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// feedProperties are the six the page's blobPropertiesUpdated names.
func feedProperties(b *Blob) map[string]string {
	return map[string]string{"ContentLanguage": b.Language, "CacheControl": b.CacheControl, "ContentEncoding": b.Encoding,
		"ContentMD5": b.ContentMD5, "ContentDisposition": b.Disposition, "ContentType": b.ContentType}
}

// blobUpdated records BlobPropertiesUpdated, which with BlobSnapshotCreated is
// "exclusive to change feed": Event Grid does not hear either.
func (h *Handler) blobUpdated(api string, a *Account, c *Container, b *Blob, before map[string]string) {
	ev := blobEventOf("BlobPropertiesUpdated", api, a, c, b)
	ev.Updated = map[string][2]string{}
	for name, now := range feedProperties(b) {
		if was := before[name]; was != now {
			ev.Updated[name] = [2]string{was, now}
		}
	}
	h.recordChange(ev, time.Now())
}
