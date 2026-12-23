package syncclient

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/platform"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/store"
)

const rowBatchSize = 40
const blobHaveBatchSize = 500
const targetRowRequestBytes = 128 << 10
const maxRowRequestBytes = 7 << 20

// Conservative Free-tier ceilings (Cloudflare Workers Free profile in
// trace-platform/src/limits.ts). When a row or legacy unchunked blob exceeds
// these bounds, Sync lazily negotiates /api/config syncLimits (and falls back
// gracefully on HTTP 413) so the sync cursor never deadlocks.
const freeRowRequestBytes = 500 << 10
const freeBlobBytes = 256 << 10
const minRowRequestBytes = 64 << 10
const syncTruncatedSuffix = "\n… [truncated for sync payload limit]"

type serverLimits struct {
	fetched         bool
	rowRequestBytes int
	blobBytes       int
}

var tables = append([]string(nil), store.HistoryTables[:len(store.HistoryTables)-1]...)

func (c *Client) syncTables() []string {
	if c.Config.Mode == "personal" {
		return append(append([]string{}, tables...), "context_snapshots")
	}
	return tables
}

type Config struct {
	Device              bool   `json:"device,omitempty"`
	ConnectionExpiresAt int64  `json:"connection_expires_at,omitempty"`
	ConnectionID        string `json:"connection_id,omitempty"`
	Endpoint            string `json:"endpoint"`
	Remote              string `json:"remote"`
	Mode                string `json:"mode"`
	ClientID            string `json:"client_id,omitempty"`
	GitHubApp           bool   `json:"github_app,omitempty"`
	BrokerRefresh       bool   `json:"broker_refresh,omitempty"`
	AutoSync            bool   `json:"auto_sync,omitempty"`
}

func (cfg Config) Validate() error {
	if cfg.Device && cfg.Mode != "personal" {
		return errors.New("device login requires personal sync")
	}
	u, err := url.Parse(cfg.Endpoint)
	host := ""
	if u != nil {
		host = strings.ToLower(u.Hostname())
	}
	allowLocalHTTP := os.Getenv("TRACE_ALLOW_INSECURE_LOCALHOST") == "1" && u != nil && u.Scheme == "http" && (host == "127.0.0.1" || host == "localhost")
	if err != nil || (u.Scheme != "https" && !allowLocalHTTP) || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("sync endpoint must be an HTTPS URL without credentials or query")
	}
	if cfg.Mode != "pro" && cfg.Mode != "team" && cfg.Mode != "personal" {
		return errors.New("sync mode must be personal, pro or team")
	}
	if cfg.Remote == "" {
		return errors.New("sync remote is required")
	}
	if cfg.GitHubApp && cfg.ClientID == "" {
		return errors.New("GitHub App sync requires a client ID")
	}
	return nil
}

// CredentialKey keeps account-scoped connections separate from GitHub login
// credentials and from connections to another Trace server. A GitHub login is
// sent as a bearer token, so it is saved for one server and repository.
func (cfg Config) CredentialKey() string {
	if cfg.Device {
		return "device|" + strings.TrimRight(cfg.Endpoint, "/") + "|" + cfg.ConnectionID
	}
	if cfg.Mode == "personal" {
		return cfg.legacyCredentialKey() + "|" + cfg.ConnectionID
	}
	return "github|" + strings.TrimRight(cfg.Endpoint, "/") + "|" + cfg.Remote
}

func (cfg Config) legacyCredentialKey() string {
	return "personal|" + strings.TrimRight(cfg.Endpoint, "/") + "|" + cfg.Remote
}

// target names the place that history goes to. Protocol 2 stores history under
// immutable GitHub repository identities.
func (cfg Config) target() string {
	target := cfg.Endpoint + "|" + cfg.Remote + "|" + cfg.Mode + "|v2"
	if cfg.Mode == "personal" {
		target += "|" + cfg.ConnectionID
	}
	return target
}

