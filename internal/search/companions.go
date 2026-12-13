package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/platform"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
)

const maxCompanionOutput = 1 << 20

// CompanionTimeout bounds one memory or code source. The default matches the
// MCP companion tools; it is a variable so tests can shorten it.
var CompanionTimeout = 5 * time.Second

var companionPrograms = map[string]string{
	Memory: "trace-brain",
	Code:   "trace-graph",
}

var companionStores = map[string]string{
	Memory: "brain",
	Code:   "graph",
}

// MemorySource searches saved memories with `trace-brain context` (structured
// protocol-1 JSON, safe against leading-dash queries).
func MemorySource(ctx context.Context, root, query string, limit int) Source {
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	return companionSource(ctx, root, Memory, []string{"context", "--query=" + query, "--limit", strconv.Itoa(limit)}, limit)
}

// CodeSource searches the code map with `trace-graph query --json`.
func CodeSource(ctx context.Context, root, query string, limit int) Source {
	args := []string{"query", "--json"}
	if limit > 0 {
		args = append(args, "--limit", strconv.Itoa(limit))
	}
	args = append(args, "--", query)
	return companionSource(ctx, root, Code, args, limit)
}

func companionSource(ctx context.Context, root, source string, args []string, limit int) Source {
	program := companionPrograms[source]
	exe, err := companions.Program(program)
	if err != nil {
		return Unavailable(program + " not installed")
	}
	db := companions.DBPath(root, companionStores[source])
	info, err := os.Stat(db)
	if err != nil {
		if os.IsNotExist(err) {
			return Unavailable(program + " index not built yet")
		}
		return Error(program + " database is unavailable")
	}
	if !info.Mode().IsRegular() {
		return Error(program + " database is not a regular file")
	}
	full := []string{"--db", db}
	if source == Code {
		full = append(full, "--repo", root)
	}
	full = append(full, args...)
	raw, failure := runCompanion(ctx, root, program, exe, full...)
	if failure != nil {
		return *failure
	}
	return parseCompanion(source, raw, limit)
}

// runCompanion runs one companion with a deadline and a bounded output. It
// returns a source describing the failure instead of an error so one broken
// companion cannot fail the whole search.
func runCompanion(ctx context.Context, root, name, exe string, args ...string) ([]byte, *Source) {
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, CompanionTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = root
	group := platform.NewProcessGroup(cmd)
	cmd.Cancel = func() error {
		err := group.Kill()
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
	stdout := &cappedBuffer{limit: maxCompanionOutput}
	stderr := &cappedBuffer{limit: 4096}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := group.Run(); err != nil {
		failure := Error(name + " failed")
		switch {
		case stdout.exceeded || stderr.exceeded:
			failure = Error(name + " output exceeds limit")
		case parent.Err() != nil:
			failure = Error(name + " cancelled")
		case ctx.Err() == context.DeadlineExceeded:
			failure = Error(name + " timed out")
		}
		return nil, &failure
	}
	return stdout.buf.Bytes(), nil
}

type cappedBuffer struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.buf.Len() {
		b.exceeded = true
		return 0, errors.New("companion output exceeds limit")
	}
	return b.buf.Write(p)
}

// parseCompanion accepts the companion's JSON when it has a recognized shape
// and otherwise falls back to one result per non-empty text line.
func parseCompanion(source string, raw []byte, limit int) Source {
	results, status, structured := parseCompanionJSON(source, raw)
	switch status {
	case "", "ready":
	case "missing_index":
		return Unavailable(companionPrograms[source] + " index not built yet")
	case "needs_refresh":
		return Unavailable(companionPrograms[source] + " index needs refresh")
	case "needs_embeddings":
		return Unavailable(companionPrograms[source] + " embeddings are missing")
	case "not_installed":
		return Unavailable(companionPrograms[source] + " not installed")
	default:
		return Error(companionPrograms[source] + " returned an invalid response")
	}
	if !structured {
		results = textResults(source, raw)
	}
	if limit > 0 && len(results) > limit {
		results = results[:limit]
	}
	return OK(results)
}

