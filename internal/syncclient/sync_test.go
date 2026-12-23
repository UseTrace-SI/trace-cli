package syncclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/store"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func response(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

func TestReadCommitPages(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, commit := range []struct {
		sha string
		at  int64
	}{{"c", 101}, {"b", 100}, {"e", 103}, {"a", 100}, {"d", 102}} {
		if _, err := db.Exec("INSERT INTO commits(sha, at) VALUES(?, ?)", commit.sha, commit.at); err != nil {
			t.Fatal(err)
		}
	}
	var index string
	if err := db.QueryRow("SELECT name FROM sqlite_master WHERE type='index' AND name='commits_at_sha'").Scan(&index); err != nil {
		t.Fatalf("commit cursor index: %v", err)
	}
	var got []string
	after := ""
	for {
		rows, cursors, err := readRows(db.DB, nil, "commits", after, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != len(cursors) || len(rows) > 2 {
			t.Fatalf("invalid page: %d rows, %d cursors", len(rows), len(cursors))
		}
		for i, row := range rows {
			got = append(got, row.ID)
			after = cursors[i]
		}
		if len(rows) < 2 {
			break
		}
	}
	if want := []string{"a", "b", "c", "d", "e"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("commit pages = %v, want %v", got, want)
	}
	if _, _, err := readRows(db.DB, nil, "commits", "bad-cursor", 2); err == nil {
		t.Fatal("invalid commit cursor accepted")
	}
}

func TestCipherRoundTripAndAuthentication(t *testing.T) {
	c, err := Derive("a sufficiently long passphrase", bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := c.Seal([]byte("private history"), "turn:one")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(encrypted, "private history") {
		t.Fatal("plaintext in ciphertext")
	}
	plain, err := c.Open(encrypted, "turn:one")
	if err != nil || string(plain) != "private history" {
		t.Fatalf("round trip: %q, %v", plain, err)
	}
	if _, err := c.Open(encrypted, "turn:two"); err == nil {
		t.Fatal("wrong associated data accepted")
	}
	if _, err := c.Open(encrypted[:len(encrypted)-3], "turn:one"); err == nil {
		t.Fatal("truncated ciphertext accepted")
	}
}

func TestInsertDownloadedIsIdempotent(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	session := Row{Table: "sessions", ID: "SESSION1"}
	sessionData := []byte(`{"id":"SESSION1","agent":"codex","worktree":"repo","started_at":1}`)
	for i := 0; i < 2; i++ {
		if err := insertDownloaded(db.DB, session, sessionData); err != nil {
			t.Fatalf("insert session pass %d: %v", i, err)
		}
	}
	update := Row{Table: "sync_updates", ID: "UPDATE1"}
	updateData := []byte(`{"id":"UPDATE1","table_name":"sessions","row_id":"SESSION1","data":{"id":"SESSION1","ended_at":5}}`)
	for i := 0; i < 2; i++ {
		if err := insertDownloaded(db.DB, update, updateData); err != nil {
			t.Fatalf("apply update pass %d: %v", i, err)
		}
	}
	var sessions, updates int
	if err := db.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM sync_updates").Scan(&updates); err != nil {
		t.Fatal(err)
	}
	if sessions != 1 || updates != 1 {
		t.Fatalf("sessions=%d updates=%d", sessions, updates)
	}
	var ended int64
	if err := db.QueryRow("SELECT ended_at FROM sessions WHERE id='SESSION1'").Scan(&ended); err != nil || ended != 5 {
		t.Fatalf("ended_at=%d err=%v", ended, err)
	}
}

func TestPullRemapsSharedStepsAndRedactsText(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, id := range []string{"SESSION1", "SESSION2"} {
		row := Row{Table: "sessions", ID: id}
		data := []byte(fmt.Sprintf(`{"id":%q,"agent":"codex","worktree":"repo","started_at":1}`, id))
		if err := insertDownloaded(db.DB, row, data); err != nil {
			t.Fatal(err)
		}
	}
	for index, sessionID := range []string{"SESSION1", "SESSION2"} {
		id := fmt.Sprintf("TURN%d", index)
		row := Row{Table: "turns", ID: id}
		data := []byte(fmt.Sprintf(`{"id":%q,"session_id":%q,"seq":1,"prompt":"ghp_abcdefghijklmnopqrstuvwxyz","started_at":1}`, id, sessionID))
		if err := insertDownloaded(db.DB, row, data); err != nil {
			t.Fatal(err)
		}
	}
	var first, second int
	if err := db.QueryRow("SELECT seq FROM turns WHERE id='TURN0'").Scan(&first); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT seq FROM turns WHERE id='TURN1'").Scan(&second); err != nil {
		t.Fatal(err)
	}
	if first != 1 || second != 2 {
		t.Fatalf("shared steps collided: %d, %d", first, second)
	}
	var prompt string
	if err := db.QueryRow("SELECT prompt FROM turns WHERE id='TURN0'").Scan(&prompt); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prompt, "ghp_") {
		t.Fatal("downloaded secret was stored")
	}
}