// State says how far the upload got: the last row of each table that the
// server confirmed.
type State struct {
	Target  string            `json:"target"`
	Cursors map[string]string `json:"cursors"`
}

// ReadState returns how far the upload to cfg's server got, which is nowhere
// when the last upload went to another place. Rows that an import added since
// count as not uploaded; db may be nil when there is no history.
func ReadState(ctx context.Context, db *sql.DB, traceDir string, cfg Config) (State, error) {
	state, _, err := readState(ctx, db, traceDir, cfg)
	return state, err
}

// readState also returns the imported rows it went back to.
func readState(ctx context.Context, db *sql.DB, traceDir string, cfg Config) (State, store.LateRows, error) {
	state, err := loadState(filepath.Join(traceDir, "sync-state.json"))
	if err != nil {
		return State{}, nil, err
	}
	if state.Target != cfg.target() {
		state = State{Target: cfg.target(), Cursors: map[string]string{}}
	}
	for table, cursor := range state.Cursors {
		// Imported rows once shared the position of the others and pushed it
		// past every row recorded later. The server ignores what it has.
		if !strings.HasSuffix(table, store.ImportedStream) && table != "commits" && store.ImportedID(cursor) {
			delete(state.Cursors, table)
		}
	}
	if db == nil {
		return state, nil, nil
	}
	late, err := store.ReadLateRows(ctx, db)
	if err != nil {
		return State{}, nil, err
	}
	for stream, position := range late {
		if cursor, ok := state.Cursors[stream]; ok && cursor >= position {
			state.Cursors[stream] = before(stream, position)
		}
	}
	return state, late, nil
}

// before is a cursor that position comes after, with as few rows as is simple
// between them.
func before(stream, position string) string {
	if stream != "commits" {
		return position[:max(0, len(position)-1)]
	}
	at, _, _ := strings.Cut(position, ":")
	millis, err := strconv.ParseInt(at, 10, 64)
	if err != nil {
		return ""
	}
	return store.CommitPosition(millis-1, "~")
}

