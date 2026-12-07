package interop

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Continue stores each chat as a JSON session file (by default under
// ~/.continue/sessions), with a history of message items. Versions differ in
// how message content, tool calls and context items are shaped, so the parser
// accepts the documented variants and ignores what it does not understand.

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
	Type     string          `json:"type"`
	Name     string          `json:"name"`
	Filepath string          `json:"filepath"`
	URI      json.RawMessage `json:"uri"`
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
		case "system":
			// System prompts are not part of the conversation.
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

func continueFiles(items []continueContextItem) []string {
	var files []string
	for _, item := range items {
		if item.Type != "file" {
			continue
		}
		file := item.Filepath
		if file == "" {
			file = item.Name
		}
		if file == "" && len(item.URI) > 0 {
			var uri string
			if json.Unmarshal(item.URI, &uri) != nil {
				var object struct {
					Value string `json:"value"`
				}
				_ = json.Unmarshal(item.URI, &object)
				uri = object.Value
			}
			file = uri
		}
		if file != "" {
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
