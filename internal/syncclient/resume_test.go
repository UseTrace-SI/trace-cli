package syncclient

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
)

// flakyHistory serves one snapshot with several files. fail decides, per blob
// request, whether to answer with an error instead.
type flakyHistory struct {
	objects map[string][]byte
	tree    string
	served  map[string]int
	fail    func(hash string) (*http.Response, error)
}

func newFlakyHistory(t *testing.T) *flakyHistory {
	t.Helper()
	h := &flakyHistory{objects: map[string][]byte{}, served: map[string]int{}}
	add := func(b []byte) string {
		sum := sha256.Sum256(b)
		hash := hex.EncodeToString(sum[:])
		h.objects[hash] = b
		return hash
	}
	files := manifest.Manifest{}
	for _, name := range []string{"a.go", "b.go", "c.go", "d.go"} {
		files[name] = manifest.Entry{Hash: blob.Hash(add([]byte("package " + name))), Mode: 0644}
	}
	tree, err := json.Marshal(files)
	if err != nil {
		t.Fatal(err)
	}
	h.tree = add(tree)
	return h
}

func (h *flakyHistory) client(resume string) *Client {
	reply := func(status int, v any) (*http.Response, error) {
		b, _ := json.Marshal(v)
		return &http.Response{StatusCode: status, Status: http.StatusText(status), Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
	}
	return &Client{
		Config:     Config{Endpoint: "https://trace.example", Remote: "owner/repo", Mode: "personal", ConnectionID: "conn"},
		Token:      "token",
		ResumeDir:  resume,
		retryDelay: time.Millisecond,
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			q := r.URL.Query()
			switch r.URL.Path {
			case "/v1/sync/rows":
				rows := []Row{}
				if q.Get("table") == "keyframes" && q.Get("after") == "" {
					data, _ := json.Marshal(map[string]any{"id": "K1", "seq": 1, "manifest_hash": h.tree, "tag": "turn", "created_at": 1})
					rows = append(rows, Row{Table: "keyframes", ID: "K1", Data: data})
				}
				return reply(200, map[string]any{"rows": rows, "next": nil})
			case "/v1/sync/blobs/list":
				hashes := make([]string, 0, len(h.objects))
				for hash := range h.objects {
					hashes = append(hashes, hash)
				}
				sort.Strings(hashes)
				return reply(200, map[string]any{"hashes": hashes, "next": nil})
			}
			hash := q.Get("hash")
			if h.fail != nil {
				if resp, err := h.fail(hash); resp != nil || err != nil {
					return resp, err
				}
			}
			h.served[hash]++
			return reply(200, map[string]any{"hash": hash, "payload": base64.StdEncoding.EncodeToString(h.objects[hash])})
		})},
	}
}

func busy(code string) *http.Response {
	return &http.Response{StatusCode: 503, Status: "503 Service Unavailable", Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":"` + code + `"}`))}
}

func TestPullRetriesTemporaryFailures(t *testing.T) {
	h := newFlakyHistory(t)
	failures := 0
	h.fail = func(string) (*http.Response, error) {
		switch failures++; failures {
		case 1:
			return busy("unavailable"), nil
		case 2:
			return nil, errors.New("connection reset")
		}
		return nil, nil
	}
	blobs, _, err := h.client("").Pull(context.Background(), filepath.Join(t.TempDir(), ".trace"), "")
	if err != nil || blobs != len(h.objects) {
		t.Fatalf("blobs=%d err=%v", blobs, err)
	}
}

func TestInterruptedPullResumesWithoutDownloadingAgain(t *testing.T) {
	h := newFlakyHistory(t)
	resume := filepath.Join(t.TempDir(), "trace-pull")
	target := filepath.Join(t.TempDir(), ".trace")
	h.fail = func(string) (*http.Response, error) {
		if len(h.served) == 3 {
			return nil, errors.New("connection reset")
		}
		return nil, nil
	}
	if _, _, err := h.client(resume).Pull(context.Background(), target, ""); err == nil {
		t.Fatal("pull succeeded although the connection stayed down")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("interrupted pull left partial history: %v", err)
	}
	h.fail = nil
	if _, _, err := h.client(resume).Pull(context.Background(), target, ""); err != nil {
		t.Fatal(err)
	}
	for hash := range h.objects {
		if h.served[hash] != 1 {
			t.Errorf("object %s was downloaded %d times", hash[:8], h.served[hash])
		}
	}
	if left, _ := os.ReadDir(resume); len(left) != 0 {
		t.Fatalf("resume directory still holds %d entries", len(left))
	}
}

func TestPullKeepsNothingAfterInvalidData(t *testing.T) {
	h := newFlakyHistory(t)
	resume := filepath.Join(t.TempDir(), "trace-pull")
	h.objects[h.tree] = []byte("not the snapshot")
	calls := 0
	h.fail = func(string) (*http.Response, error) { calls++; return nil, nil }
	if _, _, err := h.client(resume).Pull(context.Background(), filepath.Join(t.TempDir(), ".trace"), ""); err == nil {
		t.Fatal("accepted an object with the wrong content")
	}
	if left, _ := os.ReadDir(resume); len(left) != 0 {
		t.Fatal("objects of a rejected download were kept")
	}
	h = newFlakyHistory(t)
	calls = 0
	h.fail = func(string) (*http.Response, error) { calls++; return busy("blob_unavailable"), nil }
	if _, _, err := h.client("").Pull(context.Background(), filepath.Join(t.TempDir(), ".trace"), ""); err == nil || calls != 1 {
		t.Fatalf("a missing object must fail at once: %d calls, %v", calls, err)
	}
}
