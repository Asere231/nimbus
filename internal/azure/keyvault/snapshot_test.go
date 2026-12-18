package keyvault

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

// A reader must not be handed the STORED object, because a write can change
// it underneath them.
//
// Certificates were given a snapshot on 2026-12-13 and keys, secrets and
// issuers were not. The gap was recorded as read-in-the-code and NOT
// reproduced -- "three -race runs of twelve concurrent writes and reads did
// not show it". It reproduces at once once the right thing is marshalled: the
// mutation lands on the VERSION, not on the key, so a reader that serialises
// only the key never touches the racing field. Measured 2026-12-17, this test
// against the pre-change code: ELEVEN data races.
//
// Note the certificate pattern cannot be copied as it stands. Its comment
// says "The versions themselves are shared, because nothing changes one once
// it is stored", which is TRUE of certificates -- the PATCH handler is inert
// -- and FALSE of keys and secrets, where UpdateKey and UpdateVersion mutate
// a stored version's Ops, Tags, ContentType and attributes in place. So those
// two copy one level deeper.
func TestAReaderIsNotHandedTheStoredKey(t *testing.T) {
	v := NewStore().CreateVault("v1")
	if _, err := v.CreateKey("k", "RSA", "", 2048, []string{"sign"}, nil, Attributes{}); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 200; n++ {
				v.UpdateKey("k", "", []string{"sign", "verify"}, map[string]string{"a": "b"}, Attributes{})
			}
		}()
	}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 200; n++ {
				for _, ver := range v.Key("k").Versions {
					_, _ = json.Marshal(ver)
				}
			}
		}()
	}
	wg.Wait()
}

// The same for a secret, whose UpdateVersion mutates ContentType and Tags.
func TestAReaderIsNotHandedTheStoredSecret(t *testing.T) {
	v := NewStore().CreateVault("v1")
	v.SetSecret("s", "value", "text/plain", nil, Attributes{})

	ct := "application/json"
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 200; n++ {
				v.UpdateVersion("s", "", &ct, map[string]string{"a": "b"}, Attributes{})
			}
		}()
	}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 200; n++ {
				for _, ver := range v.Secret("s").Versions {
					_, _ = json.Marshal(ver)
				}
			}
		}()
	}
	wg.Wait()
}

// And an issuer -- which, measured, was NOT broken.
//
// The PUT handler already copies before changing anything (`copied :=
// *existing`, certissuer.go) and then calls SetIssuer, which REPLACES the map
// entry rather than mutating what is there, so a reader holding the stored
// record was reading something nobody writes to. An injection handing out the
// stored pointer leaves this test green, correctly. It is kept because it
// pins the invariant -- no stored object escapes an accessor -- rather than
// because it reproduces a fault, and saying so is better than inventing an
// assertion to justify the snapshot.
func TestAReaderIsNotHandedTheStoredIssuer(t *testing.T) {
	v := NewStore().CreateVault("v1")
	v.SetIssuer(&CertIssuer{Name: "ca", Provider: "Test"})

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 200; n++ {
				yes := true
				v.SetIssuer(&CertIssuer{Name: "ca", Provider: "Test",
					Attributes: &IssuerAttributes{Enabled: &yes}})
			}
		}()
	}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 200; n++ {
				_, _ = json.Marshal(v.Issuer("ca"))
			}
		}()
	}
	wg.Wait()
}

// A reader's copy must be ITS OWN, so a write that lands afterwards does not
// reach back into what the reader already holds. The race detector cannot
// assert this -- a sequential test has no race to find -- so it is asserted
// directly, which is the recipe this repo uses wherever a timing test would
// only sometimes fail.
func TestAReadersCopyDoesNotChangeUnderThem(t *testing.T) {
	v := NewStore().CreateVault("v1")
	if _, err := v.CreateKey("k", "RSA", "", 2048, []string{"sign"}, nil, Attributes{}); err != nil {
		t.Fatal(err)
	}
	held := v.Key("k")
	before := append([]string(nil), held.Versions[0].Ops...)

	v.UpdateKey("k", "", []string{"encrypt", "decrypt"}, nil, Attributes{})

	if got := held.Versions[0].Ops; !equalStrings(got, before) {
		t.Errorf("the reader's key_ops changed from %v to %v under them", before, got)
	}
	if fresh := v.Key("k").Versions[0].Ops; equalStrings(fresh, before) {
		t.Fatalf("the update did not land at all: still %v", fresh)
	}

	// The same for a secret's content type.
	v.SetSecret("s", "value", "text/plain", nil, Attributes{})
	sec := v.Secret("s")
	ct := "application/json"
	v.UpdateVersion("s", "", &ct, nil, Attributes{})
	if got := sec.Versions[0].ContentType; got != "text/plain" {
		t.Errorf("the reader's content type changed to %q under them", got)
	}

	// And a rotation policy, which belongs to the KEY rather than a version.
	k := v.Key("k")
	v.SetRotationPolicy("k", &RotationPolicy{}, time.Now().UTC())
	if k.Policy != nil {
		t.Error("a policy set afterwards reached a key the reader already held")
	}
}

