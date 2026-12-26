package syncclient

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/platform"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/store"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

var validDownloadID = textutil.LazyMatcher(`^[A-Za-z0-9_-]{1,128}$`)
var validDownloadHash = textutil.LazyMatcher(`^[a-f0-9]{64}$`)

var columns = store.HistoryColumns

type historyWriter interface {
	Exec(string, ...any) (sql.Result, error)
	QueryRow(string, ...any) *sql.Row
}

func applyDownloadedUpdate(db historyWriter, row Row, plain []byte) error {
	var update struct {
		ID        string          `json:"id"`
		TableName string          `json:"table_name"`
		RowID     string          `json:"row_id"`
		Data      json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(plain, &update); err != nil {
		return fmt.Errorf("decoding downloaded update: %w", err)
	}
	if update.ID != row.ID || !validDownloadID(update.RowID) {
		return errors.New("downloaded update has an invalid ID")
	}
	cleaned, err := (redact.Redactor{}).JSON(update.Data)
	if err != nil {
		return fmt.Errorf("redacting downloaded update: %w", err)
	}
	var snapshot map[string]any
	if err := json.Unmarshal(cleaned, &snapshot); err != nil || snapshot["id"] != update.RowID {
		return errors.New("downloaded update has invalid row data")
	}
	var fields []string
	switch update.TableName {
	case "sessions":
		fields = []string{"ended_at"}
	case "turns":
		fields = []string{"prompt", "reasoning", "tool_calls", "files_read", "ended_at"}
	case "ops":
		fields = []string{"turn_id", "session_id"}
	case "trails":
		fields = []string{"title", "goal", "status", "head_step", "updated_at"}
	default:
		return errors.New("downloaded update names an invalid table")
	}
	// Older correction rows omit newer nullable metadata. Preserve existing
	// values when absent, and restore values explicitly present in newer rows.
	for _, field := range map[string][]string{"turns": {"tokens_in", "tokens_out", "cost_usd", "model", "cache_read_tokens", "cache_write_tokens", "reasoning_tokens", "pricing_source"}, "ops": {"actor", "parent_op_id", "source", "kind"}}[update.TableName] {
		if _, ok := snapshot[field]; ok {
			fields = append(fields, field)
		}
	}
	values := make([]any, 0, len(fields)+1)
	assignments := make([]string, 0, len(fields))
	for _, field := range fields {
		value, ok := snapshot[field]
		if !ok {
			return fmt.Errorf("downloaded update is missing %s", field)
		}
		if text, ok := value.(string); ok && (field == "prompt" || field == "reasoning" || field == "tool_calls" || field == "files_read" || field == "title" || field == "goal") {
			value = (redact.Redactor{}).Text(text)
			snapshot[field] = value
		}
		if field == "model" {
			value = downloadedModel(value)
			snapshot[field] = value
		}
		assignments = append(assignments, field+"=?")
		values = append(values, value)
	}
	values = append(values, update.RowID)
	result, err := db.Exec("UPDATE "+update.TableName+" SET "+strings.Join(assignments, ",")+" WHERE id=?", values...)
	if err != nil {
		return fmt.Errorf("applying downloaded update: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil || count != 1 {
		return errors.New("downloaded update references a missing row")
	}
	sanitized, err := json.Marshal(snapshot)
	if err != nil {
		return fmt.Errorf("encoding downloaded update: %w", err)
	}
	if _, err := db.Exec("INSERT OR IGNORE INTO sync_updates(id,table_name,row_id,data) VALUES(?,?,?,?)", update.ID, update.TableName, update.RowID, string(sanitized)); err != nil {
		return fmt.Errorf("storing downloaded update: %w", err)
	}
	return nil
}

const (
	downloadAttempts = 4
	maxRetryWait     = 30 * time.Second
)

// get downloads one response and tries again after temporary failures.
func (c *Client) get(ctx context.Context, path string, query url.Values, output any) error {
	wait := c.retryDelay
	if wait == 0 {
		wait = time.Second
	}
	for attempt := 1; ; attempt++ {
		err := c.getOnce(ctx, path, query, output)
		if err == nil || attempt == downloadAttempts || ctx.Err() != nil || !temporary(err) {
			return err
		}
		pause := wait << (attempt - 1)
		var remote *RemoteError
		if errors.As(err, &remote) && remote.RetryAfter > pause {
			pause = remote.RetryAfter
		}
		if pause > maxRetryWait {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(pause):
		}
	}
}

// temporary reports whether a download may succeed when tried again: the
// connection failed, or the server was busy.
func temporary(err error) bool {
	var remote *RemoteError
	if errors.As(err, &remote) {
		return remote.StatusCode == http.StatusTooManyRequests ||
			remote.StatusCode >= 500 && remote.Code != "blob_unavailable"
	}
	var transport *url.Error
	return errors.As(err, &transport) || errors.Is(err, io.ErrUnexpectedEOF)
}

func (c *Client) getOnce(ctx context.Context, path string, query url.Values, output any) error {
	u := strings.TrimRight(c.Config.Endpoint, "/") + path + "?" + query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return fmt.Errorf("creating download request: %w", err)
	}
	token, err := c.authorizationToken(ctx)
	if err != nil {
		return fmt.Errorf("refreshing GitHub login: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("downloading sync data: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return remoteError(resp)
	}
	// The Worker returns up to 20 rows, each with a payload near 1 MB.
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(output); err != nil {
		return fmt.Errorf("decoding sync download: %w", err)
	}
	return nil
}

func (c *Client) downloadValues() url.Values {
	return url.Values{"repo": {c.Config.Remote}, "mode": {c.Config.Mode}}
}

func (c *Client) openDownloaded(encoded, salt, aad, passphrase string, ciphers map[string]*Cipher) ([]byte, error) {
	if c.Config.Mode != "pro" {
		return base64.StdEncoding.DecodeString(encoded)
	}
	if salt == "" {
		return nil, errors.New("pro download is missing its salt")
	}
	cipher := ciphers[salt]
	if cipher == nil {
		b, err := base64.StdEncoding.DecodeString(salt)
		if err != nil {
			return nil, fmt.Errorf("decoding Pro salt: %w", err)
		}
		cipher, err = Derive(passphrase, b)
		if err != nil {
			return nil, err
		}
		ciphers[salt] = cipher
	}
	return cipher.Open(encoded, aad)
}

func insertDownloaded(db historyWriter, row Row, plain []byte) error {
	cols, ok := columns[row.Table]
	if !ok || !validDownloadID(row.ID) {
		return errors.New("download contains an invalid row")
	}
	if row.Table == "sync_updates" {
		return applyDownloadedUpdate(db, row, plain)
	}
	var data map[string]any
	if err := json.Unmarshal(plain, &data); err != nil {
		return fmt.Errorf("decoding downloaded row: %w", err)
	}
	key := "id"
	if row.Table == "commits" {
		key = "sha"
	}
	if data[key] != row.ID {
		return errors.New("download row ID mismatch")
	}
	// Pull is retried after partial failures; re-applying an already stored row
	// must be a no-op instead of a primary-key error.
	var exists int
	if err := db.QueryRow("SELECT COUNT(*) FROM "+row.Table+" WHERE "+key+"=?", row.ID).Scan(&exists); err != nil {
		return fmt.Errorf("checking downloaded row: %w", err)
	}
	if exists > 0 {
		return nil
	}
	if row.Table == "turns" || row.Table == "keyframes" {
		seq, ok := data["seq"].(float64)
		if !ok || seq < 0 || seq != math.Trunc(seq) {
			return errors.New("download contains an invalid step")
		}
		var duplicate int
		if err := db.QueryRow("SELECT COUNT(*) FROM "+row.Table+" WHERE seq=?", seq).Scan(&duplicate); err != nil {
			return fmt.Errorf("checking downloaded step: %w", err)
		}
		if duplicate > 0 {
			var next int64
			if err := db.QueryRow("SELECT COALESCE(MAX(seq), -1)+1 FROM " + row.Table).Scan(&next); err != nil {
				return fmt.Errorf("assigning recovered step: %w", err)
			}
			data["seq"] = next
		}
	}
	for _, field := range []string{"prompt", "reasoning", "tool_calls", "files_read", "detail", "content", "body", "title", "goal", "actor"} {
		if value, ok := data[field].(string); ok {
			data[field] = (redact.Redactor{}).Text(value)
		}
	}
	if row.Table == "turns" {
		data["model"] = downloadedModel(data["model"])
	}
	if row.Table == "context_snapshots" {
		payload, ok := data["payload"].(string)
		if !ok || len(payload) > 1<<20 || !json.Valid([]byte(payload)) {
			return errors.New("download contains invalid companion context")
		}
		cleaned, err := (redact.Redactor{}).JSON([]byte(payload))
		if err != nil {
			return fmt.Errorf("redacting companion context: %w", err)
		}
		payload = string(cleaned)
		data["payload"] = payload
		sum := sha256.Sum256([]byte(payload))
		data["fingerprint"] = hex.EncodeToString(sum[:])
	}
	if row.Table == "trails" {
		for _, field := range []string{"base", "head"} {
			key, ok := data[field+"_keyframe_id"].(string)
			if !ok || key == "" {
				return errors.New("downloaded trail is missing its keyframe identity")
			}
			var step int64
			if err := db.QueryRow("SELECT seq FROM keyframes WHERE id=?", key).Scan(&step); err != nil {
				return fmt.Errorf("resolving trail step: %w", err)
			}
			data[field+"_step"] = step
		}
	}
	values := make([]any, len(cols))
	for i, col := range cols {
		values[i] = data[col]
	}
	query := "INSERT INTO " + row.Table + " (" + strings.Join(cols, ",") + ") VALUES (" + strings.TrimSuffix(strings.Repeat("?,", len(cols)), ",") + ")"
	if row.Table == "context_snapshots" {
		query += " ON CONFLICT(fingerprint) DO NOTHING"
	}
	if _, err := db.Exec(query, values...); err != nil {
		return fmt.Errorf("inserting downloaded %s row: %w", row.Table, err)
	}
	return nil
}

func (c *Client) pullRows(ctx context.Context, db *sql.DB, passphrase string, ciphers map[string]*Cipher) (int, error) {
	total := 0
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("PRAGMA defer_foreign_keys=ON"); err != nil {
		return 0, err
	}
	for _, table := range c.syncTables() {
		after := ""
		for {
			query := c.downloadValues()
			query.Set("table", table)
			query.Set("after", after)
			var page struct {
				Rows []Row   `json:"rows"`
				Next *string `json:"next"`
			}
			if err := c.get(ctx, "/v1/sync/rows", query, &page); err != nil {
				return total, err
			}
			if len(page.Rows) > 20 {
				return total, errors.New("sync server returned too many rows")
			}
			for _, row := range page.Rows {
				if row.Table != table || !validDownloadID(row.ID) || row.ID <= after {
					return total, errors.New("sync server returned an invalid row cursor")
				}
				var plain []byte
				var err error
				if c.Config.Mode == "pro" {
					plain, err = c.openDownloaded(row.Ciphertext, row.Salt, table+":"+row.ID, passphrase, ciphers)
				} else {
					plain = row.Data
				}
				if err != nil {
					return total, fmt.Errorf("decrypting downloaded row: %w", err)
				}
				if err := insertDownloaded(tx, row, plain); err != nil {
					return total, err
				}
				after = row.ID
				total++
			}
			if page.Next == nil {
				break
			}
			if len(page.Rows) == 0 || *page.Next != after {
				return total, errors.New("sync server returned an invalid next cursor")
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return total, fmt.Errorf("committing recovered history: %w", err)
	}
	return total, nil
}

// readable reports whether bs holds a complete, intact copy of h.
func readable(bs *blob.Store, h blob.Hash) bool {
	r, err := bs.Get(h)
	if err != nil {
		return false
	}
	_, err = io.Copy(io.Discard, r)
	return errors.Join(err, r.Close()) == nil
}

// resumePath separates projects, so objects kept from one are never mixed
// into the history of another.
func (c *Client) resumePath() string {
	if c.ResumeDir == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(c.Config.Endpoint + "\n" + c.Config.Mode + "\n" + c.Config.Remote))
	return filepath.Join(c.ResumeDir, hex.EncodeToString(sum[:8]))
}

// keepObjects moves the downloaded objects where the next Pull finds them.
// It is best effort: without them that Pull only downloads more.
func (c *Client) keepObjects(objects string) {
	kept := c.resumePath()
	if kept == "" || os.MkdirAll(c.ResumeDir, 0700) != nil {
		return
	}
	_ = os.Rename(objects, kept)
}

func (c *Client) pullBlobs(ctx context.Context, bs *blob.Store, passphrase string, ciphers map[string]*Cipher) (int, error) {
	after := ""
	total := 0
	for {
		query := c.downloadValues()
		query.Set("after", after)
		var page struct {
			Hashes []string `json:"hashes"`
			Next   *string  `json:"next"`
		}
		if err := c.get(ctx, "/v1/sync/blobs/list", query, &page); err != nil {
			return total, err
		}
		if len(page.Hashes) > 100 {
			return total, errors.New("sync server returned too many blob hashes")
		}
		for _, hash := range page.Hashes {
			if !validDownloadHash(hash) || hash <= after {
				return total, errors.New("sync server returned an invalid blob cursor")
			}
			if readable(bs, blob.Hash(hash)) {
				after = hash
				total++
				continue
			}
			query := c.downloadValues()
			query.Set("hash", hash)
			var item struct {
				Hash     string `json:"hash"`
				Payload  string `json:"payload"`
				Salt     string `json:"salt"`
				Encoding string `json:"encoding"`
			}
			if err := c.get(ctx, "/v1/sync/blobs", query, &item); err != nil {
				return total, err
			}
			if item.Hash != hash {
				return total, errors.New("sync server returned the wrong blob")
			}
			aad := "blob:" + hash
			if item.Encoding == "chunked-v1" {
				aad = "manifest:" + hash
			} else if item.Encoding != "" {
				return total, errors.New("unsupported blob encoding")
			}
			plain, err := c.openDownloaded(item.Payload, item.Salt, aad, passphrase, ciphers)
			if err != nil {
				return total, fmt.Errorf("decrypting downloaded blob: %w", err)
			}
			if item.Encoding == "chunked-v1" {
				if err := c.pullChunked(ctx, bs, hash, plain, passphrase, ciphers); err != nil {
					return total, err
				}
				after = hash
				total++
				continue
			}
			stored, err := bs.PutBytes(plain)
			if err != nil {
				return total, err
			}
			if string(stored) != hash {
				return total, errors.New("downloaded blob hash mismatch")
			}
			after = hash
			total++
		}
		if page.Next == nil {
			break
		}
		if len(page.Hashes) == 0 || *page.Next != after {
			return total, errors.New("sync server returned an invalid blob next cursor")
		}
	}
	return total, nil
}

// Pull creates a new Trace history in an existing Git checkout. It never replaces
// an existing .trace directory or changes working-tree files.
func (c *Client) Pull(ctx context.Context, traceDir, passphrase string) (blobs, rows int, err error) {
	if err := c.Config.Validate(); err != nil {
		return 0, 0, err
	}
	if c.Token == "" {
		return 0, 0, errors.New("sync download requires login")
	}
	if c.Config.Mode == "pro" && len(passphrase) < 12 {
		return 0, 0, errors.New("pro download requires TRACE_SYNC_PASSPHRASE")
	}
	if err := os.Mkdir(traceDir, 0700); err != nil {
		return 0, 0, fmt.Errorf("creating recovery directory: %w", err)
	}
	stage := filepath.Join(traceDir, "staging")
	objects := filepath.Join(stage, "objects")
	success := false
	defer func() {
		if success {
			return
		}
		// Only an interruption is worth resuming. After any other failure the
		// objects may be what is wrong.
		if ctx.Err() != nil || temporary(err) {
			c.keepObjects(objects)
		}
		_ = os.RemoveAll(traceDir)
	}()
	if err := os.Mkdir(stage, 0700); err != nil {
		return 0, 0, err
	}
	if kept := c.resumePath(); kept != "" {
		if err := os.Rename(kept, objects); err != nil {
			// Nothing was kept, or it is on another volume and cannot be used.
			_ = os.RemoveAll(kept)
		}
	}
	db, err := store.Open(filepath.Join(stage, "trace.db"))
	if err != nil {
		return 0, 0, err
	}
	bs, err := blob.Open(objects)
	if err != nil {
		db.Close()
		return 0, 0, err
	}
	ciphers := map[string]*Cipher{}
	rows, err = c.pullRows(ctx, db.DB, passphrase, ciphers)
	if err != nil {
		db.Close()
		return 0, 0, err
	}
	blobs, err = c.pullBlobs(ctx, bs, passphrase, ciphers)
	if err != nil {
		db.Close()
		return 0, 0, err
	}
	var badTable string
	err = db.QueryRow("SELECT `table` FROM pragma_foreign_key_check LIMIT 1").Scan(&badTable)
	if err == nil {
		db.Close()
		return 0, 0, fmt.Errorf("recovered history has a broken reference in %s", badTable)
	}
	if err != sql.ErrNoRows {
		db.Close()
		return 0, 0, fmt.Errorf("checking recovered references: %w", err)
	}
	var keyframes int
	if err := db.QueryRow("SELECT COUNT(*) FROM keyframes").Scan(&keyframes); err != nil || keyframes == 0 {
		db.Close()
		return 0, 0, errors.New("download has no keyframes")
	}
	referenced, err := referencedHashes(db.DB, bs, false)
	if err != nil {
		db.Close()
		return 0, 0, fmt.Errorf("checking recovered blobs: %w", err)
	}
	for _, hash := range referenced {
		if !bs.Has(blob.Hash(hash)) {
			db.Close()
			return 0, 0, fmt.Errorf("download is missing blob %s", hash)
		}
	}
	// A later rewind writes these paths; reject unsafe history before it is
	// published, as bundle import does.
	if err := checkRecoveredPaths(db.DB, bs); err != nil {
		db.Close()
		return 0, 0, err
	}
	if err := db.Close(); err != nil {
		return 0, 0, fmt.Errorf("closing recovery database: %w", err)
	}
	entries, err := os.ReadDir(stage)
	if err != nil {
		return 0, 0, err
	}
	for _, entry := range entries {
		if entry.Name() == "trace.db" {
			continue
		}
		if err := platform.ReplaceFile(filepath.Join(stage, entry.Name()), filepath.Join(traceDir, entry.Name())); err != nil {
			return 0, 0, err
		}
	}
	if err := platform.ReplaceFile(filepath.Join(stage, "trace.db"), filepath.Join(traceDir, "trace.db")); err != nil {
		return 0, 0, err
	}
	if err := os.Remove(stage); err != nil {
		return 0, 0, err
	}
	success = true
	return blobs, rows, nil
}

func checkRecoveredPaths(db *sql.DB, bs *blob.Store) error {
	rows, err := db.Query("SELECT DISTINCT manifest_hash FROM keyframes")
	if err != nil {
		return fmt.Errorf("reading recovered snapshots: %w", err)
	}
	var hashes []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			rows.Close()
			return err
		}
		hashes = append(hashes, h)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, h := range hashes {
		m, err := manifest.Load(blob.Hash(h), bs)
		if err != nil {
			return fmt.Errorf("reading recovered snapshot: %w", err)
		}
		for path := range m {
			if !manifest.Portable(path) {
				return errors.New("recovered history contains an unsafe path")
			}
		}
	}
	return nil
}

// downloadedModel keeps a downloaded turn model only when it is a plausible
// model identifier; anything else is stored as NULL.
func downloadedModel(value any) any {
	text, ok := value.(string)
	if !ok {
		return nil
	}
	if model := event.CleanModel(text); model != "" {
		return model
	}
	return nil
}
