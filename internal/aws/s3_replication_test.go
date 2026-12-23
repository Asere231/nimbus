package aws

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

func versionedBucket(t *testing.T, s *Server, names ...string) {
	t.Helper()
	for _, name := range names {
		makeBucket(t, s, name)
		s3req(t, s, "PUT", "/"+name+"?versioning", `<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>`)
	}
}

func replicateTo(rules ...string) string {
	return `<ReplicationConfiguration><Role>arn:aws:iam::000000000000:role/copier</Role>` + strings.Join(rules, "") + `</ReplicationConfiguration>`
}

func replicationRuleTo(dest, middle string) string {
	return `<Rule><ID>` + dest + `</ID><Status>Enabled</Status>` + middle + `<Destination><Bucket>arn:aws:s3:::` + dest + `</Bucket></Destination></Rule>`
}

const everything = `<Filter><Prefix></Prefix></Filter><DeleteMarkerReplication><Status>Disabled</Status></DeleteMarkerReplication>`

func TestNewObjectsAreReplicated(t *testing.T) {
	s := newTestServer(t)
	versionedBucket(t, s, "src", "dst")
	s3req(t, s, "PUT", "/src/before", "x")
	if w := s3req(t, s, "PUT", "/src?replication", replicateTo(replicationRuleTo("dst", everything))); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	put := s3req(t, s, "PUT", "/src/k", "one", "x-amz-meta-a", "b", "x-amz-tagging", "t=1", "Content-Type", "text/plain")
	id := put.Header().Get("x-amz-version-id")
	got := s3req(t, s, "GET", "/dst/k", "")
	if got.Body.String() != "one" || got.Header().Get("x-amz-version-id") != id || got.Header()["x-amz-meta-a"][0] != "b" ||
		got.Header().Get("Content-Type") != "text/plain" || got.Header().Get("x-amz-tagging-count") != "1" || got.Header().Get("x-amz-replication-status") != "REPLICA" {
		t.Errorf("the replica: %d %s %v", got.Code, got.Body, got.Header())
	}
	if h := s3req(t, s, "HEAD", "/src/k", "").Header(); h.Get("x-amz-replication-status") != "COMPLETED" {
		t.Errorf("the source: %v", h)
	}
	if w := s3req(t, s, "GET", "/dst/before", ""); w.Code != 404 {
		t.Errorf("an object from before: %d", w.Code)
	}
	// A change of tags follows. A version's deletion, and by this rule a
	// delete marker, do not.
	s3req(t, s, "PUT", "/src/k?tagging", `<Tagging><TagSet><Tag><Key>new</Key><Value>1</Value></Tag></TagSet></Tagging>`)
	if w := s3req(t, s, "GET", "/dst/k?tagging", ""); !strings.Contains(w.Body.String(), "<Key>new</Key>") {
		t.Errorf("tags: %s", w.Body)
	}
	s3req(t, s, "DELETE", "/src/k", "")
	s3req(t, s, "DELETE", "/src/k?versionId="+id, "")
	if w := s3req(t, s, "GET", "/dst/k", ""); w.Code != 200 {
		t.Errorf("after the source is deleted: %d", w.Code)
	}
}

func TestDeleteMarkersAreReplicatedWhereARuleSaysSo(t *testing.T) {
	for name, c := range map[string]struct {
		middle string
		want   int
	}{
		"off":              {everything, 200},
		"on":               {strings.Replace(everything, "Disabled", "Enabled", 1), 404},
		"the first format": {"<Prefix></Prefix>", 404},
	} {
		s := newTestServer(t)
		versionedBucket(t, s, "src", "dst")
		s3req(t, s, "PUT", "/src?replication", replicateTo(replicationRuleTo("dst", c.middle)))
		s3req(t, s, "PUT", "/src/k", "x")
		s3req(t, s, "DELETE", "/src/k", "")
		if w := s3req(t, s, "GET", "/dst/k", ""); w.Code != c.want {
			t.Errorf("%s: %d, want %d", name, w.Code, c.want)
		}
	}
}

func TestReplicationRulesSelect(t *testing.T) {
	s := newTestServer(t)
	versionedBucket(t, s, "src", "a", "b", "c")
	off := `<DeleteMarkerReplication><Status>Disabled</Status></DeleteMarkerReplication>`
	w := s3req(t, s, "PUT", "/src?replication", replicateTo(
		replicationRuleTo("a", `<Priority>1</Priority><Filter><Prefix>logs/</Prefix></Filter>`+off),
		replicationRuleTo("b", `<Priority>2</Priority><Filter><And><Prefix>logs/</Prefix><Tag><Key>keep</Key><Value>yes</Value></Tag></And></Filter>`+off),
		replicationRuleTo("c", `<Priority>3</Priority><Filter><Not><Prefix>logs/</Prefix></Not></Filter>`+off),
	))
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	s3req(t, s, "PUT", "/src/logs/1", "x")
	s3req(t, s, "PUT", "/src/logs/2", "x", "x-amz-tagging", "keep=yes")
	s3req(t, s, "PUT", "/src/other", "x")
	for name, want := range map[string]string{"a": "logs/1 logs/2", "b": "logs/2", "c": "other"} {
		var keys []string
		for _, info := range s.objects.list(name, "") {
			keys = append(keys, info.Key)
		}
		if got := strings.Join(keys, " "); got != want {
			t.Errorf("%s has %q, want %q", name, got, want)
		}
	}
}

