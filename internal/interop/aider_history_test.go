package interop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestAiderConversations(t *testing.T) {
	tests := []struct {
		name         string
		fixture      string
		input        bool
		wantSessions int
		wantTurns    int
		wantPrompt   string
		wantResponse string
		wantErr      string
	}{
		{
			name: "chat history with two turns", fixture: "aider/chat.md",
			wantSessions: 1, wantTurns: 2,
			wantPrompt:   "add retry to the client\nmulti-line detail",
			wantResponse: "I will add a retry loop.\n\nTokens: 100 sent, 20 received",
		},
		{
			name: "partial history without header", fixture: "aider/partial.md",
			wantSessions: 1, wantTurns: 1,
			wantPrompt:   "only a prompt\nsome continuation",
			wantResponse: "a late response",
		},
		{
			name: "input history has prompts only", fixture: "aider/input.history", input: true,
			wantSessions: 1, wantTurns: 2, wantPrompt: "first prompt",
		},
		{name: "empty file", fixture: "", wantErr: "no Aider"},
		{name: "unrecognized prose", fixture: "plain words\n", wantErr: "no Aider"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := []byte(tt.fixture)
			if tt.fixture != "" && !strings.Contains(tt.fixture, "\n") {
				data = readFixture(t, tt.fixture)
			}
			var convs []ImportedConversation
			var err error
			if tt.input {
				convs, _, err = AiderInputConversations("in", data)
			} else {
				convs, _, err = AiderConversations("chat", data)
			}
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(convs) != tt.wantSessions {
				t.Fatalf("sessions = %d, want %d", len(convs), tt.wantSessions)
			}
			var turns []ImportedTurn
			for _, conv := range convs {
				if conv.Source != "aider" {
					t.Errorf("source = %q", conv.Source)
				}
				turns = append(turns, conv.Turns...)
			}
			if len(turns) != tt.wantTurns {
				t.Fatalf("turns = %d, want %d", len(turns), tt.wantTurns)
			}
			if turns[0].Prompt != tt.wantPrompt {
				t.Errorf("first prompt = %q, want %q", turns[0].Prompt, tt.wantPrompt)
			}
			if tt.wantResponse != "" && turns[0].Response != tt.wantResponse {
				t.Errorf("first response = %q, want %q", turns[0].Response, tt.wantResponse)
			}
		})
	}
}

func TestAiderHeaderTimestamp(t *testing.T) {
	data := []byte("# aider chat started at 2026-01-02 03:04:05\n\n> hi\n\n#### hello\n")
	convs, _, err := AiderConversations("chat", data)
	if err != nil {
		t.Fatal(err)
	}
	want := ImportTimestamp("2026-01-02 03:04:05")
	if want == 0 {
		t.Fatal("test timestamp did not parse")
	}
	if convs[0].StartedAt != want {
		t.Errorf("started at = %d, want %d", convs[0].StartedAt, want)
	}
	if convs[0].Turns[0].At != want {
		t.Errorf("turn at = %d, want %d", convs[0].Turns[0].At, want)
	}
}
