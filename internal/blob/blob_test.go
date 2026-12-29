package blob

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestScratchReadsHistoryWithoutWritingIt(t *testing.T) {
	src, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	original := bytes.Repeat([]byte("a"), chunkThreshold*2)
	h, err := src.Put(bytes.NewReader(original))
	if err != nil {
		t.Fatal(err)
	}
	chunks, err := src.Chunks(h)
	if err != nil || len(chunks) < 2 {
		t.Fatalf("expected a chunked blob, got %v, %v", chunks, err)
	}
	p, _ := src.objectPath(h)
	ch, _ := src.chunkPath(chunks[0])
	old := time.Unix(1000000000, 0)
	for _, path := range []string{p, ch} {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	reader, err := OpenReadOnly(src.Dir())
	if err != nil {
		t.Fatal(err)
	}
	_, put := reader.Put(bytes.NewReader(original))
	_, putBytes := reader.PutBytes(original)
	for _, err := range []error{put, putBytes, reader.PutChunk(h, original), reader.PutChunked(h, chunks)} {
		if !errors.Is(err, os.ErrPermission) {
			t.Errorf("read-only write error = %v", err)
		}
	}
	tmp, err := reader.Scratch()
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp.Dir())
	if got, err := tmp.Chunks(h); err != nil || !slices.Equal(got, chunks) || !tmp.Has(h) || !tmp.HasChunk(chunks[0]) {
		t.Fatalf("recorded chunks unavailable: %v, %v", got, err)
	}
	for _, data := range [][]byte{original, append(bytes.Clone(original), 'b'), []byte("local draft")} {
		hash, err := tmp.Put(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if src.Has(hash) != (hash == h) {
			t.Fatal("temporary object appeared in recorded history")
		}
		r, err := tmp.Get(hash)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r)
		if err := errors.Join(err, r.Close()); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("reading temporary or recorded object: %v", err)
		}
	}
	for _, path := range []string{p, ch} {
		st, err := os.Stat(path)
		if err != nil || !st.ModTime().Equal(old) {
			t.Fatalf("preview renewed a recorded object: %s, %v", path, err)
		}
	}
}

func TestPutStreamsLargeContent(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, maxMemoryPutBytes+1024)
	for i := range data {
		data[i] = byte(i % 251)
	}
	h, err := s.Put(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Get(h)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	if !bytes.Equal(got, data) {
		t.Fatal("large blob content changed")
	}
	if again, err := s.Put(bytes.NewReader(data)); err != nil || again != h {
		t.Fatalf("large blob not deduplicated: %q %v", again, err)
	}
	leftovers, err := filepath.Glob(filepath.Join(dir, ".*-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("temporary files left behind: %v", leftovers)
	}
}

func TestPutGet(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"empty", nil}, {"text", []byte("hello\nworld")}, {"binary", []byte{0, 1, 2, 255}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			h, err := s.PutBytes(tc.data)
			if err != nil {
				t.Fatal(err)
			}
			h2, err := s.PutBytes(tc.data)
			if err != nil {
				t.Fatal(err)
			}
			if h != h2 || !s.Has(h) {
				t.Fatal("blob not deduplicated")
			}
			r, err := s.Get(h)
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(r)
			if err != nil {
				t.Fatal(err)
			}
			r.Close()
			if string(got) != string(tc.data) {
				t.Fatalf("got %q", got)
			}
			p, _ := s.objectPath(h)
			if _, err := os.Stat(filepath.Dir(p)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestChunksRejectsOversizedManifestBeforeUnmarshal(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := Hash(strings.Repeat("a", 64))
	p, err := s.objectPath(h)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	// Write a >8 MiB file starting with '{' (invalid JSON at truncation point).
	// Size check must fire BEFORE json.Unmarshal.
	oversized := make([]byte, 8*1024*1024+128)
	oversized[0] = '{'
	for i := 1; i < len(oversized); i++ {
		oversized[i] = ' '
	}
	if err := os.WriteFile(p, oversized, 0600); err != nil {
		t.Fatal(err)
	}
	_, err = s.Chunks(h)
	if err == nil || !strings.Contains(err.Error(), "exceeds 8 MiB") {
		t.Fatalf("Chunks(oversized) err = %v, want 'exceeds 8 MiB'", err)
	}
	_, err = s.Get(h)
	if err == nil || !strings.Contains(err.Error(), "exceeds 8 MiB") {
		t.Fatalf("Get(oversized) err = %v, want 'exceeds 8 MiB'", err)
	}
}
