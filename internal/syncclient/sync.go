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

	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/store"
)

const rowBatchSize = 40
const blobHaveBatchSize = 500
const targetRowRequestBytes = 128 << 10
const maxRowRequestBytes = 7 << 20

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

type State struct {
	Target  string            `json:"target"`
	Cursors map[string]string `json:"cursors"`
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
	if err := os.Rename(f.Name(), path); err != nil {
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
	statePath := filepath.Join(c.TraceDir, "sync-state.json")
	state, err := loadState(statePath)
	if err != nil {
		return 0, 0, err
	}
	// Protocol 2 stores history under immutable GitHub repository identities.
	// Re-upload rows once so an old name-keyed cursor cannot hide them.
	target := c.Config.Endpoint + "|" + c.Config.Remote + "|" + c.Config.Mode + "|v2"
	if c.Config.Mode == "personal" {
		target += "|" + c.Config.ConnectionID
	}
	if state.Target != target {
		state = State{Target: target, Cursors: map[string]string{}}
	}
	blobs, err := c.syncBlobs(ctx)
	if err != nil {
		return 0, 0, err
	}
	rowCount := 0
	for _, table := range c.syncTables() {
		limit := rowBatchSize
		if table == "sync_updates" {
			// Each operation correction also updates its Team dashboard index.
			limit = rowBatchSize / 2
		}
		for {
			rows, cursors, err := readRows(c.DB, c.Blobs, table, state.Cursors[table], limit)
			if err != nil {
				return blobs, rowCount, err
			}
			if len(rows) == 0 {
				break
			}
			if c.Cipher != nil {
				for i := range rows {
					rows[i].Ciphertext, err = c.Cipher.Seal(rows[i].Data, rows[i].Table+":"+rows[i].ID)
					if err != nil {
						return blobs, rowCount, err
					}
					rows[i].Data = nil
				}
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
				end, err := rowBatchEnd(rows, start, len(header))
				if err != nil {
					return blobs, rowCount, err
				}
				request["rows"] = rows[start:end]
				if err := c.post(ctx, "/v1/sync/rows", request, nil); err != nil {
					return blobs, rowCount, err
				}
				state.Cursors[table] = cursors[end-1]
				if err := saveState(statePath, state); err != nil {
					return blobs, rowCount, err
				}
				rowCount += end - start
				start = end
			}
			if len(rows) < limit {
				break
			}
		}
	}
	return blobs, rowCount, nil
}

func rowBatchEnd(rows []Row, start, headerBytes int) (int, error) {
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
		if size+additional > maxRowRequestBytes || (end > start && size+additional > targetRowRequestBytes) {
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

// readRows reads rows to upload. Keyframes point at manifests without
// since-excluded paths (see referencedHashes; bs may be nil only when no
// keyframes are read), and operations on such paths reference no content.
func readRows(db *sql.DB, bs *blob.Store, table, after string, limit int) ([]Row, []string, error) {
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
	query := "SELECT * FROM " + table + " WHERE id > ? ORDER BY id LIMIT ?"
	args := []any{after, limit}
	if table == "commits" {
		query = "SELECT * FROM commits ORDER BY at, sha LIMIT ?"
		args = []any{limit}
		if after != "" {
			at, sha, ok := strings.Cut(after, ":")
			if !ok || len(at) != 20 || sha == "" {
				return nil, nil, errors.New("invalid commit sync cursor")
			}
			millis, err := strconv.ParseInt(at, 10, 64)
			if err != nil {
				return nil, nil, fmt.Errorf("invalid commit sync cursor: %w", err)
			}
			query = "SELECT * FROM commits WHERE (at, sha) > (?, ?) ORDER BY at, sha LIMIT ?"
			args = []any{millis, sha, limit}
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
			cursor = fmt.Sprintf("%020d:%s", data["at"], id)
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
				return uploaded, err
			}
			uploaded++
		}
	}
	return uploaded, nil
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
