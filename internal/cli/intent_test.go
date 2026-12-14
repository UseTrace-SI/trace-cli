package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/historysearch"
)

// A turn's one-line intent appears in log, blame, why and search; the text
// views show it in place of a prompt cut mid-word.
func TestTurnIntentAcrossViews(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{"a.txt": "base\n"})
	prompt := "Teach the parser to accept tabs at the end of a line. It currently drops them, " +
		"which breaks the Makefile fixtures.\n\nDetails follow."
	r.agentTurn(prompt, map[string]string{"a.txt": "base\nparsed\n"})
	const want = "Teach the parser to accept tabs at the end of a line."

	jsonOut := true
	out, err := runTestCommand(t, logCommand(&r.root, &jsonOut))
	var log []logRow
	// Oldest first: the baseline (no prompt, no intent), then the turn.
	if err != nil || json.Unmarshal([]byte(out), &log) != nil || len(log) != 2 || log[0].Intent != "" || log[1].Intent != want {
		t.Fatalf("log --json: %v %+v\n%s", err, log, out)
	}
	jsonOut = false
	if out, err = runTestCommand(t, logCommand(&r.root, &jsonOut)); err != nil || !strings.Contains(out, "\t"+want+"\n") {
		t.Fatalf("log: %v\n%s", err, out)
	}

	jsonOut = true
	out, err = runTestCommand(t, blameCommand(&r.root, &jsonOut), "a.txt")
	var blame struct {
		Lines []blameLine `json:"lines"`
	}
	if err != nil || json.Unmarshal([]byte(out), &blame) != nil || len(blame.Lines) != 2 ||
		blame.Lines[1].Intent != want || blame.Lines[0].Intent != "" {
		t.Fatalf("blame --json: %v\n%s", err, out)
	}
	out, err = runTestCommand(t, whyCommand(&r.root, &jsonOut), "a.txt:2")
	if err != nil || !strings.Contains(out, `"intent":"`+want+`"`) || !strings.Contains(out, `"prompt":"Teach the parser`) {
		t.Fatalf("why --json: %v\n%s", err, out)
	}

	// A prompt cut short for the search result still yields the whole intent.
	hits, err := historysearch.Search(r.e.DB.DB, historysearch.Options{Query: "parser", Limit: 5, PromptLimit: 10})
	if err != nil || len(hits) != 1 || hits[0].Prompt != "Teach the " || hits[0].Intent != want {
		t.Fatalf("search: %v %+v", err, hits)
	}
}
