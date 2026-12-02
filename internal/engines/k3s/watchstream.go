package k3s

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// The Kubernetes WATCH API, which is what the API is actually for.
//
// # Why this replaced polling, measured rather than assumed
//
// The old watcher re-listed every collection every three seconds. The
// comment defending it said a poll was "plenty for something a person is
// looking at", and the cost turned out not to be scale -- it was that
// **half a pod's life is invisible**. Measured against k3s v1.34.12,
// creating one deployment:
//
//	WATCH:  ADDED    Pending  []
//	        MODIFIED Pending  [PodScheduled]
//	        MODIFIED Pending  [Initialized PodScheduled]
//	        MODIFIED Running  [ContainersReady Initialized Ready ...]
//	POLL:   Pending  [Initialized PodScheduled]
//	        Running  [ContainersReady Initialized Ready ...]
//
// Four events against two observed states: the scheduling sequence never
// reached the store at all, so the activity feed said "a pod appeared,
// then it was running". For a project whose whole purpose is showing what
// a cloud does, that is the interesting part being dropped. A pod that
// lives less than one interval -- a Job, a crash loop's restart -- was
// never seen at all.
//
// # The protocol, and why the stdlib is enough
//
// `GET {path}?watch=1&resourceVersion={rv}` answers a never-ending
// response whose body is **one JSON object per line**:
// `{"type":"ADDED","object":{...}}`. So `bufio.Scanner` plus
// `encoding/json` is the whole client -- no chunked-transfer handling, no
// third-party library, nothing the stdlib-only rule forbids.
//
// # LIST then WATCH, in that order, and why it is not optional
//
// A watch with no `resourceVersion` starts from NOW, so anything already
// in the cluster is never reported. The sequence is therefore: LIST,
// which gives both the current contents and the collection's
// `resourceVersion`; then WATCH from that version, which reports every
// change after the instant the list was taken. The two together have no
// gap -- which is the entire reason Kubernetes puts a version on a list.
//
// # Re-syncing, which is where the old comment's "bookkeeping" lives
//
// A `resourceVersion` expires: the API server keeps a bounded history and
// answers **410 Gone** for anything older. That is not an error to retry
// with the same version -- it means "start again" -- so a 410, a dropped
// connection or a decode failure all take the same path: LIST again and
// watch from the new version. Re-listing is also what removes anything
// deleted while the connection was down, which no DELETED event can
// report because nobody was listening.

// watchTimeout is how long one watch connection is held before being
// renewed. Kubernetes closes an idle watch itself, and asking for a bound
// means the renewal is a normal event rather than an error path that only
// runs when something has gone wrong -- so the re-list code is exercised
// every few minutes instead of only during an incident.
const watchTimeout = 5 * time.Minute

// watchRetry is the pause after a failed connection, so a cluster that
// has gone away is not hammered.
const watchRetry = 2 * time.Second

// watchEvent is one line of the stream.
type watchEvent struct {
	Type   string    `json:"type"`
	Object k8sObject `json:"object"`
}

// k8sListMeta is the part of a list response the watch needs: the
// version to start watching from.
type k8sListMeta struct {
	Metadata struct {
		ResourceVersion string `json:"resourceVersion"`
	} `json:"metadata"`
	Items []k8sObject `json:"items"`
}

