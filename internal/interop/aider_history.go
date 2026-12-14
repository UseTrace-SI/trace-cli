package interop

import (
	"errors"
	"strconv"
	"strings"
)

// Aider keeps a chat transcript as markdown (aider/io.py): a "# aider chat
// started at <time>" header per session, each line of the user's input
// prefixed with "#### " (an empty input is "<blank>"), the model's reply as
// plain text, and Aider's own messages (startup banner, token counts,
// confirmations, applied edits) as "> " blockquotes. Input and blockquote
// lines end in a markdown line break, two spaces. A reply can hold fenced
// code, whose lines are reply text whatever they start with. Parsing is
// best effort: a line outside any turn is counted as skipped, never guessed
// into a role.

const aiderHeader = "# aider chat started at "

// AiderConversations parses an Aider chat history file (the default
// .aider.chat.history.md). ref identifies the file for deterministic IDs.
func AiderConversations(ref string, data []byte) ([]ImportedConversation, int, error) {
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	type session struct {
		startedAt int64
		turns     []ImportedTurn
	}
	var sessions []*session
	var current *session
	skipped := 0
	ensure := func() *session {
		if current == nil {
			current = &session{}
			sessions = append(sessions, current)
		}
		return current
	}
	var prompt []string
	var response strings.Builder
	hasTurn, inPrompt, inFence := false, false, false
	flush := func() {
		if hasTurn {
			turn := ImportedTurn{Prompt: strings.TrimSpace(strings.Join(prompt, "\n")), Response: strings.TrimSpace(response.String())}
			if turn.Prompt != "" || turn.Response != "" {
				ensure().turns = append(ensure().turns, turn)
			}
		}
		prompt = nil
		response.Reset()
		hasTurn, inPrompt, inFence = false, false, false
	}
	for _, line := range lines {
		if inFence {
			response.WriteString(line + "\n")
			if strings.HasPrefix(strings.TrimLeft(line, " "), "```") {
				inFence = false
			}
			continue
		}
		switch {
		case strings.HasPrefix(line, aiderHeader):
			flush()
			current = &session{startedAt: ImportTimestamp(strings.TrimPrefix(line, aiderHeader))}
			sessions = append(sessions, current)
		case line == "####" || strings.HasPrefix(line, "#### "):
			// Consecutive input lines are one multi-line input.
			if !inPrompt {
				flush()
				ensure()
				hasTurn, inPrompt = true, true
			}
			text := strings.TrimRight(strings.TrimPrefix(strings.TrimPrefix(line, "####"), " "), " ")
			if text == "<blank>" {
				text = ""
			}
			prompt = append(prompt, text)
		case line == ">" || strings.HasPrefix(line, "> "):
			// Aider's own message: neither the user's nor the model's words.
			inPrompt = false
		default:
			if inPrompt && strings.TrimSpace(line) == "" {
				continue // the blank line after an input
			}
			inPrompt = false
			if !hasTurn {
				if strings.TrimSpace(line) != "" {
					skipped++
				}
				continue
			}
			response.WriteString(line + "\n")
			if strings.HasPrefix(strings.TrimLeft(line, " "), "```") {
				inFence = true
			}
		}
	}
	flush()
	var conversations []ImportedConversation
	for i, s := range sessions {
		if len(s.turns) == 0 {
			continue
		}
		for j := range s.turns {
			if s.startedAt > 0 {
				s.turns[j].At = s.startedAt + int64(j)
			}
		}
		conversations = append(conversations, ImportedConversation{
			Source:    "aider",
			Ref:       ref + "#" + strconv.Itoa(i),
			StartedAt: s.startedAt,
			Turns:     s.turns,
		})
	}
	if len(conversations) == 0 {
		return nil, skipped, errors.New("no Aider chat messages found (expected '#### ' input lines)")
	}
	return conversations, skipped, nil
}

// AiderInputConversations parses .aider.input.history, the fallback when
// the chat history file is absent. Aider keeps it with prompt_toolkit's
// FileHistory: each input is a "# <time>" line followed by its lines, each
// prefixed with "+". It holds no responses.
func AiderInputConversations(ref string, data []byte) ([]ImportedConversation, int, error) {
	var turns []ImportedTurn
	skipped := 0
	var entry []string
	var at int64
	open := false
	flush := func() {
		if open {
			if prompt := strings.TrimSpace(strings.Join(entry, "\n")); prompt != "" {
				turns = append(turns, ImportedTurn{Prompt: prompt, At: at})
			}
		}
		entry, at, open = nil, 0, false
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "+"):
			open = true
			entry = append(entry, line[1:])
		case strings.HasPrefix(line, "# "):
			flush()
			at = ImportTimestamp(strings.TrimPrefix(line, "# "))
		case strings.TrimSpace(line) == "":
			flush()
		default:
			flush()
			skipped++
		}
	}
	flush()
	if len(turns) == 0 {
		return nil, skipped, errors.New("no Aider input history found (expected '# <time>' lines followed by '+' input lines)")
	}
	return []ImportedConversation{{Source: "aider", Ref: ref, Turns: turns}}, skipped, nil
}
