package blob

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"testing"

	"github.com/klauspost/compress/zstd"
)

type smallReads struct{ io.Reader }

func (r smallReads) Read(p []byte) (int, error) {
	if len(p) > 113 {
		p = p[:113]
	}
	return r.Reader.Read(p)
}

func TestDecompressedObjectsAreBounded(t *testing.T) {
	for _, tc := range []struct {
		name  string
		size  int
		chunk bool
	}{{"legacy", 9 << 20, false}, {"chunk", 65 << 10, true}} {
		t.Run(tc.name, func(t *testing.T) {
			data := bytes.Repeat([]byte("x"), tc.size)
			digest := sha256.Sum256(data)
			h := Hash(hex.EncodeToString(digest[:]))
			bs, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			p, err := bs.objectPath(h)
			if tc.chunk {
				p, err = bs.chunkPath(h)
			}
			if err != nil {
				t.Fatal(err)
			}
			encoder, err := zstd.NewWriter(nil)
			if err != nil {
				t.Fatal(err)
			}
			compressed := encoder.EncodeAll(data, nil)
			encoder.Close()
			if err := writeObject(p, compressed); err != nil {
				t.Fatal(err)
			}
			var reader io.ReadCloser
			if tc.chunk {
				reader, err = bs.GetChunk(h)
			} else {
				reader, err = bs.Get(h)
			}
			if err != nil {
				return
			} // Rejecting an excessive frame up front is valid.
			defer reader.Close()
			if _, err := io.Copy(io.Discard, reader); err == nil {
				t.Fatal("accepted an oversized decompressed object")
			}
			if _, err := os.Stat(p); err != nil {
				t.Fatal(err)
			}
		})
	}
}
func TestStreamingPreservesChunkBoundaries(t *testing.T) {
	data := make([]byte, 2<<20)
	var x uint32 = 17
	for i := range data {
		x = x*1664525 + 1013904223
		data[i] = byte(x >> 24)
	}
	boundaries := chunkBoundaries(data)
	for _, reader := range []io.Reader{bytes.NewReader(data), smallReads{bytes.NewReader(data)}} {
		bs, err := Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		h, err := bs.Put(reader)
		if err != nil {
			t.Fatal(err)
		}
		chunks, err := bs.Chunks(h)
		if err != nil {
			t.Fatal(err)
		}
		if len(chunks) != len(boundaries)-1 {
			t.Fatalf("boundary count changed: %d %d", len(chunks), len(boundaries)-1)
		}
		for i, ch := range chunks {
			digest := sha256.Sum256(data[boundaries[i]:boundaries[i+1]])
			if string(ch) != hex.EncodeToString(digest[:]) {
				t.Fatalf("chunk %d changed across reader boundaries", i)
			}
		}
	}
}

func TestRollingHashDependsOnlyOnWindow(t *testing.T) {
	suffix := make([]byte, rollingWindow)
	for i := range suffix {
		suffix[i] = byte((i*37 + 13) & 0xff)
	}
	a := append([]byte("alpha prefix of arbitrary length 1234567890"), suffix...)
	b := append([]byte("completely different longer prefix zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"), suffix...)

	var ra, rb rollingHash
	var ha, hb uint64
	for _, ch := range a {
		ha = ra.push(ch)
	}
	for _, ch := range b {
		hb = rb.push(ch)
	}
	if ha != hb {
		t.Fatalf("rolling hash depends on bytes outside %d-byte window: %x != %x", rollingWindow, ha, hb)
	}
}

func TestRollingHashDeduplicatesInsertedPrefix(t *testing.T) {
	base := make([]byte, 512*1024)
	var x uint32 = 42
	for i := range base {
		x = x*1664525 + 1013904223
		base[i] = byte(x >> 24)
	}
	shifted := append([]byte("inserted-17-bytes"), base...)

	bs, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hBase, err := bs.Put(bytes.NewReader(base))
	if err != nil {
		t.Fatal(err)
	}
	hShifted, err := bs.Put(bytes.NewReader(shifted))
	if err != nil {
		t.Fatal(err)
	}
	baseChunks, err := bs.Chunks(hBase)
	if err != nil {
		t.Fatal(err)
	}
	shiftedChunks, err := bs.Chunks(hShifted)
	if err != nil {
		t.Fatal(err)
	}
	if len(baseChunks) < 8 {
		t.Fatalf("expected >=8 chunks for 512 KiB file, got %d", len(baseChunks))
	}
	baseSet := make(map[Hash]bool, len(baseChunks))
	for _, ch := range baseChunks {
		baseSet[ch] = true
	}
	shared := 0
	for _, ch := range shiftedChunks {
		if baseSet[ch] {
			shared++
		}
	}
	// After the first chunk absorbs the 17-byte prefix, subsequent cut points
	// must resynchronize so most chunks deduplicate.
	if shared*4 < len(baseChunks)*3 {
		t.Fatalf("prefix insertion broke CDC deduplication: shared %d/%d chunks", shared, len(baseChunks))
	}
	// Both blobs must still round-trip byte-for-byte.
	for name, tc := range map[string]struct {
		h    Hash
		want []byte
	}{"base": {hBase, base}, "shifted": {hShifted, shifted}} {
		r, err := bs.Get(tc.h)
		if err != nil {
			t.Fatalf("Get(%s): %v", name, err)
		}
		got, err := io.ReadAll(r)
		r.Close()
		if err != nil || !bytes.Equal(got, tc.want) {
			t.Fatalf("Get(%s) content mismatch: err=%v", name, err)
		}
	}
}
