package storage

import (
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

var versionRE = regexp.MustCompile(`<Version>([0-9A-F]{16})</Version>`)

// entriesOf is "name" for a live one and "name+d" for a deleted one.
func entriesOf(body, item string) string {
	var out []string
	for _, e := range strings.Split(body, "<"+item+">")[1:] {
		n := nameRE.FindStringSubmatch(e)[1]
		if strings.Contains(e, "<Deleted>true</Deleted>") {
			n += "+d"
		}
		out = append(out, n)
	}
	return strings.Join(out, " ")
}

func (k *keeper) containers(include string) string {
	k.t.Helper()
	return entriesOf(k.want(200, "GET", "/?comp=list&include="+include, nil).Body.String(), "Container")
}

func (k *keeper) versions() []string {
	k.t.Helper()
	var out []string
	for _, m := range versionRE.FindAllStringSubmatch(k.want(200, "GET", "/?comp=list&include=deleted", nil).Body.String(), -1) {
		out = append(out, m[1])
	}
	return out
}

func restoreAs(name, version string) map[string]string {
	return map[string]string{"x-ms-deleted-container-name": name, "x-ms-deleted-container-version": version}
}

func TestADeletedContainerComesBackWhole(t *testing.T) {
	k := newKeeper(t, 0)
	k.set.ContainerRetention = 5
	k.put("a", "one")
	takeSnapshot(t, k.h, k.a, "/disks/a", nil)
	k.want(200, "PUT", "/disks?restype=container&comp=metadata", map[string]string{"x-ms-meta-k": "v"})
	lease := k.want(201, "PUT", "/disks?restype=container&comp=lease", map[string]string{"x-ms-lease-action": "acquire", "x-ms-lease-duration": "-1"}).Header().Get("x-ms-lease-id")
	k.want(202, "DELETE", "/disks?restype=container", map[string]string{"x-ms-lease-id": lease})
	k.want(404, "GET", "/disks/a", nil)
	if a, d := k.containers(""), k.containers("deleted"); a != "" || d != "disks+d" {
		t.Fatalf("listed %q, with deleted ones %q", a, d)
	}
	body := k.do("GET", "/?comp=list&include=deleted", nil).Body.String()
	if !strings.Contains(body, "<RemainingRetentionDays>5<") || !strings.Contains(body, "<DeletedTime>Sat, 19 Dec 2026") || strings.Contains(body, "<LeaseS") {
		t.Errorf("the entry: %s", body)
	}
	v := k.versions()[0]
	const undelete = "?restype=container&comp=undelete"
	k.want(400, "PUT", "/disks"+undelete, nil)
	k.want(400, "PUT", "/other"+undelete, restoreAs("disks", v))
	k.want(409, "PUT", "/disks"+undelete, restoreAs("disks", "0000000000000000"))
	k.want(201, "PUT", "/disks"+undelete, restoreAs("disks", v))
	k.want(409, "PUT", "/disks"+undelete, restoreAs("disks", v))
	k.lists("snapshots", "a+s a")
	k.reads("/disks/a", "one")
	if c := k.a.Container("disks"); c.Metadata["k"] != "v" || c.Lease != nil {
		t.Errorf("came back as %+v %+v", c.Metadata, c.Lease)
	}
	if d := k.containers("deleted"); d != "disks" {
		t.Errorf("after the restore: %q", d)
	}
}

func TestTwoDeletedContainersOfOneName(t *testing.T) {
	k := newKeeper(t, 0)
	k.set.ContainerRetention = 5
	k.put("a", "first")
	k.want(202, "DELETE", "/disks?restype=container", nil)
	k.want(201, "PUT", "/disks?restype=container", nil)
	k.put("a", "second")
	// A name in use cannot be restored over.
	if rec := k.want(409, "PUT", "/disks?restype=container&comp=undelete", restoreAs("disks", k.versions()[0])); errorCode(rec.Body.String()) != "ContainerAlreadyExists" {
		t.Errorf("over a live one: %s", rec.Body)
	}
	k.want(202, "DELETE", "/disks?restype=container", nil)
	k.want(201, "PUT", "/disks?restype=container", nil)
	if got := k.containers("deleted"); got != "disks+d disks+d disks" {
		t.Errorf("listed %q", got)
	}
	wantPages(t, allPages(t, k.h, k.a, "/?comp=list&include=deleted&maxresults=1"), "disks | disks | disks")
	v := k.versions()
	k.want(202, "DELETE", "/disks?restype=container", nil)
	k.want(201, "PUT", "/disks?restype=container&comp=undelete", restoreAs("disks", v[0]))
	k.reads("/disks/a", "first")
}

func TestADeletedContainerGoesWhenItsDaysEnd(t *testing.T) {
	k := newKeeper(t, 0)
	k.set.ContainerRetention = 2
	k.want(202, "DELETE", "/disks?restype=container", nil)
	k.set.ContainerRetention = 0
	k.now = k.now.Add(47 * time.Hour)
	if got := k.containers("deleted"); got != "disks+d" {
		t.Errorf("before its time: %q", got)
	}
	k.now = k.now.Add(time.Hour)
	if got := k.containers("deleted"); got != "" {
		t.Errorf("after its time: %q", got)
	}
	k.want(201, "PUT", "/disks?restype=container", nil)
	k.want(202, "DELETE", "/disks?restype=container", nil)
	if got := k.containers("deleted"); got != "" {
		t.Errorf("with it off a delete kept %q", got)
	}
}

func (f filesT) shares(include string) string {
	f.t.Helper()
	return entriesOf(f.ok(200, "GET", "/?comp=list&include="+include, "").Body.String(), "Share")
}

func TestADeletedShareComesBackWhole(t *testing.T) {
	f := newFiles(t)
	set := AccountSettings{ShareRetention: 7}
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	f.h.AccountSettings = func(string) AccountSettings { return set }
	f.h.now = func() time.Time { return now }
	var told []string
	f.h.OnShareChange = func(_, share, action string) { told = append(told, share+" "+action) }
	f.put("/data/a.txt", "hello")
	f.ok(201, "PUT", "/data?restype=share&comp=snapshot", "")
	f.ok(202, "DELETE", "/data?restype=share", "", "x-ms-delete-snapshots", "include")
	f.no(404, "ShareNotFound", "GET", "/data/a.txt", "")
	if a, d := f.shares(""), f.shares("deleted"); a != "" || d != "data+d" {
		t.Fatalf("listed %q and %q", a, d)
	}
	body := f.do("GET", "/?comp=list&include=deleted", "").Body.String()
	if !strings.Contains(body, "<RemainingRetentionDays>7<") || !strings.Contains(body, "<DeletedTime>Sat, 19 Dec 2026") {
		t.Errorf("the entry: %s", body)
	}
	v := versionRE.FindStringSubmatch(body)[1]
	const undelete = "/data?restype=share&comp=undelete"
	f.no(400, "MissingRequiredHeader", "PUT", undelete, "")
	f.no(400, "InvalidHeaderValue", "PUT", undelete, "", "x-ms-deleted-share-name", "other", "x-ms-deleted-share-version", v)
	f.no(404, "ShareNotFound", "PUT", undelete, "", "x-ms-deleted-share-name", "data", "x-ms-deleted-share-version", "0")
	// Another of the name is in the way until it is deleted.
	f.ok(201, "PUT", "/data?restype=share", "")
	f.no(409, "ShareAlreadyExists", "PUT", undelete, "", "x-ms-deleted-share-name", "data", "x-ms-deleted-share-version", v)
	if got := f.shares("deleted"); got != "data+d data" {
		t.Errorf("listed %q", got)
	}
	f.ok(202, "DELETE", "/data?restype=share", "")
	told = nil
	f.ok(201, "PUT", undelete, "", "x-ms-deleted-share-name", "data", "x-ms-deleted-share-version", v)
	if got := f.body("/data/a.txt"); got != "hello" {
		t.Errorf("came back with %q", got)
	}
	if got := f.shares("snapshots"); got != "data data" {
		t.Errorf("its snapshot: %q", got)
	}
	if strings.Join(told, ",") != "data create" {
		t.Errorf("ARM was told %v", told)
	}
	// The other deleted one goes when its days end, whatever the setting is.
	set.ShareRetention = 0
	now = now.Add(7 * 24 * time.Hour)
	if got := f.shares("deleted"); got != "data" {
		t.Errorf("after its days: %q", got)
	}
	f.ok(202, "DELETE", "/data?restype=share", "", "x-ms-delete-snapshots", "include")
	if got := f.shares("deleted"); got != "" {
		t.Errorf("with it off a delete kept %q", got)
	}
}

func TestWhatWasDeletedSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	k := newKeeper(t, 3)
	k.set.ContainerRetention, k.set.ShareRetention = 5, 5
	if err := k.h.store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	k.put("a", "old")
	k.put("b", "gone")
	k.want(202, "DELETE", "/disks/b", nil)
	k.want(202, "DELETE", "/disks?restype=container", nil)
	k.want(201, "PUT", "/disks?restype=container", nil)
	k.put("a", "new")
	f := filesT{t, k.h, k.a}
	k.h.Suffix = "storage.nimbus.localhost:4701"
	f.ok(201, "PUT", "/data?restype=share", "")
	f.put("/data/a.txt", "hello")
	f.ok(202, "DELETE", "/data?restype=share", "")

	again := NewStore()
	if err := again.Persist(dir); err != nil {
		t.Fatal(err)
	}
	k.h.store, k.a = again, again.Account("stnimbus")
	f.a = k.a
	if got := k.containers("deleted"); got != "disks+d disks" {
		t.Fatalf("listed %q", got)
	}
	k.reads("/disks/a", "new")
	v := k.versions()[0]
	k.want(202, "DELETE", "/disks?restype=container", nil)
	k.want(201, "PUT", "/disks?restype=container&comp=undelete", restoreAs("disks", v))
	k.reads("/disks/a", "old")
	k.lists("deleted", "a b+d")
	body := f.do("GET", "/?comp=list&include=deleted", "").Body.String()
	f.ok(201, "PUT", "/data?restype=share&comp=undelete", "", "x-ms-deleted-share-name", "data",
		"x-ms-deleted-share-version", versionRE.FindStringSubmatch(body)[1])
	if got := f.body("/data/a.txt"); got != "hello" {
		t.Errorf("the share came back with %q", got)
	}
}

func TestTheSweepReachesDeletedContainersAndShares(t *testing.T) {
	k := newKeeper(t, 0)
	k.set.ContainerRetention, k.set.ShareRetention = 1, 1
	k.a.addShare(newShare("data"))
	k.h.RemoveShare(k.a, "data")
	k.h.RemoveContainer(k.a, "disks")
	k.h.store.Sweep(k.now.Add(23 * time.Hour))
	if len(k.a.goneContainers) != 1 || len(k.a.goneShares) != 1 {
		t.Fatal("swept early")
	}
	k.h.store.Sweep(k.now.Add(24 * time.Hour))
	if len(k.a.goneContainers) != 0 || len(k.a.goneShares) != 0 {
		t.Error("still held")
	}
}

func TestOnlyAnAccountSASRestoresAContainer(t *testing.T) {
	op, ok := blobSASOperation(httptest.NewRequest("PUT", "/c?restype=container&comp=undelete", nil), "c", "")
	if !ok || op.perms != "w" || op.level != 'c' || !op.serviceCannot {
		t.Errorf("%+v %v", op, ok)
	}
}