func parseCompanionJSON(source string, raw []byte) ([]Result, string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, "", true
	}
	switch trimmed[0] {
	case '[':
		var items []json.RawMessage
		if json.Unmarshal(trimmed, &items) != nil {
			return nil, "", false
		}
		return convertItems(source, items), "", true
	case '{':
	default:
		return nil, "", false
	}
	var envelope struct {
		Status   string            `json:"status"`
		Memories []json.RawMessage `json:"memories"`
		Symbols  []json.RawMessage `json:"symbols"`
		Results  []json.RawMessage `json:"results"`
	}
	if json.Unmarshal(trimmed, &envelope) != nil {
		return nil, "", false
	}
	var items []json.RawMessage
	switch source {
	case Memory:
		items = envelope.Memories
	case Code:
		items = envelope.Symbols
	}
	if items == nil {
		items = envelope.Results
	}
	recognized := envelope.Status != "" || envelope.Memories != nil ||
		envelope.Symbols != nil || envelope.Results != nil
	if !recognized {
		return nil, "", false
	}
	return convertItems(source, items), envelope.Status, true
}

// companionItem covers the fields Brain and Graph use across their JSON
// commands. Unknown fields are ignored.
type companionItem struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Content   string   `json:"content"`
	Text      string   `json:"text"`
	Summary   string   `json:"summary"`
	Name      string   `json:"name"`
	Signature string   `json:"signature"`
	File      string   `json:"file"`
	Path      string   `json:"path"`
	Line      int      `json:"line"`
	Score     *float64 `json:"score"`
	At        int64    `json:"at"`
	CreatedAt int64    `json:"created_at"`
}

func redactResult(r Result) Result {
	redactor := redact.Redactor{}
	r.ID = redactor.Text(r.ID)
	r.Kind = redactor.Text(r.Kind)
	r.Text = redactor.Text(r.Text)
	r.Path = redactor.Text(r.Path)
	r.Snippet = redactor.Text(r.Snippet)
	r.Repo = redactor.Text(r.Repo)
	return r
}

func convertItems(source string, items []json.RawMessage) []Result {
	results := make([]Result, 0, len(items))
	for _, raw := range items {
		var text string
		if json.Unmarshal(raw, &text) == nil {
			if text = strings.TrimSpace(text); text != "" {
				results = append(results, redactResult(Result{Kind: defaultKind(source), Text: text}))
			}
			continue
		}
		var item companionItem
		if json.Unmarshal(raw, &item) != nil {
			continue
		}
		result := redactResult(item.result(source))
		if result.Text == "" && result.Path == "" && result.ID == "" {
			continue
		}
		results = append(results, result)
	}
	return results
}

func (item companionItem) result(source string) Result {
	result := Result{ID: item.ID, Kind: item.Kind, Score: item.Score, At: item.At}
	if result.At == 0 {
		result.At = item.CreatedAt
	}
	if source == Code {
		result.Path, result.Line = item.File, item.Line
		if result.Path == "" {
			result.Path = item.Path
		}
		result.Text = firstNonEmpty(item.Signature, item.Name, item.Content, item.Text)
		if result.Kind == "" {
			result.Kind = "symbol"
		}
		return result
	}
	result.Text = firstNonEmpty(item.Content, item.Text, item.Summary, item.Name)
	if result.Kind == "" {
		result.Kind = "memory"
	}
	return result
}

func textResults(source string, raw []byte) []Result {
	results := []Result{}
	for _, line := range strings.Split(string(raw), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			results = append(results, redactResult(Result{Kind: defaultKind(source), Text: line}))
		}
	}
	return results
}

func defaultKind(source string) string {
	if source == Code {
		return "symbol"
	}
	return "memory"
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
