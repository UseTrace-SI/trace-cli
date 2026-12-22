package claudecode

import (
	"bufio"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/adapters/transcriptio"
	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
)

// TranscriptContext is the context Claude has written since a turn began.
// Only assistant content is collected; user prompts are captured by the hook.
type TranscriptContext struct {
	// Prompt is the first request in this part of the transcript, PromptAt
	// when it was sent.
	Prompt    string
	PromptAt  int64
	Reasoning string
	ToolCalls string
	FilesRead string
	// Calls are the tool calls that could change files. An edit that failed
	// is left out; a command that failed is not.
	Calls            []Call
	TokensIn         int64
	TokensOut        int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	// Model is the last model named by an assistant record of the turn.
	Model string
	// Finished is set when the last reply was the final one, Running when a
	// tool call had not returned. LastAt is when the last record was written.
	Finished, Running bool
	LastAt            int64
}

// Call is one tool call with the time it ran. Path is empty for a command.
type Call struct {
	Path     string
	From, To int64
}

type transcriptContentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ID        string          `json:"id"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
}

type transcriptRecord struct {
	Type      string `json:"type"`
	UUID      string `json:"uuid"`
	Timestamp string `json:"timestamp"`
	IsMeta    bool   `json:"isMeta"`
	// A compaction summary is stored as a user record.
	IsCompactSummary bool `json:"isCompactSummary"`
	Message          struct {
		ID         string          `json:"id"`
		Model      string          `json:"model"`
		Content    json.RawMessage `json:"content"`
		StopReason string          `json:"stop_reason"`
		Usage      struct {
			InputTokens              int64 `json:"input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

type transcriptToolCall struct {
	Name string `json:"name"`
	Path string `json:"path,omitempty"`
}

// interruptedMark is what Claude Code writes when the user cancels a turn.
const interruptedMark = "[Request interrupted by user"

// userRecord splits a user record into what was asked and the results of
// earlier tool calls. Text Claude Code adds by itself is not a request.
func userRecord(record transcriptRecord) (prompt string, results []transcriptContentBlock, cancelled bool) {
	var text string
	var blocks []transcriptContentBlock
	if json.Unmarshal(record.Message.Content, &text) != nil {
		_ = json.Unmarshal(record.Message.Content, &blocks)
	}
	for _, block := range blocks {
		switch block.Type {
		case "text":
			text = strings.TrimSpace(text + "\n" + block.Text)
		case "tool_result":
			results = append(results, block)
		}
	}
	if strings.HasPrefix(text, interruptedMark) {
		return "", results, true
	}
	if record.IsMeta || record.IsCompactSummary {
		return "", results, false
	}
	return text, results, false
}

func recordEntryID(rec transcriptRecord, line []byte) string {
	if rec.UUID != "" {
		return "uuid:" + rec.UUID
	}
	if rec.Message.ID != "" {
		return "msg:" + rec.Message.ID
	}
	sum := sha256.Sum256(line)
	return "sha:" + hex.EncodeToString(sum[:8])
}

// ReadTranscript reads complete JSONL records starting at offset. It returns
// the next complete-record offset so a partially written line is retried.
func ReadTranscript(path string, offset int64, root string) (TranscriptContext, int64, error) {
	ctx, next, _, err := ReadTranscriptCursor(path, offset, 0, "", root)
	return ctx, next, err
}

// ReadTranscriptCursor reads complete JSONL records starting at offset, up to
// the request that begins the next turn: one made after until, the end of this
// turn in Unix milliseconds or 0 if it is not known, or after a final reply.
// state is what the call before returned: the last entry it read, which
// prevents double-counting if the transcript was truncated or compacted
// (offset > file size), and the last reply whose tokens it counted.
func ReadTranscriptCursor(path string, offset, until int64, state, root string) (TranscriptContext, int64, string, error) {
	lastEntryID, counted, _ := strings.Cut(state, " ")
	result, next, lastEntryID, counted, err := readTranscript(path, offset, until, lastEntryID, counted, root)
	if counted != "" {
		lastEntryID += " " + counted
	}
	return result, next, lastEntryID, err
}

