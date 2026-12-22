package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func runImportedCommand(t *testing.T, command *cobra.Command, args ...string) []byte {
	t.Helper()
	var output bytes.Buffer
	command.SetArgs(args)
	command.SetOut(&output)
	if err := command.Execute(); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

func attachFixtureNote(r *rewriteRepo, sha, name, ranges string) {
	r.t.Helper()
	note := strconv.Quote(name) + "\n" + ranges + "\n---\n" + fmt.Sprintf(`{"schema_version":"authorship/3.0.0","base_commit_sha":%q,
"prompts":{}, "sessions":{"s_c9883b05a2487d":{"agent_id":{"tool":"cursor","model":"claude-sonnet-4-5-20250514"}}},
"humans":{"h_31dce776f88375":{"author":"private@example.invalid"}}}`, sha)
	r.git("notes", "--ref=ai", "add", "-f", "-m", note, sha)
}

func TestImportedLineEvidenceFollowsGitLocations(t *testing.T) {
	old := fileName(`old café "menu".txt`)
	const moved = "renamed.txt"
	const text = "The AI wrote this long first sentence.\nA human wrote this second sentence.\nThese owners disagree about the third line.\nOnly the newer note covers this last line.\n"
	r := newRewriteRepo(t, map[string]string{old: text})
	source := r.git("rev-parse", "HEAD")
	attachFixtureNote(r, source, old, "  s_c9883b05a2487d::t_9f8e7d6c5b4a32 1,3\n  s_c9883b05a2487d::t_a1b2c3d4e5f678 1\n  h_31dce776f88375 2-3")
	r.git("mv", "--", old, moved)
	r.git("commit", "-qm", "rename the document")
	renamed := r.git("rev-parse", "HEAD")
	attachFixtureNote(r, renamed, moved, "  s_c9883b05a2487d::t_9f8e7d6c5b4a32 2,4\n  h_31dce776f88375 2")
	jsonOutput := true
	runImportedCommand(t, importCommand(&r.root, &jsonOutput), "--from=git-ai")
	why := func(args ...string) whyResult {
		t.Helper()
		data := runImportedCommand(t, whyCommand(&r.root, &jsonOutput), args...)
		var result []whyResult
		if err := json.Unmarshal(data, &result); err != nil || len(result) != 1 {
			t.Fatalf("why output: %s, %v", data, err)
		}
		return result[0]
	}
	if got := why(moved + ":1"); got.Imported != nil || got.Agent != "baseline" {
		t.Fatalf("default lookup: %+v", got)
	}
	for _, args := range [][]string{{"--with-imported", moved + ":1"}, {"--with-imported", "--rev", renamed, moved + ":1"}} {
		got := why(args...)
		hint := got.Imported
		if hint == nil || hint.Commit != source || hint.Path != old || hint.Line != 1 || hint.Source != "git-ai" ||
			hint.Contributor != "ai" || hint.Tool != "cursor" || hint.Model != "claude-sonnet-4-5-20250514" || got.Step != 0 || got.Agent != "baseline" {
			t.Fatalf("lookup %v: %+v, hint %+v", args, got, hint)
		}
	}
	if got := why("--with-imported", "--rev", renamed, moved+":4"); got.Imported == nil || got.Imported.Commit != renamed || got.Imported.Path != moved {
		t.Fatalf("selected revision note: %+v", got)
	}
	lineTwo := why("--with-imported", moved+":2").Imported
	if lineTwo == nil || lineTwo.Contributor != "human" || lineTwo.Tool != "" || why("--with-imported", moved+":3").Imported != nil {
		t.Fatalf("human or ambiguous hint was mishandled: %+v", lineTwo)
	}
	if got := why("--with-imported", "--rev", renamed, moved+":2"); got.Imported != nil {
		t.Fatalf("conflicting note at selected revision fell back to a prior claim: %+v", got)
	}
	plain := false
	stdout := runImportedCommand(t, whyCommand(&r.root, &plain), "--with-imported", moved+":1")
	if !bytes.Contains(stdout, []byte("Imported Git AI note: ai · cursor · claude-sonnet-4-5-20250514")) {
		t.Fatalf("missing imported source label: %s", stdout)
	}
	r.write(moved, strings.Replace(text, "The AI wrote this long first sentence.", "This replacement exists only in the working tree.", 1))
	data := runImportedCommand(t, blameCommand(&r.root, &jsonOutput), "--with-imported", moved)
	var blame blameReport
	if err := json.Unmarshal(data, &blame); err != nil || len(blame.Lines) != 4 || blame.Lines[0].Imported != nil ||
		blame.Lines[1].Imported == nil || blame.Lines[1].Imported.Contributor != "human" || blame.Lines[2].Imported != nil ||
		bytes.Contains(data, []byte("private@example.invalid")) {
		t.Fatalf("working-tree blame: %s, %v", data, err)
	}
	r.write(moved, text)
	r.agentTurn("record own attribution", map[string]string{moved: text + "Trace recorded this final line.\n"})
	r.git("commit", "-qam", "recorded addition")
	native := r.git("rev-parse", "HEAD")
	attachFixtureNote(r, native, moved, "  h_31dce776f88375 5")
	runImportedCommand(t, importCommand(&r.root, &jsonOutput), "--from=git-ai")
	if got := why("--with-imported", "--rev", native, moved+":5"); got.Agent != "codex" || got.Step < 1 || got.Imported != nil {
		t.Fatalf("note displaced Trace attribution: %+v", got)
	}
}

func TestImportedEvidenceChecksHistoricalPolicyForSamePath(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{".traceignore": "private.txt\n", "private.txt": "Historical line excluded by its commit.\n"})
	source := r.git("rev-parse", "HEAD")
	r.git("rm", "-q", ".traceignore")
	r.git("commit", "-qm", "remove historical policy")
	attachFixtureNote(r, source, "private.txt", "  s_c9883b05a2487d::t_9f8e7d6c5b4a32 1")
	jsonOutput := true
	runImportedCommand(t, importCommand(&r.root, &jsonOutput), "--from=git-ai")
	got := runImportedCommand(t, whyCommand(&r.root, &jsonOutput), "--with-imported", "private.txt:1")
	if bytes.Contains(got, []byte(`"imported"`)) {
		t.Fatalf("historical exclusion was bypassed: %s", got)
	}
}

