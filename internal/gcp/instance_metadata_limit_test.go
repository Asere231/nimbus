package gcp

import (
	"strings"
	"testing"
)

// Metadata has documented SIZE LIMITS and Nimbus enforced none.
//
// From docs.cloud.google.com/compute/docs/metadata/setting-custom-metadata,
// read 2026-12-10, verbatim: "Compute Engine enforces a combined total limit
// of 512 KB for all metadata entries"; "Each metadata `key` has a maximum
// limit of 128 bytes"; "Each metadata `value` has a maximum limit of
// 256 KB." The page gives NO error code or message for exceeding one -- it
// says only that for SSH keys "you won't be able to add more SSH keys" --
// so the 400 and the wording are Nimbus's choice, and the message says so.
//
// A startup script counts towards the total: the page says script contents
// provided directly "might also be stored as custom metadata and count
// toward these size limitations".

func metadataValueOfSize(n int) string { return strings.Repeat("x", n) }

func TestMetadataRefusesAnOversizeValue(t *testing.T) {
	s, _ := instanceServer(t)
	runInstance(t, s)
	fp, before := metadataOf(t, s)

	rec, doc := call(t, s, "POST", zonePath+"/instances/web/setMetadata",
		setMetadataBody(fp, map[string]string{"big": metadataValueOfSize(maxMetadataValue + 1)}))
	if rec.Code != 400 {
		t.Fatalf("an oversize value = %d, want 400: %s", rec.Code, truncate(rec.Body.String()))
	}
	if !strings.Contains(rec.Body.String(), "256 KB") {
		t.Errorf("the refusal does not name the documented 256 KB value limit: %v", doc)
	}
	if _, after := metadataOf(t, s); len(after) != len(before) {
		t.Errorf("a refused setMetadata changed the metadata: %v", after)
	}

	// One byte under the limit is accepted, so the boundary is the limit
	// itself and not an approximation of it.
	must(t, s, "POST", zonePath+"/instances/web/setMetadata",
		setMetadataBody(fp, map[string]string{"big": metadataValueOfSize(maxMetadataValue)}))
}

func TestMetadataRefusesAnOversizeKey(t *testing.T) {
	s, _ := instanceServer(t)
	runInstance(t, s)
	fp, _ := metadataOf(t, s)

	rec, doc := call(t, s, "POST", zonePath+"/instances/web/setMetadata",
		setMetadataBody(fp, map[string]string{strings.Repeat("k", maxMetadataKey+1): "v"}))
	if rec.Code != 400 {
		t.Fatalf("an oversize key = %d, want 400: %s", rec.Code, truncate(rec.Body.String()))
	}
	if !strings.Contains(rec.Body.String(), "128 bytes") {
		t.Errorf("the refusal does not name the documented 128 byte key limit: %v", doc)
	}
	must(t, s, "POST", zonePath+"/instances/web/setMetadata",
		setMetadataBody(fp, map[string]string{strings.Repeat("k", maxMetadataKey): "v"}))
}

// The TOTAL is a separate limit, and the case that matters: several values
// each inside the per-value limit can still exceed it together.
func TestMetadataRefusesAnOversizeTotal(t *testing.T) {
	s, _ := instanceServer(t)
	runInstance(t, s)
	fp, _ := metadataOf(t, s)

	items := map[string]string{}
	for i := 0; i < 3; i++ {
		items[string(rune('a'+i))] = metadataValueOfSize(maxMetadataValue)
	}
	rec, doc := call(t, s, "POST", zonePath+"/instances/web/setMetadata", setMetadataBody(fp, items))
	if rec.Code != 400 {
		t.Fatalf("an oversize total = %d, want 400: %s", rec.Code, truncate(rec.Body.String()))
	}
	if !strings.Contains(rec.Body.String(), "512 KB") {
		t.Errorf("the refusal does not name the documented 512 KB total: %v", doc)
	}
	// Each value on its own is legal, which is what makes the total its
	// own limit rather than a consequence of the per-value one.
	if maxMetadataValue > maxMetadataTotal {
		t.Fatalf("this test proves nothing unless a single legal value fits in the total")
	}
}

// The limits apply to a CREATE too, not only to setMetadata: an instance
// could otherwise be created over the limit and never be refused.
func TestAnInsertRefusesOversizeMetadata(t *testing.T) {
	s, _ := instanceServer(t)
	makeInstanceNetwork(t, s)
	body := strings.Replace(insertInstanceBody,
		`{"key": "startup-script", "value": "echo hello > /var/log/nimbus-startup.log"}`,
		`{"key": "startup-script", "value": "`+metadataValueOfSize(maxMetadataValue+1)+`"}`, 1)
	if !strings.Contains(body, metadataValueOfSize(maxMetadataValue+1)) {
		t.Fatal("the oversize value did not reach the insert body, so this test would prove nothing")
	}
	rec, _ := call(t, s, "POST", zonePath+"/instances", body)
	if rec.Code != 400 {
		t.Fatalf("an insert with oversize metadata = %d, want 400: %s", rec.Code, truncate(rec.Body.String()))
	}
	if rec2, _ := call(t, s, "GET", zonePath+"/instances/web", ""); rec2.Code != 404 {
		t.Errorf("a refused insert created the instance anyway: %d", rec2.Code)
	}
}

func truncate(s string) string {
	if len(s) > 300 {
		return s[:300] + "..."
	}
	return s
}
