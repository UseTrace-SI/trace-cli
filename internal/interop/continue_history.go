package interop

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// Continue (core/util/history.ts, core/index.d.ts) stores each chat as
// <sessionId>.json under ~/.continue/sessions: a Session with sessionId,
// title, workspaceDirectory and a history of ChatHistoryItems, each a
// message (role user, assistant, thinking, tool or system; content a string
// or text and image parts) and its context items (a file is one whose
// uri.type is "file"). The session list, sessions.json in the same folder,
// holds each session's dateCreated (epoch milliseconds as a string). The
// folder holds every workspace's sessions. VS Code builds write
// workspaceDirectory and file URIs as file:// URIs.

type continueSession struct {
	SessionID          string                `json:"sessionId"`
	Title              string                `json:"title"`
	WorkspaceDirectory string                `json:"workspaceDirectory"`
	DateCreated        json.RawMessage       `json:"dateCreated"`
	History            []continueHistoryItem `json:"history"`
}

type continueHistoryItem struct {
	Message struct {
		Role      string          `json:"role"`
		Content   json.RawMessage `json:"content"`
		ToolCalls []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"toolCalls"`
	} `json:"message"`
	ContextItems []continueContextItem `json:"contextItems"`
}

type continueContextItem struct {
	URI *struct {
		Type  string `json:"type"`
		Value string `json:"value"`
	} `json:"uri"`
}

// ContinueLocalPath returns the local path a Continue workspace directory
// or file URI names: a file:// URI or a plain path. Other URIs, such as a
// remote workspace's, name no local path and give "".
func ContinueLocalPath(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || u.Scheme != "file" || (u.Host != "" && u.Host != "localhost") {
			return ""
		}
		s = u.Path
		// file:///c%3A/work is C:/work on Windows.
		if runtime.GOOS == "windows" && len(s) >= 3 && s[0] == '/' && s[2] == ':' {
			s = s[1:]
		}
	}
	if !filepath.IsAbs(s) {
		return ""
	}
	return filepath.Clean(s)
}

// ContinueSessionDates reads Continue's session list (sessions.json) and
// returns each session's creation time in Unix milliseconds.
func ContinueSessionDates(data []byte) map[string]int64 {
	var list []struct {
		SessionID   string          `json:"sessionId"`
		DateCreated json.RawMessage `json:"dateCreated"`
	}
	if json.Unmarshal(data, &list) != nil {
		return nil
	}
	dates := make(map[string]int64, len(list))
	for _, entry := range list {
		if at := continueTimestamp(entry.DateCreated); entry.SessionID != "" && at > 0 {
			dates[entry.SessionID] = at
		}
	}
	return dates
}

// SetStart dates a conversation that its file did not date: it starts at
// at, and its turns follow one millisecond apart.
func (c *ImportedConversation) SetStart(at int64) {
	if c.StartedAt > 0 || at <= 0 {
		return
	}
	c.StartedAt = at
	for i := range c.Turns {
		if c.Turns[i].At == 0 {
			c.Turns[i].At = at + int64(i)
		}
	}
}

// ContinueConversations parses one Continue session file, or a JSON array of
// sessions. ref identifies the file for deterministic IDs.
func ContinueConversations(ref string, data []byte) ([]ImportedConversation, int, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, 0, errors.New("empty Continue session file")
	}
	switch trimmed[0] {
	case '{':
		conv, skipped, err := parseContinueSession(ref, trimmed, 0)
		if err != nil {
			return nil, skipped, err
		}
		return []ImportedConversation{conv}, skipped, nil
	case '[':
		var raw []json.RawMessage
		if err := json.Unmarshal(trimmed, &raw); err != nil {
			return nil, 0, fmt.Errorf("invalid Continue session JSON: %w", err)
		}
		var convs []ImportedConversation
		skipped := 0
		var lastErr error
		for i, item := range raw {
			conv, n, err := parseContinueSession(ref, item, i)
			skipped += n
			if err != nil {
				lastErr = err
				continue
			}
			convs = append(convs, conv)
		}
		if len(convs) == 0 {
			if lastErr != nil {
				return nil, skipped, fmt.Errorf("no Continue chat history in %s: %w", ref, lastErr)
			}
			return nil, skipped, errors.New("no Continue chat history found")
		}
		return convs, skipped, nil
	default:
		return nil, 0, errors.New("not a Continue session file (expected a JSON object or array)")
	}
}

func parseContinueSession(ref string, data []byte, index int) (ImportedConversation, int, error) {
	var session continueSession
	if err := json.Unmarshal(data, &session); err != nil {
		return ImportedConversation{}, 0, fmt.Errorf("invalid Continue session JSON: %w", err)
	}
	if session.History == nil {
		return ImportedConversation{}, 0, errors.New("unsupported Continue session format: no history array (an index file is not a session)")
	}
	conv := ImportedConversation{
		Source:    "continue",
		Ref:       ref + "#" + strconv.Itoa(index),
		AgentSID:  session.SessionID,
		Title:     session.Title,
		Worktree:  session.WorkspaceDirectory,
		StartedAt: continueTimestamp(session.DateCreated),
	}
	skipped := 0
	var current *ImportedTurn
	flush := func() {
		if current == nil {
			return
		}
		current.Prompt = strings.TrimSpace(current.Prompt)
		current.Response = strings.TrimSpace(current.Response)
		if current.Prompt != "" || current.Response != "" || len(current.ToolCalls) > 0 {
			conv.Turns = append(conv.Turns, *current)
		}
		current = nil
	}
	for _, item := range session.History {
		text, ignored := continueContent(item.Message.Content)
		skipped += ignored
		files := continueFiles(item.ContextItems)
		switch strings.ToLower(item.Message.Role) {
		case "user":
			flush()
			current = &ImportedTurn{Prompt: text, FilesRead: files}
		case "assistant":
			if current == nil {
				current = &ImportedTurn{}
			}
			if text != "" {
				if current.Response != "" {
					current.Response += "\n\n"
				}
				current.Response += text
			}
			for _, call := range item.Message.ToolCalls {
				if call.Function.Name != "" {
					current.ToolCalls = append(current.ToolCalls, call.Function.Name)
				}
			}
			current.FilesRead = append(current.FilesRead, files...)
		case "tool":
			if current == nil {
				current = &ImportedTurn{}
			}
			if text != "" {
				if current.Response != "" {
					current.Response += "\n\n"
				}
				current.Response += "Tool: " + text
			}
		case "system", "thinking":
			// System prompts and the model's thinking are not the
			// conversation's text.
		default:
			skipped++
		}
	}
	flush()
	if len(conv.Turns) == 0 {
		return ImportedConversation{}, skipped, errors.New("continue session has no chat messages")
	}
	for i := range conv.Turns {
		if conv.StartedAt > 0 {
			conv.Turns[i].At = conv.StartedAt + int64(i)
		}
		conv.Turns[i].FilesRead = dedupeStrings(conv.Turns[i].FilesRead)
	}
	return conv, skipped, nil
}

// continueContent flattens a message content string or an array of parts and
// counts parts of unsupported types.
func continueContent(raw json.RawMessage) (string, int) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return "", 0
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text, 0
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err != nil {
		return "", 1
	}
	var b strings.Builder
	skipped := 0
	for _, part := range parts {
		if part.Type != "text" {
			skipped++
			continue
		}
		b.WriteString(part.Text)
	}
	return b.String(), skipped
}

// continueFiles returns the local paths of the file context items.
func continueFiles(items []continueContextItem) []string {
	var files []string
	for _, item := range items {
		if item.URI == nil || item.URI.Type != "file" {
			continue
		}
		if file := ContinueLocalPath(item.URI.Value); file != "" {
			files = append(files, file)
		}
	}
	return files
}

func continueTimestamp(raw json.RawMessage) int64 {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return 0
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		if ts := ImportTimestamp(text); ts != 0 {
			return ts
		}
		if n, err := strconv.ParseInt(text, 10, 64); err == nil && n > 0 {
			if n < 1e12 {
				return n * 1000
			}
			return n
		}
		return 0
	}
	var number float64
	if json.Unmarshal(raw, &number) == nil && number > 0 {
		// Milliseconds since the epoch; seconds are converted for old files.
		if number < 1e12 {
			return int64(number * 1000)
		}
		return int64(number)
	}
	return 0
}

func dedupeStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := values[:0]
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}