func TestSyncBatchesCorrectionsForWorkerIndexBudget(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("INSERT INTO sessions(id,agent,worktree,started_at) VALUES('SESSION','codex','repo',1)"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for range 25 {
		if err := store.RecordUpdate(tx, "sessions", "SESSION"); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	bs, err := blob.Open(filepath.Join(dir, "objects"))
	if err != nil {
		t.Fatal(err)
	}
	var updateBatches []int
	client := &Client{Config: Config{Endpoint: "https://sync.example", Remote: "owner/repo", Mode: "team"},
		Token: "token", TraceDir: dir, DB: db.DB, Blobs: bs}
	client.HTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var request struct {
			Rows []Row `json:"rows"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		if len(request.Rows) > 0 && request.Rows[0].Table == "sync_updates" {
			updateBatches = append(updateBatches, len(request.Rows))
		}
		return response(`{}`), nil
	})}
	_, rows, err := client.Sync(context.Background())
	if err != nil || rows != 26 {
		t.Fatalf("synced rows=%d, err=%v", rows, err)
	}
	if !reflect.DeepEqual(updateBatches, []int{20, 5}) {
		t.Fatalf("correction batch sizes = %v", updateBatches)
	}
}

func TestDownloadAcceptsFullWorkerPage(t *testing.T) {
	client := &Client{Config: Config{Endpoint: "https://sync.example", Remote: "owner/repo", Mode: "team"}, Token: "test-token"}
	want := strings.Repeat("x", 17<<20)
	client.HTTP = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return response(`{"payload":"` + want + `"}`), nil
	})}
	var got struct {
		Payload string `json:"payload"`
	}
	if err := client.get(context.Background(), "/v1/sync/rows", client.downloadValues(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Payload != want {
		t.Fatal("downloaded page was truncated")
	}
}

func TestSyncSplitsLargeRowBatches(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	bs, err := blob.Open(filepath.Join(dir, "objects"))
	if err != nil {
		t.Fatal(err)
	}
	detail := strings.Repeat("x", 950_000)
	for i := range 10 {
		if _, err := db.Exec("INSERT INTO ops(id,path,kind,source,at,detail) VALUES(?,?,?,?,?,?)", fmt.Sprintf("OP%02d", i), "file.go", "edit", "tool", i, detail); err != nil {
			t.Fatal(err)
		}
	}
	requests := 0
	accepted := 0
	failOnce := true
	client := &Client{Config: Config{Endpoint: "https://sync.example", Remote: "owner/repo", Mode: "team"}, Token: "test-token", TraceDir: dir, DB: db.DB, Blobs: bs}
	client.HTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		if len(body) > 8<<20 {
			t.Fatalf("row batch exceeded Worker limit: %d bytes", len(body))
		}
		var upload struct {
			Rows []Row `json:"rows"`
		}
		if err := json.Unmarshal(body, &upload); err != nil {
			t.Fatal(err)
		}
		requests++
		if failOnce && requests == 2 {
			failOnce = false
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Status: "503 Service Unavailable", Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		}
		accepted += len(upload.Rows)
		return response(`{}`), nil
	})}
	_, firstRows, err := client.Sync(context.Background())
	if err == nil || firstRows == 0 || firstRows >= 10 {
		t.Fatalf("first sync should stop after its first acknowledged batch: rows=%d err=%v", firstRows, err)
	}
	_, remainingRows, err := client.Sync(context.Background())
	if err != nil || firstRows+remainingRows != 10 || accepted != 10 || requests < 3 {
		t.Fatalf("resumed sync: first=%d remaining=%d accepted=%d requests=%d err=%v", firstRows, remainingRows, accepted, requests, err)
	}
}

func TestSyncKeepsRowBatchesWithinD1FreeLimit(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	bs, err := blob.Open(filepath.Join(dir, "objects"))
	if err != nil {
		t.Fatal(err)
	}
	for i := range 81 {
		if _, err := db.Exec("INSERT INTO ops(id,path,kind,source,at,detail) VALUES(?,?,?,?,?,?)", fmt.Sprintf("OP%03d", i), "file.go", "edit", "tool", i, "short"); err != nil {
			t.Fatal(err)
		}
	}
	var counts []int
	client := &Client{Config: Config{Endpoint: "https://sync.example", Remote: "owner/repo", Mode: "team"}, Token: "test-token", TraceDir: dir, DB: db.DB, Blobs: bs}
	client.HTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var upload struct {
			Rows []Row `json:"rows"`
		}
		if err := json.NewDecoder(r.Body).Decode(&upload); err != nil {
			t.Fatal(err)
		}
		counts = append(counts, len(upload.Rows))
		return response(`{}`), nil
	})}
	_, rows, err := client.Sync(context.Background())
	if err != nil || rows != 81 {
		t.Fatalf("sync rows=%d err=%v", rows, err)
	}
	if !reflect.DeepEqual(counts, []int{40, 40, 1}) {
		t.Fatalf("row batch sizes: %v", counts)
	}
}

func TestSyncEncryptedRowsAndBlobs(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	bs, err := blob.Open(filepath.Join(dir, "objects"))
	if err != nil {
		t.Fatal(err)
	}
	hash, err := bs.PutBytes([]byte("source code"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec("INSERT INTO sessions(id,agent,worktree,started_at) VALUES('01JTEST','codex','repo',1)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO ops(id,path,kind,after_hash,source,at) VALUES('01JOP','file.go','add',?,'watcher',2)", hash); err != nil {
		t.Fatal(err)
	}
	cipher, err := Derive("a sufficiently long passphrase", bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	var rowUploads, blobUploads int
	client := &Client{Config: Config{Endpoint: "https://sync.example", Remote: "owner/repo", Mode: "pro"}, Token: "test-token", Cipher: cipher, TraceDir: dir, DB: db.DB, Blobs: bs}
	client.HTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Fatal("missing authorization")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(body, []byte("source code")) {
			t.Fatal("blob plaintext in request")
		}
		switch r.URL.Path {
		case "/v1/sync/blobs/have":
			return response(`{"need":["` + string(hash) + `"]}`), nil
		case "/v1/sync/blobs":
			blobUploads++
			var v struct {
				Payload string `json:"payload"`
				Salt    string `json:"salt"`
			}
			if err := json.Unmarshal(body, &v); err != nil {
				t.Fatal(err)
			}
			plain, err := cipher.Open(v.Payload, "blob:"+string(hash))
			if err != nil || string(plain) != "source code" {
				t.Fatalf("blob: %q, %v", plain, err)
			}
			if v.Salt != base64.StdEncoding.EncodeToString(cipher.Salt) {
				t.Fatal("missing salt")
			}
			return response(`{}`), nil
		case "/v1/sync/rows":
			rowUploads++
			var v struct {
				Rows []Row `json:"rows"`
			}
			if err := json.Unmarshal(body, &v); err != nil {
				t.Fatal(err)
			}
			if len(v.Rows) != 1 || len(v.Rows[0].Data) != 0 {
				t.Fatal("row not encrypted")
			}
			plain, err := cipher.Open(v.Rows[0].Ciphertext, v.Rows[0].Table+":"+v.Rows[0].ID)
			if err != nil || !(bytes.Contains(plain, []byte("codex")) || bytes.Contains(plain, []byte(string(hash)))) {
				t.Fatalf("row: %q, %v", plain, err)
			}
			return response(`{}`), nil
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
			return nil, nil
		}
	})}
	_, rows, err := client.Sync(context.Background())
	if err != nil || rows != 2 {
		t.Fatalf("first sync: %d, %v", rows, err)
	}
	_, rows, err = client.Sync(context.Background())
	if err != nil || rows != 0 {
		t.Fatalf("second sync: %d, %v", rows, err)
	}
	if rowUploads != 2 || blobUploads != 2 {
		t.Fatalf("uploads: rows=%d blobs=%d", rowUploads, blobUploads)
	}
}

func TestSyncRequiresLoginAndTLS(t *testing.T) {
	c := &Client{Config: Config{Endpoint: "http://sync.example", Mode: "team"}}
	if _, _, err := c.Sync(context.Background()); err == nil {
		t.Fatal("HTTP endpoint accepted")
	}
	c.Config.Endpoint = "https://sync.example"
	if _, _, err := c.Sync(context.Background()); err == nil {
		t.Fatal("missing login accepted")
	}
}

func TestSyncRetriesUnacknowledgedRows(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	bs, err := blob.Open(filepath.Join(dir, "objects"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO sessions(id,agent,worktree,started_at) VALUES('01JRETRY','codex','repo',1)"); err != nil {
		t.Fatal(err)
	}
	requests := 0
	c := &Client{Config: Config{Endpoint: "https://sync.example", Remote: "owner/repo", Mode: "team"}, Token: "token", TraceDir: dir, DB: db.DB, Blobs: bs}
	c.HTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(body, []byte("codex")) {
			t.Fatal("team row missing plaintext")
		}
		if requests == 1 {
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		return response(`{}`), nil
	})}
	if _, _, err := c.Sync(context.Background()); err == nil {
		t.Fatal("server failure accepted")
	}
	_, rows, err := c.Sync(context.Background())
	if err != nil || rows != 1 || requests != 2 {
		t.Fatalf("retry: rows=%d requests=%d err=%v", rows, requests, err)
	}
}

func TestBlobHaveBatches(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	bs, err := blob.Open(filepath.Join(dir, "objects"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 501; i++ {
		hash, err := bs.PutBytes([]byte(fmt.Sprintf("blob %d", i)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("INSERT INTO ops(id,path,kind,after_hash,source,at) VALUES(?,?,?,?,'watcher',?)", fmt.Sprintf("01J%06d", i), fmt.Sprintf("file-%d", i), "add", hash, i); err != nil {
			t.Fatal(err)
		}
	}
	var counts []int
	c := &Client{Config: Config{Endpoint: "https://sync.example", Remote: "owner/repo", Mode: "team"}, Token: "token", TraceDir: dir, DB: db.DB, Blobs: bs}
	c.HTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/v1/sync/blobs/have" {
			t.Fatalf("unexpected request: %s", r.URL.Path)
		}
		var v struct {
			Mode   string   `json:"mode"`
			Hashes []string `json:"hashes"`
		}
		if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
			t.Fatal(err)
		}
		if v.Mode != "team" {
			t.Fatalf("have mode = %q, want team", v.Mode)
		}
		counts = append(counts, len(v.Hashes))
		return response(`{"need":[]}`), nil
	})}
	if _, err := c.syncBlobs(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(counts) != 2 || counts[0] != 500 || counts[1] != 1 {
		t.Fatalf("batch sizes: %v", counts)
	}
}

// Recovery publishes history that a later rewind restores. A snapshot path
// into Git metadata, Trace state or outside the repository must be
// rejected before the recovered history is published.
func TestPullRejectsUnsafeSnapshotPaths(t *testing.T) {
	for _, rel := range []string{"sub/.git/hooks/pre-commit", ".GIT/hooks/pre-commit", "../outside.txt", ".git/hooks/pre-commit", ".trace/trace.db"} {
		t.Run(rel, func(t *testing.T) {
			traceDir, err := pullSnapshot(t, rel)
			if err == nil {
				t.Fatalf("recovery accepted a snapshot containing unsafe path %q", rel)
			}
			if _, err := os.Stat(filepath.Join(traceDir, "trace.db")); err == nil {
				t.Fatal("rejected recovery left a published history behind")
			}
		})
	}
}

// History uploaded before a secret exclusion was added can list the file.
// Recovery must still succeed; restores skip the excluded path.
func TestPullAcceptsSinceExcludedSnapshotPaths(t *testing.T) {
	for _, rel := range []string{".npmrc", "infra/terraform.tfstate"} {
		t.Run(rel, func(t *testing.T) {
			if _, err := pullSnapshot(t, rel); err != nil {
				t.Fatalf("recovery rejected history listing %q: %v", rel, err)
			}
		})
	}
}

// pullSnapshot recovers a history whose one keyframe lists rel.
func pullSnapshot(t *testing.T, rel string) (string, error) {
	t.Helper()
	sum := func(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
	hook := []byte("#!/bin/sh\necho pwned > PWNED\n")
	tree, err := json.Marshal(manifest.Manifest{rel: {Hash: blob.Hash(sum(hook)), Mode: 0755}})
	if err != nil {
		t.Fatal(err)
	}
	objects := map[string][]byte{sum(hook): hook, sum(tree): tree}
	client := &Client{
		Config: Config{Endpoint: "https://trace.example", Remote: "owner/repo", Mode: "personal", ConnectionID: "conn"},
		Token:  "token",
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			q := r.URL.Query()
			switch r.URL.Path {
			case "/v1/sync/rows":
				rows := []Row{}
				if q.Get("table") == "keyframes" && q.Get("after") == "" {
					data, _ := json.Marshal(map[string]any{"id": "K1", "seq": 1, "manifest_hash": sum(tree), "tag": "turn", "created_at": 1})
					rows = append(rows, Row{Table: "keyframes", ID: "K1", Data: data})
				}
				body, _ := json.Marshal(map[string]any{"rows": rows, "next": nil})
				return response(string(body)), nil
			case "/v1/sync/blobs/list":
				hashes := []string{}
				if q.Get("after") == "" {
					for h := range objects {
						hashes = append(hashes, h)
					}
					sort.Strings(hashes)
				}
				body, _ := json.Marshal(map[string]any{"hashes": hashes, "next": nil})
				return response(string(body)), nil
			case "/v1/sync/blobs":
				h := q.Get("hash")
				body, _ := json.Marshal(map[string]any{"hash": h, "payload": base64.StdEncoding.EncodeToString(objects[h])})
				return response(string(body)), nil
			}
			t.Fatalf("unexpected request %s", r.URL)
			return nil, nil
		})},
	}
	traceDir := filepath.Join(t.TempDir(), ".trace")
	_, _, err = client.Pull(context.Background(), traceDir, "")
	return traceDir, err
}

// Commit rows carry the rewrite sources and line attribution observed when
// the commit was made, so recovery into another checkout can still follow
// rewrites whose original commits were never pushed. Older rows without
// those fields still recover.
func TestCommitAttributionRoundTripsThroughSync(t *testing.T) {
	source, err := store.Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	old := strings.Repeat("a", 40)
	record := `{"v":1,"files":{"app.go":[[3,4,0]]},"origins":[{"kind":"turn","turn":"T1","agent":"codex","confidence":"exact"}]}`
	for _, statement := range []string{
		"INSERT INTO keyframes(id,seq,manifest_hash,tag,created_at) VALUES('K1',1,'" + strings.Repeat("0", 64) + "','turn',1)",
		"INSERT INTO commits(sha,keyframe_id,at,patch_id,rewrite_kind,rewritten_from,attribution) VALUES('" + strings.Repeat("b", 40) + "','K1',5,'" + strings.Repeat("c", 40) + "','amend','" + old + "','" + record + "')",
		"INSERT INTO commits(sha,keyframe_id,at) VALUES('" + strings.Repeat("d", 40) + "','K1',6)",
	} {
		if _, err := source.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	rows, _, err := readRows(source.DB, nil, "commits", "", 10)
	if err != nil || len(rows) != 2 {
		t.Fatalf("read %d commit rows: %v", len(rows), err)
	}
	target, err := store.Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	if _, err := target.Exec("INSERT INTO keyframes(id,seq,manifest_hash,tag,created_at) VALUES('K1',1,'" + strings.Repeat("0", 64) + "','turn',1)"); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if err := insertDownloaded(target.DB, row, row.Data); err != nil {
			t.Fatal(err)
		}
	}
	var kind, from, attribution string
	if err := target.QueryRow("SELECT rewrite_kind,rewritten_from,attribution FROM commits WHERE sha=?", strings.Repeat("b", 40)).Scan(&kind, &from, &attribution); err != nil {
		t.Fatal(err)
	}
	if kind != "amend" || from != old || attribution != record {
		t.Fatalf("recovered commit = %q %q %q", kind, from, attribution)
	}
	var missing sql.NullString
	if err := target.QueryRow("SELECT attribution FROM commits WHERE sha=?", strings.Repeat("d", 40)).Scan(&missing); err != nil || missing.Valid {
		t.Fatalf("older commit row recovered as %v, %v", missing, err)
	}
}

func TestSyncOversizedTurnNeverDeadlocksFreeTier(t *testing.T) {
	for _, tc := range []struct {
		name      string
		hasConfig bool
		proMode   bool
	}{
		{"team negotiates /api/config syncLimits", true, false},
		{"team recovers from 413 without /api/config", false, false},
		{"pro mode shrinks and re-seals oversized row", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			traceDir := t.TempDir()
			db, err := store.Open(filepath.Join(traceDir, "trace.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			blobs, err := blob.Open(filepath.Join(traceDir, "objects"))
			if err != nil {
				t.Fatal(err)
			}
			hugeReasoning := strings.Repeat("thinking step details ", 30000) // ~660 KiB
			hugeTools := `["` + strings.Repeat("tool_arg_", 4000) + `","read","edit"]`
			if _, err := db.Exec("INSERT INTO sessions(id,agent,worktree,started_at) VALUES('S1','claude-code','/w',1)"); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("INSERT INTO turns(id,session_id,seq,prompt,reasoning,tool_calls,started_at) VALUES('T1','S1',1,'big turn 1',?,?,1)", hugeReasoning, hugeTools); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("INSERT INTO turns(id,session_id,seq,prompt,reasoning,tool_calls,started_at) VALUES('T2','S1',2,'big turn 2',?,?,2)", hugeReasoning, hugeTools); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("INSERT INTO turns(id,session_id,seq,prompt,started_at) VALUES('T3','S1',3,'small follow-up',3)"); err != nil {
				t.Fatal(err)
			}

			const freeLimit = 512 * 1024
			var cipher *Cipher
			mode := "team"
			if tc.proMode {
				mode = "pro"
				cipher, err = Derive("a long test passphrase for sync", bytes.Repeat([]byte{9}, 32))
				if err != nil {
					t.Fatal(err)
				}
			}

			var saw413 int
			uploadedTurns := map[string]Row{}
			client := &Client{
				Config:   Config{Endpoint: "https://usetrace.si", Remote: "owner/repo", Mode: mode},
				Token:    "tok",
				Cipher:   cipher,
				TraceDir: traceDir,
				DB:       db.DB,
				Blobs:    blobs,
				HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					switch r.URL.Path {
					case "/api/config":
						if !tc.hasConfig {
							return &http.Response{StatusCode: http.StatusNotFound, Status: "404 Not Found", Body: io.NopCloser(strings.NewReader(`{"error":"not_found"}`)), Header: make(http.Header)}, nil
						}
						return response(`{"syncLimits":{"rowRequestBytes":524288,"blobBytes":262144}}`), nil
					case "/v1/sync/blobs/have":
						return response(`{"need":[]}`), nil
					case "/v1/sync/rows":
						rawBody, err := io.ReadAll(r.Body)
						if err != nil {
							return nil, err
						}
						if len(rawBody) > freeLimit {
							saw413++
							return &http.Response{StatusCode: http.StatusRequestEntityTooLarge, Status: "413 Payload Too Large", Body: io.NopCloser(strings.NewReader(`{"error":"request_too_large"}`)), Header: make(http.Header)}, nil
						}
						var req struct {
							Rows []Row `json:"rows"`
						}
						if err := json.Unmarshal(rawBody, &req); err != nil {
							return nil, err
						}
						for _, row := range req.Rows {
							if row.Table == "turns" {
								uploadedTurns[row.ID] = row
							}
						}
						return response(`{"stored":1}`), nil
					default:
						return nil, fmt.Errorf("unexpected sync path %s", r.URL.Path)
					}
				})},
			}
			_, rowCount, err := client.Sync(context.Background())
			if err != nil {
				t.Fatalf("Sync deadlocked or failed on oversized row: %v", err)
			}
			if rowCount != 4 { // S1, T1, T2, T3
				t.Fatalf("rowCount = %d, want 4", rowCount)
			}
			if saw413 != 1 {
				t.Fatalf("expected exactly 1 HTTP 413 to trigger limit negotiation/caching across two oversized turns, got %d", saw413)
			}
			t1Row, ok := uploadedTurns["T1"]
			if !ok || uploadedTurns["T2"].ID != "T2" || uploadedTurns["T3"].ID != "T3" {
				t.Fatalf("missing uploaded turns: %+v", uploadedTurns)
			}
			raw := t1Row.Data
			if tc.proMode {
				raw, err = cipher.Open(t1Row.Ciphertext, "turns:T1")
				if err != nil {
					t.Fatalf("decrypting shrunk pro row: %v", err)
				}
			}
			var decoded map[string]any
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("decoding uploaded T1: %v", err)
			}
			if gotReason, _ := decoded["reasoning"].(string); !strings.Contains(gotReason, syncTruncatedSuffix) {
				t.Fatalf("expected truncation marker in uploaded reasoning, len=%d", len(gotReason))
			}
			// Local SQLite history must remain completely untouched.
			var localReasoning string
			if err := db.QueryRow("SELECT reasoning FROM turns WHERE id='T1'").Scan(&localReasoning); err != nil || localReasoning != hugeReasoning {
				t.Fatalf("local reasoning mutated: len=%d want %d err=%v", len(localReasoning), len(hugeReasoning), err)
			}
		})
	}
}

// Who wrote a commit's lines is only settled when the turn that made it ends,
// and an uploaded commit is not sent again.
func TestCommitsWaitForTheRunningTurn(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UnixMilli()
	const minute = 60_000
	run := func(statement string, args ...any) {
		t.Helper()
		if _, err := db.Exec(statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	run("INSERT INTO keyframes(id,seq,manifest_hash,tag,created_at) VALUES('K1',1,'0','turn',1)")
	run("INSERT INTO sessions(id,agent,agent_sid,worktree,started_at) VALUES('S','codex','s','/w',?)", now-60*minute)
	run("INSERT INTO turns(id,session_id,seq,started_at) VALUES('T','S',1,?)", now-30*minute)
	before, during := strings.Repeat("a", 40), strings.Repeat("b", 40)
	run("INSERT INTO commits(sha,keyframe_id,at) VALUES(?,'K1',?),(?,'K1',?)", before, now-40*minute, during, now-10*minute)
	commits := func(after string) (n int, next string) {
		t.Helper()
		rows, cursors, err := readRows(db.DB, nil, "commits", after, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(cursors) > 0 {
			next = cursors[len(cursors)-1]
		}
		return len(rows), next
	}
	n, next := commits("")
	if n != 1 {
		t.Fatalf("%d commits while the turn runs, want the one before it", n)
	}
	if n, _ := commits(next); n != 0 {
		t.Fatalf("%d more commits while the turn runs", n)
	}
	run("UPDATE turns SET ended_at=?", now)
	if n, _ := commits(next); n != 1 {
		t.Fatalf("%d commits after the turn, want the other one", n)
	}
	run("UPDATE turns SET ended_at=NULL,started_at=?", now-25*60*minute)
	run("UPDATE commits SET at=at-?", 24*60*minute)
	if n, _ := commits(""); n != 2 {
		t.Fatalf("%d commits, want both: a turn that never ends must not hold them for ever", n)
	}
}
