package interop

import (
	"errors"
	"strconv"
	"strings"
)

// Aider keeps chat transcripts as markdown: a "# aider chat started at
// <time>" header, user input lines prefixed with "> " and assistant or tool
// output prefixed with "#### ". Older files have no header, and Aider's input
// history file holds only the user's lines. Both are parsed best effort: an
// unknown line is kept as continuation text or counted as skipped, never
// guessed into another role.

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
	var turn ImportedTurn
	var prompt, response string
	hasTurn := false
	inResponse := false
	flush := func() {
		if !hasTurn {
			return
		}
		turn.Prompt = strings.TrimSpace(prompt)
		turn.Response = strings.TrimSpace(response)
		if turn.Prompt != "" || turn.Response != "" {
			ensure().turns = append(ensure().turns, turn)
		}
		turn = ImportedTurn{}
		prompt, response = "", ""
		hasTurn, inResponse = false, false
	}
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, aiderHeader):
			flush()
			current = &session{startedAt: ImportTimestamp(strings.TrimPrefix(line, aiderHeader))}
			sessions = append(sessions, current)
		case strings.HasPrefix(line, "> "):
			flush()
			ensure()
			hasTurn = true
			prompt = strings.TrimPrefix(line, "> ")
		case strings.HasPrefix(line, "#### "):
			if !hasTurn {
				if strings.TrimSpace(strings.TrimPrefix(line, "#### ")) != "" {
					skipped++
				}
				continue
			}
			block := strings.TrimPrefix(line, "#### ")
			if strings.TrimSpace(response) != "" {
				response = strings.TrimRight(response, "\n") + "\n\n" + block
			} else {
				response = block
			}
			inResponse = true
		case strings.HasPrefix(line, "#"):
			// Other markdown headings are Aider banners, not conversation.
			if strings.TrimSpace(line) != "" {
				skipped++
			}
		default:
			if !hasTurn {
				if strings.TrimSpace(line) != "" {
					skipped++
				}
				continue
			}
			if inResponse {
				response += "\n" + line
			} else {
				prompt += "\n" + line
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
		return nil, skipped, errors.New("no Aider chat messages found (expected '> ' user lines and '#### ' responses)")
	}
	return conversations, skipped, nil
}

// AiderInputConversations parses .aider.input.history, which stores one user
// input per line and no responses. It is the fallback when the chat history
// file is absent.
func AiderInputConversations(ref string, data []byte) ([]ImportedConversation, int, error) {
	var turns []ImportedTurn
	skipped := 0
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		turns = append(turns, ImportedTurn{Prompt: line})
	}
	if len(turns) == 0 {
		return nil, skipped, errors.New("no Aider input history found (expected one user input per line)")
	}
	return []ImportedConversation{{Source: "aider", Ref: ref, Turns: turns}}, skipped, nil
}
