package otel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/redact"
)

// ExportOptions controls OTLP trace export. Content (prompts/responses) is
// omitted by default so exports remain safe, metadata-only telemetry unless
// explicitly opted in.
type ExportOptions struct {
	SessionID      string
	IncludeContent bool
	ServiceVersion string
	Limit          int
}

// ExportStats summarizes an exported OTLP payload.
type ExportStats struct {
	Sessions int `json:"sessions"`
	Spans    int `json:"spans"`
}

// OTLP/HTTP JSON wire structures following the OpenTelemetry OTLP/JSON
// specification:
//   - traceId is 32-char lowercase hex; spanId/parentSpanId are 16-char hex.
//   - 64-bit integers (startTimeUnixNano, endTimeUnixNano, intValue) are JSON
//     strings, never bare numbers.
//   - SpanKind and Status.Code are numeric integers, never enum names.
type exportRequest struct {
	ResourceSpans []resourceSpans `json:"resourceSpans"`
}

type resourceSpans struct {
	Resource   resource     `json:"resource"`
	ScopeSpans []scopeSpans `json:"scopeSpans"`
}

type resource struct {
	Attributes []keyValue `json:"attributes"`
}

type scopeSpans struct {
	Scope instrumentationScope `json:"scope"`
	Spans []otlpSpan           `json:"spans"`
}

type instrumentationScope struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

type otlpSpan struct {
	TraceID           string     `json:"traceId"`
	SpanID            string     `json:"spanId"`
	ParentSpanID      string     `json:"parentSpanId,omitempty"`
	Name              string     `json:"name"`
	Kind              int        `json:"kind"`
	StartTimeUnixNano string     `json:"startTimeUnixNano"`
	EndTimeUnixNano   string     `json:"endTimeUnixNano"`
	Attributes        []keyValue `json:"attributes,omitempty"`
	Status            spanStatus `json:"status"`
}

type spanStatus struct {
	Code    int    `json:"code"`
	Message string `json:"message,omitempty"`
}

type keyValue struct {
	Key   string   `json:"key"`
	Value anyValue `json:"value"`
}

type anyValue struct {
	StringValue *string     `json:"stringValue,omitempty"`
	IntValue    *string     `json:"intValue,omitempty"`
	DoubleValue *float64    `json:"doubleValue,omitempty"`
	BoolValue   *bool       `json:"boolValue,omitempty"`
	ArrayValue  *arrayValue `json:"arrayValue,omitempty"`
}

type arrayValue struct {
	Values []anyValue `json:"values"`
}

func strAttr(k, v string) keyValue {
	return keyValue{Key: k, Value: anyValue{StringValue: &v}}
}

func intAttr(k string, v int64) keyValue {
	s := strconv.FormatInt(v, 10)
	return keyValue{Key: k, Value: anyValue{IntValue: &s}}
}

func floatAttr(k string, v float64) keyValue {
	return keyValue{Key: k, Value: anyValue{DoubleValue: &v}}
}

func boolAttr(k string, v bool) keyValue {
	return keyValue{Key: k, Value: anyValue{BoolValue: &v}}
}

// VCSMeta holds OpenTelemetry VCS Release Candidate resource attributes.
type VCSMeta struct {
	RepoURL      string
	RepoName     string
	ProviderName string
	HeadName     string
	HeadRevision string
}

// ReadVCSMeta inspects the Git repository at root and normalizes values per
// OpenTelemetry VCS semantic conventions:
// - vcs.repository.url.full omits trailing ".git" and embedded credentials.
// - vcs.repository.name is the repository basename only (never "org/repo").
func ReadVCSMeta(root string) VCSMeta {
	if root == "" {
		return VCSMeta{}
	}
	var m VCSMeta
	if raw := gitTrim(root, "remote", "get-url", "origin"); raw != "" {
		m.RepoURL, m.RepoName, m.ProviderName = NormalizeRemoteURL(raw)
	}
	if m.RepoName == "" {
		m.RepoName = path.Base(strings.ReplaceAll(root, "\\", "/"))
	}
	m.HeadName = gitTrim(root, "rev-parse", "--abbrev-ref", "HEAD")
	if m.HeadName == "HEAD" {
		m.HeadName = ""
	}
	m.HeadRevision = gitTrim(root, "rev-parse", "HEAD")
	return m
}