func TestReplicasAreNotReplicatedOn(t *testing.T) {
	s := newTestServer(t)
	versionedBucket(t, s, "a", "b", "c")
	s3req(t, s, "PUT", "/a?replication", replicateTo(replicationRuleTo("b", everything)))
	s3req(t, s, "PUT", "/b?replication", replicateTo(replicationRuleTo("a", `<Priority>1</Priority>`+everything), replicationRuleTo("c", `<Priority>2</Priority>`+everything)))
	s3req(t, s, "PUT", "/a/k", "x")
	if n := s.objects.count("c"); n != 0 {
		t.Errorf("c has %d", n)
	}
	if a, b := s.objects.count("a"), s.objects.count("b"); a != 1 || b != 1 {
		t.Errorf("a has %d and b %d", a, b)
	}
	s3req(t, s, "PUT", "/b/own", "x")
	if a, c := s.objects.count("a"), s.objects.count("c"); a != 2 || c != 1 {
		t.Errorf("after b's own: a has %d and c %d", a, c)
	}
}

func TestReplicationThatCannotBeIsRefused(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "plain")
	versionedBucket(t, s, "src", "dst")
	lockBucket(t, s, "locked")
	for name, c := range map[string]struct{ bucket, doc, want string }{
		"no versioning":           {"plain", replicateTo(replicationRuleTo("dst", everything)), "Versioning must be"},
		"none at the other end":   {"src", replicateTo(replicationRuleTo("plain", everything)), "versioning enabled"},
		"no such bucket":          {"src", replicateTo(replicationRuleTo("none", everything)), "must exist"},
		"itself":                  {"src", replicateTo(replicationRuleTo("src", everything)), "same as"},
		"no role":                 {"src", strings.Replace(replicateTo(replicationRuleTo("dst", everything)), "arn:aws:iam::000000000000:role/copier", "", 1), "Invalid Role"},
		"a locked one to a plain": {"locked", replicateTo(replicationRuleTo("dst", everything)), "Object Lock"},
		"markers by tag":          {"src", replicateTo(replicationRuleTo("dst", `<Filter><Tag><Key>a</Key><Value>b</Value></Tag></Filter><DeleteMarkerReplication><Status>Enabled</Status></DeleteMarkerReplication>`)), "Tag filter"},
		"what is already there":   {"src", replicateTo(replicationRuleTo("dst", everything+`<ExistingObjectReplication><Status>Enabled</Status></ExistingObjectReplication>`)), "NotImplemented"},
	} {
		if w := s3req(t, s, "PUT", "/"+c.bucket+"?replication", c.doc); w.Code < 400 || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	s3req(t, s, "PUT", "/src?replication", replicateTo(replicationRuleTo("dst", everything)))
	if w := s3req(t, s, "PUT", "/src?versioning", `<VersioningConfiguration><Status>Suspended</Status></VersioningConfiguration>`); w.Code != 409 {
		t.Errorf("suspending the source: %d", w.Code)
	}
}

func TestAReplicaKeepsItsLock(t *testing.T) {
	s := newTestServer(t)
	lockBucket(t, s, "src")
	lockBucket(t, s, "dst")
	s3req(t, s, "PUT", "/src?replication", replicateTo(replicationRuleTo("dst", everything)))
	id := putLocked(t, s, "/src/k", "COMPLIANCE", 5)
	if w := s3req(t, s, "DELETE", "/dst/k?versionId="+id, ""); w.Code != 403 {
		t.Errorf("deleting the replica: %d", w.Code)
	}
	s3req(t, s, "PUT", "/src/k?legal-hold", "<LegalHold><Status>ON</Status></LegalHold>")
	if w := s3req(t, s, "HEAD", "/dst/k", ""); w.Header().Get("x-amz-object-lock-legal-hold") != "ON" {
		t.Errorf("a hold set later: %v", w.Header())
	}
}

func TestReplicationNeedsItsRole(t *testing.T) {
	s := newEnforcingServer(t, "")
	versionedBucket(t, s, "src", "dst")
	s3req(t, s, "PUT", "/src?replication", replicateTo(replicationRuleTo("dst", everything)))
	s3req(t, s, "PUT", "/src/k", "x")
	if h := s3req(t, s, "HEAD", "/src/k", "").Header(); h.Get("x-amz-replication-status") != "FAILED" || s.objects.count("dst") != 0 {
		t.Fatalf("without the role: %v", h)
	}
	form := "Action=CreateRole&Version=" + iamVersion + "&RoleName=copier&AssumeRolePolicyDocument=" +
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"s3.amazonaws.com"},"Action":"sts:AssumeRole"}]}`
	if code, body := query(t, s, "iam", form); code != 200 {
		t.Fatal(body)
	}
	query(t, s, "iam", "Action=PutRolePolicy&Version="+iamVersion+"&RoleName=copier&PolicyName=p&PolicyDocument="+
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:GetObjectVersionForReplication","s3:ReplicateObject"],"Resource":["arn:aws:s3:::src/*","arn:aws:s3:::dst/*"]}]}`)
	s3req(t, s, "PUT", "/src/k", "y")
	if h := s3req(t, s, "HEAD", "/src/k", "").Header(); h.Get("x-amz-replication-status") != "COMPLETED" || s.objects.count("dst") != 1 {
		t.Errorf("with it: %v", h)
	}
}

// Writers of one key at once leave the two ends with one newest version.
func TestReplicasArriveInOrder(t *testing.T) {
	s := newTestServer(t)
	versionedBucket(t, s, "src", "dst")
	s3req(t, s, "PUT", "/src?replication", replicateTo(replicationRuleTo("dst", everything)))
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); s3req(t, s, "PUT", "/src/k", fmt.Sprint(i)) }()
	}
	wg.Wait()
	src, dst := s.objects.versions("src", ""), s.objects.versions("dst", "")
	if len(src) != 40 || len(dst) != 40 {
		t.Fatalf("%d and %d versions", len(src), len(dst))
	}
	for i := range src {
		if src[i].VersionID != dst[i].VersionID {
			t.Fatalf("version %d differs", i)
		}
	}
}