// A certificate's delete and recover hand out the stored object, which the
// 2026-12-13 snapshot did not cover: only the read accessors got one. The
// handler then wrote RecoveryID onto whatever came back, outside the lock.
func TestDeleteAndRecoverHandOutACopyToo(t *testing.T) {
	v := NewStore().CreateVault("v1")
	v.AddCertificate("c", &KeyVersion{Version: "kv"}, &SecretVersion{Version: "sv"},
		&CertVersion{KeyVersion: "kv", SecretVersion: "sv"})
	if _, err := v.CreateKey("k", "RSA", "", 2048, []string{"sign"}, nil, Attributes{}); err != nil {
		t.Fatal(err)
	}
	v.SetSecret("s", "value", "", nil, Attributes{})

	for _, tc := range []struct {
		name string
		del  func() any
		back func() any
	}{
		{"certificate", func() any { return v.DeleteCertificate("c", "https://v1/deletedcertificates/c", time.Hour) }, func() any { return v.Certificate("c") }},
		{"key", func() any { return v.DeleteKey("k", "https://v1/deletedkeys/k", time.Hour) }, func() any { return v.Key("k") }},
		{"secret", func() any { return v.DeleteSecret("s", "https://v1/deletedsecrets/s", time.Hour) }, func() any { return v.Secret("s") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.del()
			if got == nil {
				t.Fatal("nothing was deleted")
			}
			// RecoveryID is filled by the MUTATOR now, under the lock,
			// rather than by the handler writing to whatever came back.
			if id := recoveryIDOf(got); !strings.Contains(id, "deleted") {
				t.Errorf("the deleted %s carries RecoveryID %q, which the handler used to write outside the lock", tc.name, id)
			}
		})
	}
}

func recoveryIDOf(x any) string {
	switch v := x.(type) {
	case *Certificate:
		return v.RecoveryID
	case *Key:
		return v.RecoveryID
	case *Secret:
		return v.RecoveryID
	}
	return ""
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// What a delete HANDS OUT must be a copy too, not only carry the right
// recovery id.
//
// TestDeleteAndRecoverHandOutACopyToo asserts the id, which is filled under
// the lock and is therefore right whether or not the object is copied -- so
// an injection returning the stored pointer left it green. This is the case
// that distinguishes them: a write landing afterwards must not reach what the
// caller already holds.
func TestWhatADeleteHandsOutIsACopy(t *testing.T) {
	v := NewStore().CreateVault("v1")
	v.AddCertificate("c", &KeyVersion{Version: "kv"}, &SecretVersion{Version: "sv"},
		&CertVersion{KeyVersion: "kv", SecretVersion: "sv"})

	held := v.DeleteCertificate("c", "https://v1/deletedcertificates/c", time.Hour)
	if held == nil {
		t.Fatal("nothing was deleted")
	}
	// Recovering clears Deleted on the STORED object. The copy the delete
	// handed out must still say it was deleted.
	if v.RecoverCertificate("c") == nil {
		t.Fatal("the certificate could not be recovered")
	}
	if held.Deleted.IsZero() {
		t.Error("the recover reached back into the object the delete handed out")
	}

	// And the same for a key and a secret.
	if _, err := v.CreateKey("k", "RSA", "", 2048, []string{"sign"}, nil, Attributes{}); err != nil {
		t.Fatal(err)
	}
	k := v.DeleteKey("k", "https://v1/deletedkeys/k", time.Hour)
	v.RecoverKey("k")
	if k.Deleted.IsZero() {
		t.Error("the recover reached back into the key the delete handed out")
	}

	v.SetSecret("s", "value", "", nil, Attributes{})
	s := v.DeleteSecret("s", "https://v1/deletedsecrets/s", time.Hour)
	v.RecoverSecret("s")
	if s.Deleted.IsZero() {
		t.Error("the recover reached back into the secret the delete handed out")
	}
}