// Watch mirrors every running cluster's contents until ctx is cancelled.
//
// One goroutine per collection per cluster, started when the cluster
// first appears and stopped when it goes. A cluster is noticed by a slow
// scan rather than by a notification, because nothing in the engine
// publishes "a cluster became ready" -- the scan is cheap and runs far
// less often than the old poll did.
func (e *Engine) Watch(ctx context.Context) {
	w := &watchers{running: map[string]context.CancelFunc{}}
	defer w.stopAll()

	ticker := time.NewTicker(watchScanInterval)
	defer ticker.Stop()
	for {
		w.reconcile(ctx, e)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// watchScanInterval is how often the engine looks for clusters that have
// appeared or gone. Only the SET of clusters is polled now, never their
// contents, so this can be slow.
const watchScanInterval = 3 * time.Second

// watchers tracks one cancel function per cluster being watched.
type watchers struct {
	mu      sync.Mutex
	running map[string]context.CancelFunc
}

// reconcile starts a watcher for each ready cluster and stops the ones
// whose cluster has gone.
func (w *watchers) reconcile(ctx context.Context, e *Engine) {
	live := map[string]*Cluster{}
	for _, cl := range e.clusters.all() {
		// A cluster with no credentials is not ready yet; it will be
		// picked up on a later scan.
		if e.APIClient(cl) != nil {
			live[cl.ResourceID] = cl
		}
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	for id, cancel := range w.running {
		if _, ok := live[id]; !ok {
			cancel()
			delete(w.running, id)
		}
	}
	for id, cl := range live {
		if _, ok := w.running[id]; ok {
			continue
		}
		cctx, cancel := context.WithCancel(ctx)
		w.running[id] = cancel
		for _, c := range watchedCollections {
			go e.watchCollection(cctx, cl, c)
		}
	}
}

func (w *watchers) stopAll() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for id, cancel := range w.running {
		cancel()
		delete(w.running, id)
	}
}

// collection is one kind worth drawing.
type collection struct {
	path string
	typ  string
}

// watchedCollections is the set mirrored into the store. Only the kinds
// worth drawing: everything k3s runs in kube-system is filtered out, or
// the graph would be mostly infrastructure.
var watchedCollections = []collection{
	{"/api/v1/nodes", typeK8sNode},
	{"/apis/apps/v1/deployments", typeK8sDeployment},
	{"/apis/apps/v1/replicasets", typeK8sReplicaSet},
	{"/api/v1/pods", typeK8sPod},
	{"/api/v1/services", typeK8sService},
}

// watchCollection holds one list-then-watch loop until ctx is cancelled.
func (e *Engine) watchCollection(ctx context.Context, cl *Cluster, c collection) {
	for ctx.Err() == nil {
		version, ok := e.listCollection(ctx, cl, c)
		if !ok {
			// The cluster is not answering. Wait rather than spin: a
			// cluster that has gone away would otherwise burn a core
			// until the scan notices.
			select {
			case <-ctx.Done():
				return
			case <-time.After(watchRetry):
			}
			continue
		}
		// A clean end -- the timeout elapsed, or the version expired --
		// goes straight back to the list. That is the re-sync, and it is
		// the same path a dropped connection takes.
		e.streamCollection(ctx, cl, c, version)
	}
}

// listCollection mirrors the whole collection and returns the
// resourceVersion to watch from.
//
// This is also the only path that can notice a DELETION missed while
// nothing was listening, so it sweeps what is no longer there.
func (e *Engine) listCollection(ctx context.Context, cl *Cluster, c collection) (string, bool) {
	client := e.APIClient(cl)
	if client == nil {
		return "", false
	}
	url := fmt.Sprintf("https://127.0.0.1:%d%s", cl.Port, c.path)
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return "", false
	}
	res, err := client.Do(req)
	if err != nil {
		return "", false
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", false
	}
	var list k8sListMeta
	if err := json.NewDecoder(res.Body).Decode(&list); err != nil {
		return "", false
	}

	seen := map[string]bool{}
	for _, item := range list.Items {
		if id, ok := e.mirror(cl, c, item); ok {
			seen[strings.ToLower(id)] = true
		}
	}
	// Anything this collection previously mirrored for this cluster that
	// the list does not carry is gone. Scoped to the collection's own
	// TYPE, because a list of pods says nothing about services -- the
	// old poll swept across every type at once, which only worked
	// because it listed all five in one pass.
	prefix := strings.ToLower(cl.ResourceID + "/kubernetes/" +
		strings.TrimPrefix(c.typ, "Nimbus.Kubernetes/") + "/")
	for _, res := range e.store.List(func(r *core.Resource) bool {
		return r.Type == c.typ && strings.HasPrefix(strings.ToLower(r.ID), prefix)
	}) {
		if !seen[strings.ToLower(res.ID)] {
			_, _ = e.store.Delete(res.ID)
		}
	}
	return list.Metadata.ResourceVersion, true
}

// streamCollection consumes one watch connection.
//
// Returns when the stream ends for any reason: the timeout elapsed, the
// version expired, the connection dropped, or ctx was cancelled. Every
// one of those means the caller should list again.
func (e *Engine) streamCollection(ctx context.Context, cl *Cluster, c collection, version string) {
	// The WATCH client, which has no overall timeout -- see
	// watchAPIClient. The ordinary one would cut every stream off after
	// ten seconds.
	client := e.watchClient(cl)
	if client == nil {
		return
	}
	// `allowWatchBookmarks` asks the server to send periodic BOOKMARK
	// events carrying a fresh resourceVersion. Nimbus re-lists on every
	// reconnect rather than resuming from one, so the bookmarks are not
	// needed -- but asking for them keeps the connection demonstrably
	// alive, which is how a silently dead TCP connection is told from an
	// idle cluster.
	url := fmt.Sprintf("https://127.0.0.1:%d%s?watch=1&resourceVersion=%s"+
		"&allowWatchBookmarks=true&timeoutSeconds=%d",
		cl.Port, c.path, version, int(watchTimeout.Seconds()))
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return
	}
	res, err := client.Do(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		// 410 Gone means the version is too old to resume from: the
		// caller lists again, which is the only correct answer. Retrying
		// the same version would loop for ever.
		return
	}

	scanner := bufio.NewScanner(res.Body)
	// A Kubernetes object can be large -- a pod with a long status is
	// tens of kilobytes -- and bufio's default is 64 KiB, which would
	// make a big object end the stream with a bare "token too long" and
	// look like a dropped connection.
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var ev watchEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			// An unreadable line is the end of the stream rather than
			// something to skip: the connection's framing is no longer
			// trustworthy, and re-listing is cheap.
			return
		}
		switch ev.Type {
		case "ADDED", "MODIFIED":
			e.mirror(cl, c, ev.Object)
		case "DELETED":
			if id, ok := e.resourceID(cl, c, ev.Object); ok {
				_, _ = e.store.Delete(id)
			}
		case "BOOKMARK":
			// Nothing to do: Nimbus re-lists on reconnect rather than
			// resuming, so a bookmark is only evidence of life.
		case "ERROR":
			// The server reporting a problem with the watch itself,
			// which includes an expired version arriving mid-stream.
			return
		}
	}
}