func gitTrim(root string, args ...string) string {
	out, err := exec.Command("git", append([]string{"-C", root}, args...)...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// NormalizeRemoteURL converts HTTPS or SCP-style SSH Git remote URLs into a
// canonical browser URL (no credentials, no trailing ".git"), basename-only
// repository name, and recognized vcs.provider.name.
func NormalizeRemoteURL(raw string) (fullURL, repoName, provider string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", ""
	}
	var host, urlPath string
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return "", "", ""
		}
		host = strings.ToLower(u.Hostname())
		urlPath = strings.TrimRight(u.Path, "/")
		urlPath = strings.TrimSuffix(urlPath, ".git")
		scheme := u.Scheme
		if scheme == "ssh" || scheme == "git" {
			scheme = "https"
		}
		fullURL = scheme + "://" + host + urlPath
	} else if at := strings.IndexByte(raw, '@'); at >= 0 {
		rest := raw[at+1:]
		h, p, ok := strings.Cut(rest, ":")
		if !ok || h == "" || p == "" {
			return "", "", ""
		}
		host = strings.ToLower(h)
		urlPath = "/" + strings.TrimSuffix(strings.Trim(p, "/"), ".git")
		fullURL = "https://" + host + urlPath
	} else {
		return "", "", ""
	}
	base := path.Base(urlPath)
	if base != "" && base != "." && base != "/" {
		repoName = base
	}
	switch {
	case host == "github.com" || strings.HasSuffix(host, ".github.com"):
		provider = "github"
	case host == "gitlab.com" || strings.HasSuffix(host, ".gitlab.com"):
		provider = "gitlab"
	case host == "bitbucket.org" || strings.HasSuffix(host, ".bitbucket.org"):
		provider = "bitbucket"
	case strings.Contains(host, "gitea"):
		provider = "gitea"
	}
	return fullURL, repoName, provider
}

// ProviderName maps an agent or model identifier to the OpenTelemetry GenAI
// gen_ai.provider.name convention (never emitting deprecated gen_ai.system).
func ProviderName(agent, model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.HasPrefix(m, "claude") || strings.Contains(m, "anthropic"):
		return "anthropic"
	case strings.HasPrefix(m, "gpt-") || strings.HasPrefix(m, "o1") || strings.HasPrefix(m, "o3") || strings.HasPrefix(m, "o4") || strings.Contains(m, "codex") || strings.Contains(m, "openai"):
		return "openai"
	case strings.HasPrefix(m, "gemini") || strings.Contains(m, "vertex"):
		return "gcp.gemini"
	case strings.HasPrefix(m, "deepseek"):
		return "deepseek"
	}
	switch strings.ToLower(strings.TrimSpace(agent)) {
	case "claude-code":
		return "anthropic"
	case "codex", "codex-cli":
		return "openai"
	case "gemini", "agy", "antigravity":
		return "gcp.gemini"
	}
	return ""
}