// Git for Windows defaults to core.autocrlf=true, so a checkout has CRLF line
// endings while the committed blob has LF. A note must still explain the
// working file's lines.
func TestImportedLineEvidenceSurvivesCRLFCheckout(t *testing.T) {
	const name = "doc.txt"
	r := newRewriteRepo(t, map[string]string{name: "The AI wrote this long first sentence.\nA human wrote this second sentence.\n"})
	sha := r.git("rev-parse", "HEAD")
	attachFixtureNote(r, sha, name, "  s_c9883b05a2487d::t_9f8e7d6c5b4a32 1\n  h_31dce776f88375 2")
	r.git("config", "core.autocrlf", "true")
	if err := os.Remove(filepath.Join(r.root, name)); err != nil {
		t.Fatal(err)
	}
	r.git("checkout", "--", name)
	if data, err := os.ReadFile(filepath.Join(r.root, name)); err != nil || !bytes.Contains(data, []byte("\r\n")) {
		t.Fatalf("checkout did not convert line endings: %q, %v", data, err)
	}
	jsonOutput := true
	runImportedCommand(t, importCommand(&r.root, &jsonOutput), "--from=git-ai")
	for line, want := range map[string]string{"1": "ai", "2": "human"} {
		data := runImportedCommand(t, whyCommand(&r.root, &jsonOutput), "--with-imported", name+":"+line)
		var result []whyResult
		if err := json.Unmarshal(data, &result); err != nil || len(result) != 1 {
			t.Fatalf("why output: %s, %v", data, err)
		}
		if got := result[0].Imported; got == nil || got.Contributor != want || got.Commit != sha {
			t.Fatalf("line %s in a CRLF checkout: %+v", line, got)
		}
	}
}
