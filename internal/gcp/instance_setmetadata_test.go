package gcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// setMetadata changes an instance's metadata in place.
//
// Measured before it existed, with the google provider 6.50.0 against a
// scratch server: changing `metadata.ssh-keys` on a google_compute_instance
// sent
//
//	POST .../zones/us-central1-a/instances/web/setMetadata
//	{"fingerprint": "gq3z+Ez1PTU=", "items": [
//	   {"key": "nimbus-image", "value": "nginx:alpine"},
//	   {"key": "ssh-keys", "value": "nimbus:ssh-ed25519 ... nimbus@two"}]}
//
// -- EVERY item, the unchanged one included, plus the fingerprint it had
// just read -- and Nimbus answered 404 "does not implement the instance
// verb setMetadata", failing the apply. Google's own description (gcloud's
// generated compute_v1 client) is the rule: the call "Sets metadata for
// the specified instance to the data included in the request", so it
// REPLACES the items, and the fingerprint is "essentially a hash of the
// metadata's contents ... used for optimistic locking", which "changes
// after every request to modify or update metadata"; without an up-to-date
// one "the request will fail with error 412 conditionNotMet".

func setMetadataBody(fingerprint string, items map[string]string) string {
	var list []map[string]string
	for k, v := range items {
		list = append(list, map[string]string{"key": k, "value": v})
	}
	doc := map[string]any{"items": list}
	if fingerprint != "" {
		doc["fingerprint"] = fingerprint
	}
	raw, _ := json.Marshal(doc)
	return string(raw)
}

func metadataOf(t *testing.T, s *Server) (string, map[string]string) {
	t.Helper()
	inst := must(t, s, "GET", zonePath+"/instances/web", "")
	meta, _ := inst["metadata"].(map[string]any)
	items := map[string]string{}
	list, _ := meta["items"].([]any)
	for _, it := range list {
		m, _ := it.(map[string]any)
		items[str(m["key"])] = str(m["value"])
	}
	return str(meta["fingerprint"]), items
}

const newKeys = "nimbus:ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAInewkey nimbus@two"

func TestSetMetadataReplacesTheItems(t *testing.T) {
	s, _ := instanceServer(t)
	runInstance(t, s)
	fp, before := metadataOf(t, s)
	if before["startup-script"] == "" {
		t.Fatalf("the instance should start with a startup script: %v", before)
	}

	op := must(t, s, "POST", zonePath+"/instances/web/setMetadata",
		setMetadataBody(fp, map[string]string{"ssh-keys": newKeys, "owner": "team-a"}))
	if op["status"] != "DONE" || op["operationType"] != "setMetadata" {
		t.Errorf("operation = %v, want a DONE setMetadata", op)
	}

	fp2, after := metadataOf(t, s)
	// Replaced, not merged: the startup script the request left out is gone.
	want := map[string]string{"ssh-keys": newKeys, "owner": "team-a"}
	if len(after) != len(want) || after["ssh-keys"] != newKeys || after["owner"] != "team-a" {
		t.Errorf("metadata after setMetadata = %v, want exactly %v", after, want)
	}
	if fp2 == "" || fp2 == fp {
		t.Errorf("the fingerprint did not change: %q then %q", fp, fp2)
	}
	// Stable between reads, or a refresh would see a change nobody made.
	if again, _ := metadataOf(t, s); again != fp2 {
		t.Errorf("the fingerprint changed between reads: %q then %q", fp2, again)
	}

	// What reads the metadata sees the new keys at once: the instance's
	// own metadata server, and the SSH login that trusts ssh-keys.
	rec, _ := serveMetadata(s.instanceMetadata(s.instanceLink("zones/us-central1-a", "web")),
		"/computeMetadata/v1/instance/attributes/ssh-keys")
	if strings.TrimSpace(rec) != newKeys {
		t.Errorf("the metadata server still answers %q", rec)
	}
}