// ExportTracesJSON builds a strict OTLP/HTTP JSON traces payload from the
// repository's local Trace database. Stored spans (schema v31+) are exported
// directly; legacy sessions created before v31 are synthesized deterministically
// from sessions, turns and ops.
func ExportTracesJSON(db *sql.DB, root string, opts ExportOptions) ([]byte, ExportStats, error) {
	version := opts.ServiceVersion
	if version == "" {
		version = "dev"
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 200
	}
	sessionIDs, err := selectSessions(db, opts.SessionID, limit)
	if err != nil {
		return nil, ExportStats{}, err
	}
	redactor := redact.Redactor{PII: true}
	var spans []otlpSpan
	for _, sid := range sessionIDs {
		sessionSpans, err := loadSessionSpans(db, sid, opts.IncludeContent, redactor)
		if err != nil {
			return nil, ExportStats{}, err
		}
		spans = append(spans, sessionSpans...)
	}
	vcs := ReadVCSMeta(root)
	resAttrs := []keyValue{
		strAttr("service.name", "trace-cli"),
		strAttr("service.version", version),
	}
	if vcs.RepoURL != "" {
		resAttrs = append(resAttrs, strAttr("vcs.repository.url.full", vcs.RepoURL))
	}
	if vcs.RepoName != "" {
		resAttrs = append(resAttrs, strAttr("vcs.repository.name", vcs.RepoName))
	}
	if vcs.ProviderName != "" {
		resAttrs = append(resAttrs, strAttr("vcs.provider.name", vcs.ProviderName))
	}
	if vcs.HeadName != "" {
		resAttrs = append(resAttrs, strAttr("vcs.ref.head.name", vcs.HeadName))
	}
	if vcs.HeadRevision != "" {
		resAttrs = append(resAttrs, strAttr("vcs.ref.head.revision", vcs.HeadRevision))
	}
	req := exportRequest{
		ResourceSpans: []resourceSpans{{
			Resource: resource{Attributes: resAttrs},
			ScopeSpans: []scopeSpans{{
				Scope: instrumentationScope{Name: "dev.usetrace.trace", Version: version},
				Spans: spans,
			}},
		}},
	}
	if req.ResourceSpans[0].ScopeSpans[0].Spans == nil {
		req.ResourceSpans[0].ScopeSpans[0].Spans = []otlpSpan{}
	}
	body, err := json.MarshalIndent(req, "", "  ")
	if err != nil {
		return nil, ExportStats{}, fmt.Errorf("marshaling OTLP traces: %w", err)
	}
	body = append(body, '\n')
	return body, ExportStats{Sessions: len(sessionIDs), Spans: len(spans)}, nil
}