// lockUploads makes uploads from one checkout take turns: each keeps the state
// in memory and would undo what another saved.
func lockUploads(ctx context.Context, traceDir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(traceDir, "sync.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("opening sync lock: %w", err)
	}
	for {
		err := platform.TryLockExclusive(f)
		if err == nil {
			return func() { _ = f.Close() }, nil
		}
		if !platform.LockHeld(err) {
			f.Close()
			return nil, fmt.Errorf("locking sync: %w", err)
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// streams lists the parts of table that are uploaded, each with a cursor.
func streams(table string) []string {
	switch table {
	case "sessions", "turns", "messages":
		return []string{table, table + store.ImportedStream}
	}
	return []string{table}
}

func (s State) uploaded(table, id string) bool {
	if store.ImportedID(id) {
		table += store.ImportedStream
	}
	return id <= s.Cursors[table]
}

// TurnURL is the dashboard's page for one turn. It is empty when the turn was
// not uploaded, and for pro history, which only this computer can decrypt.
func (s State) TurnURL(cfg Config, session, turn string) string {
	if cfg.Mode == "pro" || session == "" || turn == "" || !s.uploaded("sessions", session) || !s.uploaded("turns", turn) {
		return ""
	}
	query := url.Values{"repo": {cfg.Remote}, "turn": {turn}}
	if cfg.Mode != "personal" {
		query.Set("mode", cfg.Mode)
	}
	return strings.TrimRight(cfg.Endpoint, "/") + "/workspace?" + query.Encode()
}

type Row struct {
	Table      string          `json:"table"`
	ID         string          `json:"id"`
	Data       json.RawMessage `json:"data,omitempty"`
	Ciphertext string          `json:"ciphertext,omitempty"`
	Salt       string          `json:"salt,omitempty"`
}

type Client struct {
	HTTP          *http.Client
	Config        Config
	Token         string
	TokenProvider func(context.Context) (string, error)
	Cipher        *Cipher
	TraceDir      string
	DB            *sql.DB
	Blobs         *blob.Store
	// ResumeDir, when set, keeps the objects of an interrupted Pull so the
	// next one does not download them again. It must be private and outside
	// version control.
	ResumeDir string
	// retryDelay replaces the first wait between download attempts in tests.
	retryDelay time.Duration
}

func (c *Client) validate() error {
	if err := c.Config.Validate(); err != nil {
		return err
	}
	if c.Config.Mode == "pro" && c.Cipher == nil {
		return errors.New("pro sync requires a local encryption key")
	}
	if c.Token == "" || c.DB == nil || c.Blobs == nil {
		return errors.New("sync requires login, database, and blob store")
	}
	return nil
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

func (c *Client) authorizationToken(ctx context.Context) (string, error) {
	if c.TokenProvider != nil {
		return c.TokenProvider(ctx)
	}
	return c.Token, nil
}

func (c *Client) post(ctx context.Context, path string, input, output any) error {
	data, err := json.Marshal(input)
	if err != nil {
		return fmt.Errorf("encoding sync request: %w", err)
	}
	u := strings.TrimRight(c.Config.Endpoint, "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("creating sync request: %w", err)
	}
	token, err := c.authorizationToken(ctx)
	if err != nil {
		return fmt.Errorf("refreshing GitHub login: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("sending sync request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return remoteError(resp)
	}
	if output != nil {
		if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(output); err != nil {
			return fmt.Errorf("decoding sync response: %w", err)
		}
	}
	return nil
}

func loadState(path string) (State, error) {
	s := State{Cursors: map[string]string{}}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return s, fmt.Errorf("reading sync state: %w", err)
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("decoding sync state: %w", err)
	}
	if s.Cursors == nil {
		s.Cursors = map[string]string{}
	}
	return s, nil
}

func saveState(path string, state State) error {
	b, err := json.Marshal(state)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".sync-state-*")
	if err != nil {
		return fmt.Errorf("creating sync state: %w", err)
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := platform.ReplaceFile(f.Name(), path); err != nil {
		return fmt.Errorf("saving sync state: %w", err)
	}
	return nil
}

// Sync uploads content-addressed blobs first, then append-only rows. Each row batch
// advances its local cursor only after the server acknowledges the request.
func (c *Client) Sync(ctx context.Context) (blobTotal int, rowTotal int, resultErr error) {
	defer func() { _ = RecordAttempt(c.TraceDir, c.Config, resultErr) }()
	if err := c.validate(); err != nil {
		return 0, 0, err
	}
	unlock, err := lockUploads(ctx, c.TraceDir)
	if err != nil {
		return 0, 0, err
	}
	defer unlock()
	state, late, err := readState(ctx, c.DB, c.TraceDir, c.Config)
	if err != nil {
		return 0, 0, err
	}
	if len(late) > 0 {
		if err := saveState(filepath.Join(c.TraceDir, "sync-state.json"), state); err != nil {
			return 0, 0, err
		}
		if err := late.Clear(ctx, c.DB); err != nil {
			return 0, 0, err
		}
	}
	limits := &serverLimits{rowRequestBytes: maxRowRequestBytes, blobBytes: 8 << 20}
	blobs, err := c.syncBlobsWithLimits(ctx, limits)
	if err != nil {
		return 0, 0, err
	}
	rowCount := 0
	var parts []string
	for _, table := range c.syncTables() {
		parts = append(parts, streams(table)...)
	}
	for _, table := range parts {
		limit := rowBatchSize
		if table == "sync_updates" {
			// Each operation correction also updates its Team dashboard index.
			limit = rowBatchSize / 2
		}
		for {
			plainRows, cursors, err := readRows(c.DB, c.Blobs, table, state.Cursors[table], limit)
			if err != nil {
				return blobs, rowCount, err
			}
			if len(plainRows) == 0 {
				break
			}
			rows, err := c.prepareRowsForUpload(plainRows)
			if err != nil {
				return blobs, rowCount, err
			}
			request := map[string]any{"repo": c.Config.Remote, "mode": c.Config.Mode, "rows": []Row{}}
			if c.Cipher != nil {
				request["salt"] = base64.StdEncoding.EncodeToString(c.Cipher.Salt)
			}
			header, err := json.Marshal(request)
			if err != nil {
				return blobs, rowCount, fmt.Errorf("encoding sync batch header: %w", err)
			}
			for start := 0; start < len(rows); {
				rowLimit := limits.rowRequestBytes
				if singleRowSize(rows[start])+len(header) > rowLimit {
					shrunk, shrinkErr := c.fitRowToLimit(plainRows[start], rowLimit-len(header))
					if shrinkErr != nil {
						return blobs, rowCount, shrinkErr
					}
					rows[start] = shrunk
				}
				end, err := rowBatchEndWithLimit(rows, start, len(header), rowLimit)
				if err != nil {
					return blobs, rowCount, err
				}
				for {
					request["rows"] = rows[start:end]
					postErr := c.post(ctx, "/v1/sync/rows", request, nil)
					if postErr == nil {
						break
					}
					if !isPayloadTooLarge(postErr) {
						return blobs, rowCount, postErr
					}
					// Server rejected the batch with 413. Lazily negotiate
					// /api/config syncLimits once, then split/shrink so the
					// cursor never deadlocks and subsequent oversized rows fit
					// proactively without additional 413s.
					c.ensureServerLimits(ctx, limits)
					if end-start > 1 {
						end = start + (end-start)/2
						continue
					}
					nextLimit := min(limits.rowRequestBytes, freeRowRequestBytes)
					if singleRowSize(rows[start])+len(header) <= nextLimit {
						nextLimit = max(minRowRequestBytes, (singleRowSize(rows[start])+len(header))/2)
					}
					if singleRowSize(rows[start])+len(header) <= minRowRequestBytes {
						return blobs, rowCount, postErr
					}
					limits.rowRequestBytes = nextLimit
					shrunk, shrinkErr := c.fitRowToLimit(plainRows[start], nextLimit-len(header))
					if shrinkErr != nil {
						return blobs, rowCount, postErr
					}
					rows[start] = shrunk
				}
				state.Cursors[table] = cursors[end-1]
				if err := saveState(filepath.Join(c.TraceDir, "sync-state.json"), state); err != nil {
					return blobs, rowCount, err
				}
				rowCount += end - start
				start = end
			}
			if len(plainRows) < limit {
				break
			}
		}
	}
	return blobs, rowCount, nil
}

func (c *Client) prepareRowsForUpload(plainRows []Row) ([]Row, error) {
	rows := make([]Row, len(plainRows))
	for i, pr := range plainRows {
		row := pr
		if c.Cipher != nil {
			sealed, err := c.Cipher.Seal(pr.Data, pr.Table+":"+pr.ID)
			if err != nil {
				return nil, err
			}
			row.Ciphertext = sealed
			row.Data = nil
		}
		rows[i] = row
	}
	return rows, nil
}

func (c *Client) ensureServerLimits(ctx context.Context, limits *serverLimits) {
	if limits.fetched {
		return
	}
	limits.fetched = true
	u := strings.TrimRight(c.Config.Endpoint, "/") + "/api/config"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	var cfg struct {
		SyncLimits struct {
			RowRequestBytes int `json:"rowRequestBytes"`
			BlobBytes       int `json:"blobBytes"`
		} `json:"syncLimits"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&cfg); err != nil {
		return
	}
	if cfg.SyncLimits.RowRequestBytes > 0 {
		// Leave a small 4 KiB safety cushion for JSON framing variance.
		capped := cfg.SyncLimits.RowRequestBytes - 4096
		if capped < minRowRequestBytes {
			capped = cfg.SyncLimits.RowRequestBytes
		}
		if capped > 0 && capped < limits.rowRequestBytes {
			limits.rowRequestBytes = capped
		}
	}
	if cfg.SyncLimits.BlobBytes > 0 && cfg.SyncLimits.BlobBytes < limits.blobBytes {
		limits.blobBytes = cfg.SyncLimits.BlobBytes
	}
}

func isPayloadTooLarge(err error) bool {
	var re *RemoteError
	return errors.As(err, &re) && re.StatusCode == http.StatusRequestEntityTooLarge
}

func singleRowSize(row Row) int {
	b, err := json.Marshal(row)
	if err != nil {
		return maxRowRequestBytes + 1
	}
	return len(b)
}

func (c *Client) fitRowToLimit(plainRow Row, maxEncodedRowBytes int) (Row, error) {
	if maxEncodedRowBytes < 1024 {
		return Row{}, fmt.Errorf("sync row %s exceeds the request size limit", plainRow.ID)
	}
	budget := maxEncodedRowBytes - 256
	if c.Cipher != nil {
		// Base64 + AES-GCM adds ~33% plus nonce/tag overhead.
		budget = (budget * 3) / 4
	}
	for attempt := 0; attempt < 8 && budget >= 512; attempt++ {
		trimmedData, changed := shrinkRowData(plainRow.Table, plainRow.Data, budget)
		candidate := Row{Table: plainRow.Table, ID: plainRow.ID, Data: trimmedData}
		if c.Cipher != nil {
			sealed, err := c.Cipher.Seal(trimmedData, plainRow.Table+":"+plainRow.ID)
			if err != nil {
				return Row{}, err
			}
			candidate.Ciphertext = sealed
			candidate.Data = nil
		}
		if singleRowSize(candidate) <= maxEncodedRowBytes {
			return candidate, nil
		}
		if !changed {
			break
		}
		budget = (budget * 3) / 4
	}
	return Row{}, fmt.Errorf("sync row %s exceeds the request size limit", plainRow.ID)
}

var shrinkableRowFields = []string{"reasoning", "tool_calls", "content", "prompt", "files_read", "body", "detail"}

func shrinkRowData(table string, raw []byte, maxBytes int) ([]byte, bool) {
	if len(raw) <= maxBytes {
		return raw, false
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return raw, false
	}
	target := obj
	if table == "sync_updates" {
		if inner, ok := obj["data"].(map[string]any); ok {
			target = inner
		}
	}
	excess := len(raw) - maxBytes
	changed := false
	// Trim the largest shrinkable text fields first until the excess is covered.
	type candidate struct {
		field string
		size  int
	}
	var fields []candidate
	for _, f := range shrinkableRowFields {
		if s, ok := target[f].(string); ok && len(s) > len(syncTruncatedSuffix)+64 {
			fields = append(fields, candidate{field: f, size: len(s)})
		}
	}
	sort.Slice(fields, func(i, j int) bool { return fields[i].size > fields[j].size })
	for _, f := range fields {
		if excess <= 0 {
			break
		}
		s := target[f.field].(string)
		keep := len(s) - excess - len(syncTruncatedSuffix) - 32
		if keep < 64 {
			keep = 64
		}
		shrunk := truncateSyncField(f.field, s, keep)
		if len(shrunk) < len(s) {
			target[f.field] = shrunk
			excess -= len(s) - len(shrunk)
			changed = true
		}
	}
	if !changed {
		return raw, false
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return raw, false
	}
	return out, true
}

func truncateSyncField(field, value string, keep int) string {
	// Keep JSON array fields valid JSON when trimming.
	if (field == "tool_calls" || field == "files_read") && strings.HasPrefix(strings.TrimSpace(value), "[") {
		var items []any
		if err := json.Unmarshal([]byte(value), &items); err == nil {
			for len(items) > 0 {
				b, err := json.Marshal(items)
				if err == nil && len(b) <= keep {
					return string(b)
				}
				if len(items) == 1 {
					items = items[:0]
					break
				}
				items = items[:len(items)/2]
			}
			return "[]"
		}
	}
	if keep <= 0 {
		return strings.TrimSpace(syncTruncatedSuffix)
	}
	if keep >= len(value) {
		return value
	}
	cut := keep
	for cut > 0 && !utf8.ValidString(value[:cut]) {
		cut--
	}
	return value[:cut] + syncTruncatedSuffix
}

func rowBatchEndWithLimit(rows []Row, start, headerBytes, maxBytes int) (int, error) {
	size := headerBytes
	end := start
	for end < len(rows) {
		encoded, err := json.Marshal(rows[end])
		if err != nil {
			return 0, fmt.Errorf("encoding sync row: %w", err)
		}
		additional := len(encoded)
		if end > start {
			additional++ // comma between rows
		}
		if size+additional > maxBytes || (end > start && size+additional > targetRowRequestBytes) {
			break
		}
		size += additional
		end++
	}
	if end == start {
		return 0, fmt.Errorf("sync row %s exceeds the request size limit", rows[start].ID)
	}
	return end, nil
}

// readRows reads rows to upload from a table or one of its streams. Keyframes point at manifests without
// since-excluded paths (see referencedHashes; bs may be nil only when no
// keyframes are read), and operations on such paths reference no content.
func readRows(db *sql.DB, bs *blob.Store, stream, after string, limit int) ([]Row, []string, error) {
	table, part := store.StreamRange(stream)
	valid := table == "context_snapshots"
	for _, t := range tables {
		if table == t {
			valid = true
			break
		}
	}
	if !valid {
		return nil, nil, errors.New("invalid sync table")
	}
	query := "SELECT * FROM " + table + " WHERE id > ? AND " + part + " ORDER BY id LIMIT ?"
	args := []any{after, limit}
	if table == "commits" {
		// The authorship of a commit made during a turn is corrected when the
		// turn ends, and an uploaded commit is never sent again. So wait for
		// the turn, but at most a day: some turns never report their end.
		const settled = `at<COALESCE((SELECT MIN(t.started_at) FROM sessions s JOIN turns t ON t.session_id=s.id
			WHERE s.ended_at IS NULL AND t.ended_at IS NULL AND t.started_at>?),at+1)`
		dayAgo := time.Now().Add(-24 * time.Hour).UnixMilli()
		query = "SELECT * FROM commits WHERE " + settled + " ORDER BY at, sha LIMIT ?"
		args = []any{dayAgo, limit}
		if after != "" {
			at, sha, ok := strings.Cut(after, ":")
			if !ok || len(at) != 20 || sha == "" {
				return nil, nil, errors.New("invalid commit sync cursor")
			}
			millis, err := strconv.ParseInt(at, 10, 64)
			if err != nil {
				return nil, nil, fmt.Errorf("invalid commit sync cursor: %w", err)
			}
			query = "SELECT * FROM commits WHERE " + settled + " AND (at, sha) > (?, ?) ORDER BY at, sha LIMIT ?"
			args = []any{dayAgo, millis, sha, limit}
		}
	}
	result, err := db.Query(query, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("reading %s for sync: %w", table, err)
	}
	defer result.Close()
	columns, err := result.Columns()
	if err != nil {
		return nil, nil, err
	}
	var out []Row
	var cursors []string
	for result.Next() {
		values := make([]any, len(columns))
		ptrs := make([]any, len(columns))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := result.Scan(ptrs...); err != nil {
			return nil, nil, err
		}
		data := make(map[string]any, len(columns))
		for i, col := range columns {
			if table == "sync_updates" && col == "data" {
				var raw []byte
				switch value := values[i].(type) {
				case []byte:
					raw = value
				case string:
					raw = []byte(value)
				default:
					return nil, nil, errors.New("local sync update has invalid data")
				}
				cleaned, err := (redact.Redactor{}).JSON(raw)
				if err != nil {
					return nil, nil, fmt.Errorf("redacting local sync update: %w", err)
				}
				var snapshot map[string]any
				if err := json.Unmarshal(cleaned, &snapshot); err != nil {
					return nil, nil, fmt.Errorf("decoding local sync update: %w", err)
				}
				data[col] = snapshot
			} else if b, ok := values[i].([]byte); ok {
				data[col] = string(b)
			} else {
				data[col] = values[i]
			}
		}
		for _, field := range []string{"prompt", "reasoning", "tool_calls", "files_read", "detail", "content", "body", "title", "goal", "actor"} {
			if text, ok := data[field].(string); ok {
				data[field] = (redact.Redactor{}).Text(text)
			}
		}
		switch table {
		case "keyframes":
			if h, ok := data["manifest_hash"].(string); ok {
				if bs == nil {
					return nil, nil, errors.New("reading keyframes for sync requires the object store")
				}
				stripped, err := manifest.StrippedHash(blob.Hash(h), bs)
				if err != nil {
					return nil, nil, fmt.Errorf("leaving excluded paths out of keyframe: %w", err)
				}
				data["manifest_hash"] = string(stripped)
			}
		case "ops":
			manifest.StripOpContent(data)
		case "sync_updates":
			// A correction snapshots the whole operation row, hashes included.
			if snapshot, ok := data["data"].(map[string]any); ok && data["table_name"] == "ops" {
				manifest.StripOpContent(snapshot)
			}
		}
		id, _ := data["id"].(string)
		cursor := id
		if table == "commits" {
			id, _ = data["sha"].(string)
			at, _ := data["at"].(int64)
			cursor = store.CommitPosition(at, id)
		}
		b, err := json.Marshal(data)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, Row{Table: table, ID: id, Data: b})
		cursors = append(cursors, cursor)
		if len(out) == limit {
			break
		}
	}
	if err := result.Err(); err != nil {
		return nil, nil, err
	}
	if err := result.Close(); err != nil {
		return nil, nil, err
	}
	if table == "trails" {
		for i := range out {
			var data map[string]any
			if err := json.Unmarshal(out[i].Data, &data); err != nil {
				return nil, nil, err
			}
			for _, field := range []string{"base", "head"} {
				var key string
				err := db.QueryRow("SELECT id FROM keyframes WHERE seq=?", data[field+"_step"]).Scan(&key)
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				if err != nil {
					return nil, nil, fmt.Errorf("resolving trail identity: %w", err)
				}
				data[field+"_keyframe_id"] = key
			}
			encoded, err := json.Marshal(data)
			if err != nil {
				return nil, nil, err
			}
			out[i].Data = encoded
		}
	}
	return out, cursors, nil
}

func (c *Client) syncBlobs(ctx context.Context) (int, error) {
	return c.syncBlobsWithLimits(ctx, &serverLimits{rowRequestBytes: maxRowRequestBytes, blobBytes: 8 << 20})
}

func (c *Client) syncBlobsWithLimits(ctx context.Context, limits *serverLimits) (int, error) {
	hashes, err := referencedHashes(c.DB, c.Blobs, true)
	if err != nil {
		return 0, err
	}
	uploaded := 0
	for start := 0; start < len(hashes); start += blobHaveBatchSize {
		end := min(start+blobHaveBatchSize, len(hashes))
		var reply struct {
			Need []string `json:"need"`
		}
		if err := c.post(ctx, "/v1/sync/blobs/have", map[string]any{"repo": c.Config.Remote, "mode": c.Config.Mode, "hashes": hashes[start:end]}, &reply); err != nil {
			return uploaded, err
		}
		allowed := make(map[string]bool, end-start)
		for _, h := range hashes[start:end] {
			allowed[h] = true
		}
		for _, h := range reply.Need {
			if !allowed[h] {
				return uploaded, errors.New("sync server requested an unknown blob")
			}
			chunks, err := c.Blobs.Chunks(blob.Hash(h))
			if err != nil {
				return uploaded, err
			}
			if len(chunks) > 0 {
				if err := c.uploadChunked(ctx, h, chunks); err != nil {
					return uploaded, err
				}
				uploaded++
				continue
			}
			r, err := c.Blobs.Get(blob.Hash(h))
			if err != nil {
				return uploaded, err
			}
			plain, err := io.ReadAll(r)
			r.Close()
			if err != nil {
				return uploaded, err
			}
			if len(plain) > limits.blobBytes {
				if err := c.uploadLegacyBlobChunked(ctx, h, plain); err != nil {
					return uploaded, err
				}
				uploaded++
				continue
			}
			encoded := base64.StdEncoding.EncodeToString(plain)
			if c.Cipher != nil {
				encoded, err = c.Cipher.Seal(plain, "blob:"+h)
				if err != nil {
					return uploaded, err
				}
			}
			request := map[string]any{"repo": c.Config.Remote, "mode": c.Config.Mode, "hash": h, "payload": encoded}
			if c.Cipher != nil {
				request["salt"] = base64.StdEncoding.EncodeToString(c.Cipher.Salt)
			}
			if err := c.post(ctx, "/v1/sync/blobs", request, nil); err != nil {
				if isPayloadTooLarge(err) && len(plain) > 64*1024 {
					c.ensureServerLimits(ctx, limits)
					if limits.blobBytes > freeBlobBytes {
						limits.blobBytes = freeBlobBytes
					}
					if cerr := c.uploadLegacyBlobChunked(ctx, h, plain); cerr == nil {
						uploaded++
						continue
					}
				}
				return uploaded, err
			}
			uploaded++
		}
	}
	return uploaded, nil
}

// uploadLegacyBlobChunked splits an older unchunked blob exceeding the server's
// whole-blob limit into 64 KiB chunks in the local store and uploads it via
// chunked-v1 without changing its whole-file SHA-256 identity.
func (c *Client) uploadLegacyBlobChunked(ctx context.Context, hash string, plain []byte) error {
	if _, err := c.Blobs.Put(bytes.NewReader(plain)); err != nil {
		return err
	}
	chunks, err := c.Blobs.Chunks(blob.Hash(hash))
	if err != nil {
		return err
	}
	if len(chunks) == 0 {
		return errors.New("could not chunk oversized blob")
	}
	return c.uploadChunked(ctx, hash, chunks)
}

// referencedHashes lists the objects a history needs. Content of paths Trace
// now excludes (credential files captured before their exclusion was added)
// is never needed: restores skip those paths. With strip, for an upload,
// manifests listing such paths are replaced by stripped copies, as readRows
// does for keyframe rows, so the upload is self-consistent and their bytes
// stay local. Without it, for a recovery, the recorded manifests themselves
// are required.
func referencedHashes(db *sql.DB, bs *blob.Store, strip bool) ([]string, error) {
	marked := map[string]bool{}
	rows, err := db.Query("SELECT manifest_hash FROM keyframes")
	if err != nil {
		return nil, fmt.Errorf("reading keyframes for sync: %w", err)
	}
	var manifests []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			rows.Close()
			return nil, err
		}
		manifests = append(manifests, h)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for _, h := range manifests {
		if strip {
			stripped, _, err := manifest.StripExcluded(blob.Hash(h), bs, bs)
			if err != nil {
				return nil, err
			}
			h = string(stripped)
		}
		marked[h] = true
		m, err := manifest.Load(blob.Hash(h), bs)
		if err != nil {
			return nil, err
		}
		for rel, entry := range m {
			if !manifest.Excluded(rel) {
				marked[string(entry.Hash)] = true
			}
		}
	}
	rows, err = db.Query("SELECT path, COALESCE(before_hash,''), COALESCE(after_hash,'') FROM ops")
	if err != nil {
		return nil, fmt.Errorf("reading operations for sync: %w", err)
	}
	for rows.Next() {
		var rel, before, after string
		if err := rows.Scan(&rel, &before, &after); err != nil {
			rows.Close()
			return nil, err
		}
		if manifest.Excluded(rel) {
			continue
		}
		if before != "" {
			marked[before] = true
		}
		if after != "" {
			marked[after] = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	hashes := make([]string, 0, len(marked))
	for h := range marked {
		hashes = append(hashes, h)
	}
	sort.Strings(hashes)
	return hashes, nil
}