// A stale fingerprint is refused, and so is none at all: the fingerprint
// is how a client learns somebody else changed the metadata first.
func TestSetMetadataRefusesAStaleOrMissingFingerprint(t *testing.T) {
	s, _ := instanceServer(t)
	runInstance(t, s)
	stale, _ := metadataOf(t, s)
	must(t, s, "POST", zonePath+"/instances/web/setMetadata",
		setMetadataBody(stale, map[string]string{"ssh-keys": newKeys}))
	current, kept := metadataOf(t, s)

	for name, fp := range map[string]string{"stale": stale, "missing": ""} {
		rec, doc := call(t, s, "POST", zonePath+"/instances/web/setMetadata",
			setMetadataBody(fp, map[string]string{"ssh-keys": "nimbus:ssh-ed25519 AAAAintruder x"}))
		if rec.Code != 412 {
			t.Errorf("%s fingerprint: status %d, want 412: %s", name, rec.Code, rec.Body)
			continue
		}
		if !strings.Contains(rec.Body.String(), "conditionNotMet") {
			t.Errorf("%s fingerprint: reason is not conditionNotMet: %v", name, doc)
		}
	}
	if fp, items := metadataOf(t, s); fp != current || items["ssh-keys"] != kept["ssh-keys"] {
		t.Errorf("a refused setMetadata changed the metadata: %q %v", fp, items)
	}
}

func TestSetMetadataOnAMissingInstanceIs404(t *testing.T) {
	s, _ := instanceServer(t)
	makeInstanceNetwork(t, s)
	rec, _ := call(t, s, "POST", zonePath+"/instances/nope/setMetadata",
		setMetadataBody("AAAA", map[string]string{"ssh-keys": newKeys}))
	if rec.Code != 404 {
		t.Fatalf("setMetadata on a missing instance = %d, want 404: %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "does not implement") {
		t.Errorf("a missing instance was reported as an unimplemented verb: %s", rec.Body)
	}
}

// The change is saved with --persist: a server that loads the same data
// directory reads the new keys and the new fingerprint.
func TestSetMetadataSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	open := func() *Server {
		bus := core.NewBus(100)
		store, err := core.NewStore(bus, dir)
		if err != nil {
			t.Fatal(err)
		}
		s := New(Config{PublicURL: base}, store, bus)
		f := docker.NewFakeFor(t)
		f.Images["debian:12"] = true
		f.Images[DefaultInstanceImage] = true
		f.ExecAny = true
		s.UseDocker(f)
		return s
	}
	s := open()
	runInstance(t, s)
	fp, _ := metadataOf(t, s)
	must(t, s, "POST", zonePath+"/instances/web/setMetadata",
		setMetadataBody(fp, map[string]string{"ssh-keys": newKeys}))
	fp2, _ := metadataOf(t, s)

	reloaded := open()
	got, items := metadataOf(t, reloaded)
	if items["ssh-keys"] != newKeys {
		t.Errorf("after a restart ssh-keys = %q, want %q", items["ssh-keys"], newKeys)
	}
	if got != fp2 {
		t.Errorf("after a restart the fingerprint is %q, want %q", got, fp2)
	}
}

// gcloud sends the SAME fingerprint in the URL-safe base64 alphabet.
//
// Measured with gcloud 592.0.0 (`compute instances add-metadata web
// --metadata owner=team-a --log-http`): the GET returned
// "fingerprint":"a28+4ER7HE8=" and the setMetadata that followed sent
// "fingerprint": "a28-4ER7HE8=" -- gcloud's generated client declares the
// field as BYTES (compute_v1_messages.py, `fingerprint =
// _messages.BytesField(1)`), decodes it and re-encodes it URL-safe. A
// string comparison refused it with 412 conditionNotMet, so the
// fingerprint is compared as the BYTES it encodes.
func TestSetMetadataAcceptsAURLSafeFingerprint(t *testing.T) {
	s, _ := instanceServer(t)
	runInstance(t, s)
	fp, _ := metadataOf(t, s)
	// Make sure the stored value has a character the two alphabets spell
	// differently, or this would pass for the wrong reason.
	for i := 0; !strings.ContainsAny(fp, "+/"); i++ {
		if i > 50 {
			t.Fatal("could not get a fingerprint containing + or /")
		}
		must(t, s, "POST", zonePath+"/instances/web/setMetadata",
			setMetadataBody(fp, map[string]string{"ssh-keys": newKeys, "n": strings.Repeat("x", i)}))
		fp, _ = metadataOf(t, s)
	}
	urlSafe := strings.NewReplacer("+", "-", "/", "_").Replace(fp)
	rec, _ := call(t, s, "POST", zonePath+"/instances/web/setMetadata",
		setMetadataBody(urlSafe, map[string]string{"ssh-keys": newKeys, "owner": "team-a"}))
	if rec.Code != 200 {
		t.Fatalf("the current fingerprint in the URL-safe alphabet (%q for %q) was refused: %d %s",
			urlSafe, fp, rec.Code, rec.Body)
	}
	if _, items := metadataOf(t, s); items["owner"] != "team-a" {
		t.Errorf("metadata after a URL-safe fingerprint = %v", items)
	}
}