func selectSessions(db *sql.DB, sessionID string, limit int) ([]string, error) {
	if sessionID != "" {
		var exists string
		if err := db.QueryRow("SELECT id FROM sessions WHERE id=?", sessionID).Scan(&exists); err != nil {
			return nil, fmt.Errorf("session %q not found: %w", sessionID, err)
		}
		// Include descendant subagent sessions so a single-session export
		// captures the entire parent->child tree.
		return collectSubtreeIDs(db, sessionID)
	}
	rows, err := db.Query("SELECT id FROM sessions ORDER BY started_at DESC, id DESC LIMIT ?", limit)
	if err != nil {
		return nil, fmt.Errorf("listing sessions for OTLP export: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func collectSubtreeIDs(db *sql.DB, rootID string) ([]string, error) {
	seen := map[string]bool{rootID: true}
	queue := []string{rootID}
	order := []string{rootID}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		var agentSID string
		_ = db.QueryRow("SELECT COALESCE(agent_sid,'') FROM sessions WHERE id=?", cur).Scan(&agentSID)
		rows, err := db.Query("SELECT id FROM sessions WHERE parent_session_id=? OR (?<>'' AND parent_session_id=?) ORDER BY started_at ASC", cur, agentSID, agentSID)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var child string
			if err := rows.Scan(&child); err != nil {
				rows.Close()
				return nil, err
			}
			if !seen[child] {
				seen[child] = true
				queue = append(queue, child)
				order = append(order, child)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return order, nil
}

func loadSessionSpans(db *sql.DB, sessionID string, includeContent bool, redactor redact.Redactor) ([]otlpSpan, error) {
	var agent string
	_ = db.QueryRow("SELECT COALESCE(agent,'') FROM sessions WHERE id=?", sessionID).Scan(&agent)
	promptByTurn := map[string]string{}
	if includeContent {
		if rows, err := db.Query("SELECT id, COALESCE(prompt,'') FROM turns WHERE session_id=?", sessionID); err == nil {
			for rows.Next() {
				var tid, prompt string
				if rows.Scan(&tid, &prompt) == nil && prompt != "" {
					promptByTurn[tid] = redactor.Text(prompt)
				}
			}
			rows.Close()
		}
	}
	rows, err := db.Query(`SELECT span_id, trace_id, parent_span_id, turn_id, kind, name, operation, status_code, start_ms, end_ms, attrs_json
		FROM spans WHERE session_id=? ORDER BY start_ms ASC, span_id ASC`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("reading spans for session %s: %w", sessionID, err)
	}
	defer rows.Close()
	var out []otlpSpan
	for rows.Next() {
		var spanID, traceID, parentID, turnID, name, op, attrsRaw string
		var kind, status int
		var startMs, endMs int64
		if err := rows.Scan(&spanID, &traceID, &parentID, &turnID, &kind, &name, &op, &status, &startMs, &endMs, &attrsRaw); err != nil {
			return nil, err
		}
		if endMs < startMs {
			endMs = startMs
		}
		rawAttrs := map[string]any{}
		if attrsRaw != "" {
			_ = json.Unmarshal([]byte(attrsRaw), &rawAttrs)
		}
		attrs := normalizeSpanAttrs(rawAttrs, agent, op)
		if includeContent && op == "chat" && turnID != "" {
			if p := promptByTurn[turnID]; p != "" {
				attrs = append(attrs, strAttr("trace.prompt.redacted", p))
			}
		}
		out = append(out, otlpSpan{
			TraceID:           traceID,
			SpanID:            spanID,
			ParentSpanID:      parentID,
			Name:              name,
			Kind:              kind,
			StartTimeUnixNano: msToUnixNanoString(startMs),
			EndTimeUnixNano:   msToUnixNanoString(endMs),
			Attributes:        attrs,
			Status:            spanStatus{Code: status},
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) > 0 {
		return out, nil
	}
	return synthesizeLegacySessionSpans(db, sessionID, includeContent, redactor)
}

func normalizeSpanAttrs(raw map[string]any, agent, op string) []keyValue {
	model, _ := raw["gen_ai.request.model"].(string)
	if _, hasProvider := raw["gen_ai.provider.name"]; !hasProvider {
		if prov := ProviderName(agent, model); prov != "" {
			raw["gen_ai.provider.name"] = prov
		}
	}
	if op != "" {
		if _, ok := raw["gen_ai.operation.name"]; !ok {
			raw["gen_ai.operation.name"] = op
		}
	}
	// Never emit deprecated gen_ai.system or fabricated gen_ai.agent.id.
	delete(raw, "gen_ai.system")
	delete(raw, "gen_ai.agent.id")

	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]keyValue, 0, len(keys))
	for _, k := range keys {
		v := raw[k]
		switch val := v.(type) {
		case string:
			if val != "" {
				out = append(out, strAttr(k, val))
			}
		case bool:
			out = append(out, boolAttr(k, val))
		case float64:
			if isIntegerAttr(k) {
				iv := int64(val)
				if iv > 0 || !isOmitZeroTokenAttr(k) {
					out = append(out, intAttr(k, iv))
				}
			} else {
				out = append(out, floatAttr(k, val))
			}
		case int64:
			if val > 0 || !isOmitZeroTokenAttr(k) {
				out = append(out, intAttr(k, val))
			}
		case int:
			iv := int64(val)
			if iv > 0 || !isOmitZeroTokenAttr(k) {
				out = append(out, intAttr(k, iv))
			}
		}
	}
	return out
}

func isIntegerAttr(k string) bool {
	return strings.HasPrefix(k, "gen_ai.usage.") ||
		k == "trace.files.count" ||
		k == "trace.files.changed"
}

func isOmitZeroTokenAttr(k string) bool {
	return k == "gen_ai.usage.cache_read.input_tokens" ||
		k == "gen_ai.usage.cache_creation.input_tokens" ||
		k == "gen_ai.usage.reasoning.output_tokens"
}

func synthesizeLegacySessionSpans(db *sql.DB, sessionID string, includeContent bool, redactor redact.Redactor) ([]otlpSpan, error) {
	var agent, parentSID string
	var startedAt int64
	var endedAt sql.NullInt64
	if err := db.QueryRow(`SELECT COALESCE(agent,''), COALESCE(parent_session_id,''), started_at, ended_at FROM sessions WHERE id=?`, sessionID).
		Scan(&agent, &parentSID, &startedAt, &endedAt); err != nil {
		return nil, err
	}
	endMs := startedAt
	if endedAt.Valid && endedAt.Int64 >= startedAt {
		endMs = endedAt.Int64
	}
	traceID := deterministicHex("trace:"+sessionID, 16)
	rootSpanID := deterministicHex("session:"+sessionID, 8)
	rootName := "invoke_agent"
	if agent != "" {
		rootName += " " + agent
	}
	rootAttrs := map[string]any{
		"gen_ai.operation.name":  "invoke_agent",
		"gen_ai.conversation.id": sessionID,
	}
	if agent != "" {
		rootAttrs["gen_ai.agent.name"] = agent
	}
	if parentSID != "" {
		rootAttrs["trace.parent_session_id"] = parentSID
	}
	spans := []otlpSpan{{
		TraceID:           traceID,
		SpanID:            rootSpanID,
		Name:              rootName,
		Kind:              1,
		StartTimeUnixNano: msToUnixNanoString(startedAt),
		EndTimeUnixNano:   msToUnixNanoString(endMs),
		Attributes:        normalizeSpanAttrs(rootAttrs, agent, "invoke_agent"),
		Status:            spanStatus{Code: 1},
	}}
	rows, err := db.Query(`SELECT id, COALESCE(prompt,''), COALESCE(model,''), started_at, ended_at,
		COALESCE(tokens_in,0), COALESCE(tokens_out,0), COALESCE(cache_read_tokens,0),
		COALESCE(cache_write_tokens,0), COALESCE(reasoning_tokens,0), COALESCE(cost_usd,0), COALESCE(pricing_source,'')
		FROM turns WHERE session_id=? ORDER BY seq ASC, started_at ASC`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var tid, prompt, model, pricingSource string
		var tStart, tIn, tOut, cRead, cWrite, rTok int64
		var tEnd sql.NullInt64
		var cost float64
		if err := rows.Scan(&tid, &prompt, &model, &tStart, &tEnd, &tIn, &tOut, &cRead, &cWrite, &rTok, &cost, &pricingSource); err != nil {
			return nil, err
		}
		te := tStart
		if tEnd.Valid && tEnd.Int64 >= tStart {
			te = tEnd.Int64
		}
		if te > endMs {
			endMs = te
			spans[0].EndTimeUnixNano = msToUnixNanoString(endMs)
		}
		attrs := map[string]any{
			"gen_ai.operation.name":  "chat",
			"gen_ai.conversation.id": sessionID,
			"trace.turn_id":          tid,
		}
		if agent != "" {
			attrs["gen_ai.agent.name"] = agent
		}
		if model != "" {
			attrs["gen_ai.request.model"] = model
			attrs["gen_ai.response.model"] = model
		}
		if tIn > 0 {
			attrs["gen_ai.usage.input_tokens"] = tIn
		}
		if tOut > 0 {
			attrs["gen_ai.usage.output_tokens"] = tOut
		}
		if cRead > 0 {
			attrs["gen_ai.usage.cache_read.input_tokens"] = cRead
		}
		if cWrite > 0 {
			attrs["gen_ai.usage.cache_creation.input_tokens"] = cWrite
		}
		if rTok > 0 {
			attrs["gen_ai.usage.reasoning.output_tokens"] = rTok
		}
		if cost > 0 {
			attrs["trace.cost.usd"] = cost
		}
		if pricingSource != "" {
			attrs["trace.pricing.source"] = pricingSource
		}
		kind := 1
		name := "chat"
		if model != "" {
			kind = 3
			name = "chat " + model
		} else if agent != "" {
			name = "chat " + agent
		}
		kvs := normalizeSpanAttrs(attrs, agent, "chat")
		if includeContent && prompt != "" {
			kvs = append(kvs, strAttr("trace.prompt.redacted", redactor.Text(prompt)))
		}
		spans = append(spans, otlpSpan{
			TraceID:           traceID,
			SpanID:            deterministicHex("turn:"+tid, 8),
			ParentSpanID:      rootSpanID,
			Name:              name,
			Kind:              kind,
			StartTimeUnixNano: msToUnixNanoString(tStart),
			EndTimeUnixNano:   msToUnixNanoString(te),
			Attributes:        kvs,
			Status:            spanStatus{Code: 1},
		})
	}
	return spans, rows.Err()
}

func deterministicHex(seed string, nBytes int) string {
	sum := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(sum[:nBytes])
}

func msToUnixNanoString(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	return strconv.FormatInt(ms*int64(time.Millisecond), 10)
}

// SendTraces POSTs an OTLP/HTTP JSON traces payload to tracesURL.
func SendTraces(ctx context.Context, client *http.Client, tracesURL string, headers map[string]string, payload []byte) error {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	c := *client
	if c.CheckRedirect == nil {
		c.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tracesURL, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("building OTLP request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		if strings.EqualFold(k, "content-type") {
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("sending OTLP traces: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("OTLP collector rejected traces (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	return nil
}