// resourceID is the store id for one Kubernetes object, or false when
// the object is in a namespace Nimbus does not mirror.
func (e *Engine) resourceID(cl *Cluster, c collection, item k8sObject) (string, bool) {
	ns := item.Metadata.Namespace
	if isSystemNamespace(ns) {
		return "", false
	}
	kind := strings.TrimPrefix(c.typ, "Nimbus.Kubernetes/")
	if ns == "" {
		// A node is cluster-scoped, so it has no namespace segment.
		return fmt.Sprintf("%s/kubernetes/%s/%s", cl.ResourceID, kind, item.Metadata.Name), true
	}
	return fmt.Sprintf("%s/kubernetes/%s/%s/%s", cl.ResourceID, kind, ns, item.Metadata.Name), true
}

// mirror stores one object, and reports the id it used.
func (e *Engine) mirror(cl *Cluster, c collection, item k8sObject) (string, bool) {
	id, ok := e.resourceID(cl, c, item)
	if !ok {
		return "", false
	}
	body, _ := json.Marshal(k8sBody(c.typ, id, item.Metadata.Name, item))
	e.putIfChanged(&core.Resource{
		Cloud: e.cloud, ID: id, Type: c.typ, Name: item.Metadata.Name,
		ParentID: cl.ResourceID, Backing: "real", Body: body,
	})
	return id, true
}

// watchClient is the streaming client for one cluster, or nil when the
// cluster has no credentials yet.
func (e *Engine) watchClient(cl *Cluster) *http.Client {
	if len(cl.CA) == 0 || len(cl.Cert) == 0 || len(cl.Key) == 0 {
		return nil
	}
	client, err := watchAPIClient(cl.CA, cl.Cert, cl.Key)
	if err != nil {
		return nil
	}
	return client
}
