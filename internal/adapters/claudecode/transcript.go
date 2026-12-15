package claudecode

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/adapters/transcriptio"
	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
)

// TranscriptContext is the context Claude has written since a turn began.
// Only assistant content is collected; user prompts are captured by the hook.
type TranscriptContext struct {
	Reasoning        string
	ToolCalls        string
	FilesRead        string
	TokensIn         int64
	TokensOut        int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	// Model is the last model named by an assistant record of the turn.
	Model string
}

type transcriptContentBlock struct {
	Type     string          `json:"type"`
	Text     string          `json:"text"`
	Thinking string          `json:"thinking"`
	Name     string          `json:"name"`
	Input    json.RawMessage `json:"input"`
}

type transcriptRecord struct {
	Type    string `json:"type"`
	UUID    string `json:"uuid"`
	Message struct {
		ID      string          `json:"id"`
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
		Usage   struct {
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
	ctx, next, _, err := ReadTranscriptCursor(path, offset, "", root)
	return ctx, next, err
}

// ReadTranscriptCursor reads complete JSONL records starting at offset, using
// lastEntryID to prevent double-counting if the transcript was truncated or
// compacted (offset > file size).
func ReadTranscriptCursor(path string, offset int64, lastEntryID, root string) (TranscriptContext, int64, string, error) {
	var result TranscriptContext
	if path == "" || filepath.Ext(path) != ".jsonl" {
		return result, offset, lastEntryID, nil
	}
	f, info, err := transcriptio.OpenRegularNoFollow(path)
	if os.IsNotExist(err) {
		return result, offset, lastEntryID, nil
	}
	if err != nil {
		return result, offset, lastEntryID, fmt.Errorf("opening Claude transcript: %w", err)
	}
	defer f.Close()

	shrank := offset > info.Size()
	if offset < 0 || shrank {
		offset = 0
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return result, offset, lastEntryID, fmt.Errorf("seeking Claude transcript: %w", err)
	}

	type parsedLine struct {
		rec     transcriptRecord
		entryID string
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
			return result, nextOffset, lastEntryID, fmt.Errorf("reading Claude transcript: %w", err)
		}
		nextOffset += int64(len(line))
		var rec transcriptRecord
		if json.Unmarshal(line, &rec) != nil {
			continue
		}
		lines = append(lines, parsedLine{rec: rec, entryID: recordEntryID(rec, line)})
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
	for _, item := range lines[startIdx:] {
		newEntryID = item.entryID
		record := item.rec
		if record.Type != "assistant" {
			continue
		}
		if model := event.CleanModel(record.Message.Model); model != "" {
			result.Model = model
		}
		tokensIn += max(0, record.Message.Usage.InputTokens)
		tokensOut += max(0, record.Message.Usage.OutputTokens)
		cacheRead += max(0, record.Message.Usage.CacheReadInputTokens)
		cacheWrite += max(0, record.Message.Usage.CacheCreationInputTokens)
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
					FilePath string `json:"file_path"`
				}
				_ = json.Unmarshal(block.Input, &pathInput)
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
				if block.Name == "Read" {
					if call.Path != "" {
						readFiles[call.Path] = true
					}
				}
			}
		}
	}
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
			return result, nextOffset, newEntryID, fmt.Errorf("encoding Claude tool calls: %w", err)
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
			return result, nextOffset, newEntryID, fmt.Errorf("encoding Claude read paths: %w", err)
		}
		result.FilesRead = string(b)
	}
	return result, nextOffset, newEntryID, nil
}