func readTranscript(path string, offset, until int64, lastEntryID, counted, root string) (TranscriptContext, int64, string, string, error) {
	var result TranscriptContext
	if path == "" || filepath.Ext(path) != ".jsonl" {
		return result, offset, lastEntryID, counted, nil
	}
	f, info, err := transcriptio.OpenRegularNoFollow(path)
	if os.IsNotExist(err) {
		return result, offset, lastEntryID, counted, nil
	}
	if err != nil {
		return result, offset, lastEntryID, counted, fmt.Errorf("opening Claude transcript: %w", err)
	}
	defer f.Close()

	shrank := offset > info.Size()
	if offset < 0 || shrank {
		offset = 0
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return result, offset, lastEntryID, counted, fmt.Errorf("seeking Claude transcript: %w", err)
	}

	type parsedLine struct {
		rec     transcriptRecord
		entryID string
		offset  int64
	}
	reader := bufio.NewReader(f)
	var lines []parsedLine
	nextOffset := offset
	for {
		line, err := transcriptio.ReadBoundedLine(reader, transcriptio.MaxLineBytes)
		if err == io.EOF { // Incomplete records are not consumed.
			break
		}
		if err != nil {
			return result, nextOffset, lastEntryID, counted, fmt.Errorf("reading Claude transcript: %w", err)
		}
		start := nextOffset
		nextOffset += int64(len(line))
		var rec transcriptRecord
		if json.Unmarshal(line, &rec) != nil {
			continue
		}
		lines = append(lines, parsedLine{rec: rec, entryID: recordEntryID(rec, line), offset: start})
	}

	startIdx := 0
	if shrank {
		// The file shrank (compaction or rewrite). Never replay prior turns:
		// resume strictly after lastEntryID when present; otherwise resume
		// strictly after the latest user entry (or consume nothing if absent).
		matched := -1
		if lastEntryID != "" {
			for i := len(lines) - 1; i >= 0; i-- {
				if lines[i].entryID == lastEntryID {
					matched = i
					break
				}
			}
		}
		if matched >= 0 {
			startIdx = matched + 1
		} else {
			lastUser := -1
			for i := len(lines) - 1; i >= 0; i-- {
				if lines[i].rec.Type == "user" {
					lastUser = i
					break
				}
			}
			if lastUser >= 0 {
				startIdx = lastUser + 1
			} else {
				startIdx = len(lines)
			}
		}
	}

	var notes []string
	var calls []transcriptToolCall
	readFiles := map[string]bool{}
	var tokensIn, tokensOut, cacheRead, cacheWrite int64
	r := redact.Redactor{}
	newEntryID := lastEntryID
	running := map[string]Call{} // by tool use ID
	replied, cancelled := false, false
	for _, item := range lines[startIdx:] {
		record := item.rec
		at := int64(0)
		if written, err := time.Parse(time.RFC3339, record.Timestamp); err == nil {
			at = written.UnixMilli()
		}
		if record.Type == "user" {
			prompt, results, mark := userRecord(record)
			if prompt != "" && (replied || result.Prompt != "") && (result.Finished || cancelled || until > 0 && at > until) {
				nextOffset = item.offset // the next turn
				break
			}
			newEntryID = item.entryID
			if result.Prompt == "" && prompt != "" {
				result.Prompt, result.PromptAt = r.Text(prompt), at
			}
			if cancelled = cancelled || mark; mark || len(results) > 0 {
				result.LastAt = at
			}
			for _, block := range results {
				call, ok := running[block.ToolUseID]
				if !ok {
					continue
				}
				delete(running, block.ToolUseID)
				if call.To = at; at > 0 && !(block.IsError && call.Path != "") {
					result.Calls = append(result.Calls, call)
				}
			}
			continue
		}
		newEntryID = item.entryID
		if record.Type != "assistant" {
			continue
		}
		// The rest of the last reply can be written after its turn was read.
		if id := record.Message.ID; replied || id == "" || id != counted {
			replied, cancelled = true, false
			result.Finished, result.LastAt = record.Message.StopReason == "end_turn", at
		}
		if model := event.CleanModel(record.Message.Model); model != "" {
			result.Model = model
		}
		// Each part of a reply is a record of its own, and all of them repeat
		// the tokens of the whole reply.
		if id := record.Message.ID; id == "" || id != counted {
			counted = id
			tokensIn += max(0, record.Message.Usage.InputTokens)
			tokensOut += max(0, record.Message.Usage.OutputTokens)
			cacheRead += max(0, record.Message.Usage.CacheReadInputTokens)
			cacheWrite += max(0, record.Message.Usage.CacheCreationInputTokens)
		}
		var blocks []transcriptContentBlock
		_ = json.Unmarshal(record.Message.Content, &blocks)
		for _, block := range blocks {
			switch block.Type {
			case "thinking":
				if block.Thinking != "" {
					notes = append(notes, r.Text(block.Thinking))
				}
			case "text":
				if block.Text != "" {
					notes = append(notes, "Assistant response: "+r.Text(block.Text))
				}
			case "tool_use":
				var pathInput struct {
					FilePath     string `json:"file_path"`
					NotebookPath string `json:"notebook_path"`
				}
				_ = json.Unmarshal(block.Input, &pathInput)
				if pathInput.FilePath == "" {
					pathInput.FilePath = pathInput.NotebookPath
				}
				if manifest.SecretPath(pathInput.FilePath) {
					continue
				}
				call := transcriptToolCall{Name: r.Text(block.Name)}
				if pathInput.FilePath != "" {
					rel, err := repo.RelativePath(root, pathInput.FilePath)
					if err == nil && !manifest.Excluded(rel) {
						call.Path = rel
					}
				}
				calls = append(calls, call)
				if at > 0 && block.ID != "" && (isEdit(block.Name) && call.Path != "" || isCommand(block.Name)) {
					running[block.ID] = Call{Path: call.Path, From: at}
				}
				if block.Name == "Read" {
					if call.Path != "" {
						readFiles[call.Path] = true
					}
				}
			}
		}
	}
	result.Running = len(running) > 0 && !cancelled
	// A call without a result was cut off by the end of the turn.
	for _, call := range running {
		call.To = math.MaxInt64
		result.Calls = append(result.Calls, call)
	}
	slices.SortFunc(result.Calls, func(a, b Call) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To), cmp.Compare(a.Path, b.Path))
	})
	if len(lines) > 0 && newEntryID == lastEntryID && shrank {
		newEntryID = lines[len(lines)-1].entryID
	}
	result.Reasoning = strings.Join(notes, "\n\n")
	result.TokensIn = tokensIn
	result.TokensOut = tokensOut
	result.CacheReadTokens = cacheRead
	result.CacheWriteTokens = cacheWrite
	if len(calls) > 0 {
		b, err := json.Marshal(calls)
		if err != nil {
			return result, nextOffset, newEntryID, counted, fmt.Errorf("encoding Claude tool calls: %w", err)
		}
		result.ToolCalls = string(b)
	}
	if len(readFiles) > 0 {
		paths := make([]string, 0, len(readFiles))
		for path := range readFiles {
			paths = append(paths, path)
		}
		sort.Strings(paths)
		b, err := json.Marshal(paths)
		if err != nil {
			return result, nextOffset, newEntryID, counted, fmt.Errorf("encoding Claude read paths: %w", err)
		}
		result.FilesRead = string(b)
	}
	return result, nextOffset, newEntryID, counted, nil
}
