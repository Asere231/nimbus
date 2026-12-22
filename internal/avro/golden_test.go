package avro

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// The bytes below were READ BACK by the reader that will really read them:
// azure-storage-blob 12.31.1's own vendored Avro (DataFileReader with
// DatumReader), on 2026-12-22, which returned
// {'n': -128, 's': 'héllo', 'm': {'a': '1', 'b': '2'}}.
//
// That is why this test is bytes rather than a round trip through a reader of
// Nimbus's own: a writer and a reader written together agree with each other
// whatever they both get wrong, and there is no Avro reader here to round
// trip through. Pinning the bytes a real reader accepted is the only thing
// that can fail when the encoding drifts.
const goldenSchema = `{"type":"record","name":"G","fields":[{"name":"n","type":"long"},{"name":"s","type":"string"},{"name":"m","type":{"type":"map","values":"string"}}]}`

const goldenHex = "4f626a0104146176726f2e636f646563086e756c6c166176726f2e736368656d61a8027b2274797065223a227265636f7264222c226e616d65223a2247222c226669656c6473223a5b7b226e616d65223a226e222c2274797065223a226c6f6e67227d2c7b226e616d65223a2273222c2274797065223a22737472696e67227d2c7b226e616d65223a226d222c2274797065223a7b2274797065223a226d6170222c2276616c756573223a22737472696e67227d7d5d7d00000102030405060708090a0b0c0d0e0f0226ff010c68c3a96c6c6f04026102310262023200000102030405060708090a0b0c0d0e0f"

func TestTheBytesAreWhatARealReaderAccepted(t *testing.T) {
	var sync [SyncSize]byte
	for i := range sync {
		sync[i] = byte(i)
	}
	var buf bytes.Buffer
	w, err := newWriterWithSync(&buf, goldenSchema, sync)
	if err != nil {
		t.Fatal(err)
	}
	// -128 exercises the zigzag varint past one byte, the string is UTF-8 past
	// ASCII, and the map's keys are given out of order so the sort is covered.
	if err := w.Append(map[string]any{"n": int64(-128), "s": "héllo", "m": map[string]string{"b": "2", "a": "1"}}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	got := hex.EncodeToString(buf.Bytes())
	if got != goldenHex {
		t.Errorf("the encoding has changed from what a real reader accepted.\n got %s\nwant %s", got, goldenHex)
	}
}
