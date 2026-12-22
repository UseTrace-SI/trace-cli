package interop

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/adapters/transcriptio"
)

type claudeRecord struct {
	Type             string `json:"type"`
	SessionID        string `json:"sessionId"`
	CWD              string `json:"cwd"`
	Timestamp        string `json:"timestamp"`
	IsMeta           bool   `json:"isMeta"`
	IsSidechain      bool   `json:"isSidechain"`
	IsCompactSummary bool   `json:"isCompactSummary"`
	Message          struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type claudeBlock struct {
	Type  string `json:"type"`
	Text  string `json:"text"`
	Name  string `json:"name"`
	Input struct {
		FilePath string `json:"file_path"`
	} `json:"input"`
}

// claudeNoise marks user records Claude Code writes itself; they are not
// something the person typed.
var claudeNoise = []string{"<local-command-", "<task-notification>", "<system-reminder>"}

// ClaudeConversation reads one Claude Code session transcript (JSONL). Tool
// names and the paths of read files are kept; tool inputs, tool results and
// thinking are not. Records of subagents, compaction summaries and lines
// longer than transcriptio.MaxLineBytes are left out; the returned count says
// how many lines could not be read.
func ClaudeConversation(sessionID string, r io.Reader) (ImportedConversation, int, error) {
	conv := ImportedConversation{Source: "claude-code", Ref: sessionID, AgentSID: sessionID}
	reader := bufio.NewReaderSize(r, 64<<10)
	skipped := 0
	var current *ImportedTurn
	flush := func() {
		if current != nil && (current.Prompt != "" || current.Response != "" || len(current.ToolCalls) > 0) {
			current.FilesRead = dedupeStrings(current.FilesRead)
			conv.Turns = append(conv.Turns, *current)
		}
		current = nil
	}
	for {
		line, tooLong, err := claudeLine(reader)
		if err != nil && !errors.Is(err, io.EOF) {
			return conv, skipped, fmt.Errorf("reading Claude Code transcript: %w", err)
		}
		atEnd := err != nil
		var rec claudeRecord
		switch {
		case tooLong:
			skipped++
		case len(strings.TrimSpace(string(line))) == 0:
		case json.Unmarshal(line, &rec) != nil:
			skipped++
		case rec.IsSidechain || rec.IsMeta || rec.IsCompactSummary:
		case rec.Type == "user" || rec.Type == "assistant":
			if rec.SessionID != "" && rec.SessionID != sessionID {
				return conv, skipped, fmt.Errorf("transcript belongs to session %q, not %q", rec.SessionID, sessionID)
			}
			if conv.Worktree == "" {
				conv.Worktree = rec.CWD
			}
			at := ImportTimestamp(rec.Timestamp)
			if conv.StartedAt == 0 {
				conv.StartedAt = at
			}
			text, blocks := claudeContent(rec.Message.Content)
			if rec.Type == "user" {
				if text == "" || claudeWroteIt(text) {
					break // a tool result, or a note from Claude Code itself
				}
				flush()
				current = &ImportedTurn{Prompt: text, At: at}
				break
			}
			if current == nil {
				current = &ImportedTurn{At: at}
			}
			if text != "" {
				if current.Response != "" {
					current.Response += "\n\n"
				}
				current.Response += text
			}
			for _, block := range blocks {
				if block.Type != "tool_use" || block.Name == "" {
					continue
				}
				current.ToolCalls = append(current.ToolCalls, block.Name)
				if block.Name == "Read" && block.Input.FilePath != "" {
					current.FilesRead = append(current.FilesRead, block.Input.FilePath)
				}
			}
		}
		if atEnd {
			break
		}
	}
	flush()
	if len(conv.Turns) == 0 {
		return conv, skipped, errors.New("the Claude Code transcript has no conversation")
	}
	return conv, skipped, nil
}

func claudeWroteIt(text string) bool {
	for _, prefix := range claudeNoise {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return false
}

// claudeLine reads one line. A line over the limit is consumed and reported,
// so one huge record does not end the import.
func claudeLine(reader *bufio.Reader) (line []byte, tooLong bool, err error) {
	for {
		part, err := reader.ReadSlice('\n')
		if len(line)+len(part) > transcriptio.MaxLineBytes {
			tooLong, line = true, nil
		}
		if !tooLong {
			line = append(line, part...)
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line, tooLong, err
		}
	}
}

// claudeContent returns the text of a message and its blocks. Content is
// either a plain string or a list of blocks.
func claudeContent(raw json.RawMessage) (string, []claudeBlock) {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return strings.TrimSpace(text), nil
	}
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return "", nil
	}
	var parts []string
	var blocks []claudeBlock
	for _, item := range items {
		var block claudeBlock
		if json.Unmarshal(item, &block) != nil {
			continue // one odd block does not hide the others
		}
		blocks = append(blocks, block)
		if block.Type == "text" && strings.TrimSpace(block.Text) != "" {
			parts = append(parts, strings.TrimSpace(block.Text))
		}
	}
	return strings.Join(parts, "\n\n"), blocks
}
