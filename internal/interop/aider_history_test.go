package interop

import (
	"os"
	"path/filepath"
	"reflect"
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

// The fixtures are written the way aider/io.py and prompt_toolkit's
// FileHistory write them: "#### " input lines, plain replies, "> " Aider
// messages, markdown line breaks, and fenced code in replies.
func TestAiderConversations(t *testing.T) {
	type turn struct{ prompt, response string }
	reply := "I will add a retry loop.\n\nclient.py\n```python\n<<<<<<< SEARCH\n# send once\n" +
		"> not a quote: inside the fence\n#### not an input either\n=======\n# send with retries\n>>>>>>> REPLACE\n```"
	tests := []struct {
		name    string
		fixture string
		input   bool
		want    [][]turn // per session
		skipped int
		wantErr string
	}{
		{
			name: "chat history", fixture: "aider/chat.md",
			want: [][]turn{
				{{"add retry to the client\nwith exponential backoff", reply}, {"now run the tests", "Run:\n\n```bash\ngo test ./...\n```"}},
				{{"/add README.md", ""}},
			},
		},
		{
			name: "partial history without header", fixture: "aider/partial.md",
			want: [][]turn{{{"only a prompt", "a partial reply"}}},
		},
		{
			name: "input history", fixture: "aider/input.history", input: true,
			want: [][]turn{{{"first prompt\nsecond line", ""}, {"second prompt", ""}}},
		},
		{
			name: "input history with a stray line", fixture: "\n# 2026-01-02 03:04:05\n+one\nstray\n", input: true,
			want: [][]turn{{{"one", ""}}}, skipped: 1,
		},
		{name: "prose before any input", fixture: "intro words\n#### hi  \n", want: [][]turn{{{"hi", ""}}}, skipped: 1},
		{name: "empty file", fixture: "", wantErr: "no Aider"},
		{name: "unrecognized prose", fixture: "plain words\n", wantErr: "no Aider"},
		{name: "only Aider messages", fixture: "> Aider v0.86.1  \n", wantErr: "no Aider"},
		{name: "lines without + are not inputs", fixture: "first prompt\nsecond prompt\n", input: true, wantErr: "no Aider"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := []byte(tt.fixture)
			if tt.fixture != "" && !strings.Contains(tt.fixture, "\n") {
				data = readFixture(t, tt.fixture)
			}
			var convs []ImportedConversation
			var skipped int
			var err error
			if tt.input {
				convs, skipped, err = AiderInputConversations("in", data)
			} else {
				convs, skipped, err = AiderConversations("chat", data)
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
			var got [][]turn
			for _, conv := range convs {
				if conv.Source != "aider" {
					t.Errorf("source = %q", conv.Source)
				}
				var turns []turn
				for _, tr := range conv.Turns {
					turns = append(turns, turn{tr.Prompt, tr.Response})
				}
				got = append(got, turns)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("turns:\n got %q\nwant %q", got, tt.want)
			}
			if skipped != tt.skipped {
				t.Errorf("skipped = %d, want %d", skipped, tt.skipped)
			}
		})
	}
}

func TestAiderTimestamps(t *testing.T) {
	convs, _, err := AiderConversations("chat", readFixture(t, "aider/chat.md"))
	if err != nil {
		t.Fatal(err)
	}
	want := ImportTimestamp("2026-01-02 03:04:05")
	if want == 0 {
		t.Fatal("test timestamp did not parse")
	}
	if convs[0].StartedAt != want || convs[0].Turns[0].At != want || convs[0].Turns[1].At != want+1 {
		t.Errorf("chat times = %d %d %d, want %d", convs[0].StartedAt, convs[0].Turns[0].At, convs[0].Turns[1].At, want)
	}
	inputs, _, err := AiderInputConversations("in", readFixture(t, "aider/input.history"))
	if err != nil {
		t.Fatal(err)
	}
	if got := inputs[0].Turns[0].At; got != ImportTimestamp("2026-01-02 03:04:05.123456") || got == 0 {
		t.Errorf("input time = %d", got)
	}
	if got := inputs[0].Turns[1].At; got != ImportTimestamp("2026-01-02 03:05:00") || got == 0 {
		t.Errorf("second input time = %d", got)
	}
}
