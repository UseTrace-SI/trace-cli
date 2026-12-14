package interop

import (
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestContinueConversations(t *testing.T) {
	tests := []struct {
		name         string
		fixture      string
		wantSessions int
		wantTurns    int
		wantPrompt   string
		wantResponse string
		wantTools    []string
		wantFiles    []string
		wantSkipped  int
		wantErr      string
	}{
		{
			name: "session with tools and context", fixture: "continue/session.json",
			wantSessions: 1, wantTurns: 2,
			wantPrompt:   "add retry",
			wantResponse: "Done.\n\nTool: ok",
			wantTools:    []string{"edit_existing_file"},
			wantFiles:    []string{filepath.FromSlash("/work/repo/client.go")},
			wantSkipped:  1, // the image part; thinking is not counted
		},
		{
			name: "partial session with orphan response", fixture: "continue/partial.json",
			wantSessions: 1, wantTurns: 1,
			wantResponse: "orphan answer",
		},
		{name: "session index is not a session", fixture: "continue/sessions.json", wantErr: "no Continue chat history"},
		{name: "invalid JSON", fixture: "{", wantErr: "invalid Continue session JSON"},
		{name: "no history", fixture: `{"sessionId":"x"}`, wantErr: "no history array"},
		{name: "empty file", fixture: "", wantErr: "empty Continue"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := []byte(tt.fixture)
			if strings.Contains(tt.fixture, "/") {
				data = readFixture(t, tt.fixture)
			}
			convs, skipped, err := ContinueConversations("s", data)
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
			if skipped != tt.wantSkipped {
				t.Errorf("skipped = %d, want %d", skipped, tt.wantSkipped)
			}
			var turns []ImportedTurn
			for _, conv := range convs {
				if conv.Source != "continue" {
					t.Errorf("source = %q", conv.Source)
				}
				turns = append(turns, conv.Turns...)
			}
			if len(turns) != tt.wantTurns {
				t.Fatalf("turns = %d, want %d", len(turns), tt.wantTurns)
			}
			if tt.wantPrompt != "" && turns[0].Prompt != tt.wantPrompt {
				t.Errorf("first prompt = %q, want %q", turns[0].Prompt, tt.wantPrompt)
			}
			if tt.wantResponse != "" && turns[0].Response != tt.wantResponse {
				t.Errorf("first response = %q, want %q", turns[0].Response, tt.wantResponse)
			}
			if tt.wantTools != nil && strings.Join(turns[0].ToolCalls, ",") != strings.Join(tt.wantTools, ",") {
				t.Errorf("tool calls = %v, want %v", turns[0].ToolCalls, tt.wantTools)
			}
			if tt.wantFiles != nil && runtime.GOOS != "windows" && strings.Join(turns[0].FilesRead, ",") != strings.Join(tt.wantFiles, ",") {
				t.Errorf("files read = %v, want %v", turns[0].FilesRead, tt.wantFiles)
			}
		})
	}
}

func TestContinueArrayOfSessions(t *testing.T) {
	data := []byte(`[{"sessionId":"a","history":[{"message":{"role":"user","content":"one"}}]},
		{"sessionId":"b","history":[{"message":{"role":"assistant","content":"two"}}]}]`)
	convs, _, err := ContinueConversations("s", data)
	if err != nil {
		t.Fatal(err)
	}
	if len(convs) != 2 || convs[0].AgentSID != "a" || convs[1].AgentSID != "b" {
		t.Fatalf("conversations = %+v", convs)
	}
}

func TestContinueSessionShape(t *testing.T) {
	convs, _, err := ContinueConversations("s", readFixture(t, "continue/session.json"))
	if err != nil {
		t.Fatal(err)
	}
	c := convs[0]
	if c.AgentSID != "cont-1" || c.Title != "Retry work" || c.Worktree != "file:///work/repo" || c.StartedAt != 0 {
		t.Fatalf("session = %+v", c)
	}
	if len(c.Turns) != 2 || c.Turns[1].Prompt != "now test" || c.Turns[1].Response != "Tests pass." {
		t.Fatalf("turns = %+v", c.Turns)
	}
	for _, turn := range c.Turns {
		if strings.Contains(turn.Response, "backoff fits") {
			t.Fatalf("thinking imported as reply: %q", turn.Response)
		}
	}
	dates := ContinueSessionDates(readFixture(t, "continue/sessions.json"))
	if !reflect.DeepEqual(dates, map[string]int64{"cont-1": 1767323045000, "cont-2": 1767323046000}) {
		t.Fatalf("dates = %v", dates)
	}
	c.SetStart(dates["cont-1"])
	if c.StartedAt != 1767323045000 || c.Turns[0].At != 1767323045000 || c.Turns[1].At != 1767323045001 {
		t.Fatalf("dated = %d %d %d", c.StartedAt, c.Turns[0].At, c.Turns[1].At)
	}
	c.SetStart(5) // a dated conversation keeps its date
	if c.StartedAt != 1767323045000 {
		t.Fatalf("redated to %d", c.StartedAt)
	}
	if ContinueSessionDates([]byte("{")) != nil {
		t.Fatal("dates from invalid JSON")
	}
}

func TestContinueLocalPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths")
	}
	for in, want := range map[string]string{
		"/home/u/repo":                        "/home/u/repo",
		"/home/u/repo/../repo/":               "/home/u/repo",
		"file:///home/u/my%20repo":            "/home/u/my repo",
		"file://localhost/home/u/repo":        "/home/u/repo",
		"file://server/share/repo":            "",
		"vscode-remote://ssh-remote+h/home/u": "",
		"relative/path":                       "",
		"":                                    "",
	} {
		if got := ContinueLocalPath(in); got != want {
			t.Errorf("ContinueLocalPath(%q) = %q, want %q", in, got, want)
		}
	}
}
