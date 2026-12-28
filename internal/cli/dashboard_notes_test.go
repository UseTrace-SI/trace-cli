package cli

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
)

// The two installs share only commits, the project's public key (when
// listed) and the Trace notes explicitly fetched by the second install.
func dashboardReviewClone(t *testing.T, listed bool) (*rewriteRepo, string, string) {
	t.Helper()
	a := newRewriteRepo(t, map[string]string{
		"limits.txt": "retries 2\ntimeout 15\nunchanged\n",
		"other.txt":  "no note\n",
	})
	jsonOut := false
	key, err := runTestCommand(t, keysCommand(&jsonOut), "export")
	if err != nil {
		t.Fatal(err)
	}
	if listed {
		a.write(".trace-keys", key)
		a.git("add", ".trace-keys")
		a.git("commit", "-qm", "list author")
	}
	a.agentTurnBy("claude-code", "private prompt canary", map[string]string{
		"limits.txt": "retries 8\ntimeout 15\nunchanged\n",
	})
	a.write("limits.txt", "retries 8\ntimeout 45\nunchanged\n")
	a.watch("limits.txt")
	a.git("commit", "-qam", "mixed change")
	a.hookErrors()
	sha := a.git("rev-parse", "HEAD")
	turn := a.lastTurn()
	if _, err := runTestCommand(t, notesCommand(&a.root, &jsonOut), "write"); err != nil {
		t.Fatal(err)
	}
	r := &rewriteRepo{t: t, root: filepath.Join(t.TempDir(), "reviewer")}
	a.git("clone", "-q", "--no-local", a.root, r.root)
	r.git("fetch", "-q", "origin", gitx.NotesRef+":"+gitx.NotesRef)
	t.Setenv("TRACE_HOME", t.TempDir())
	// This must not control the signature displayed in review.
	if listed {
		r.write(".trace-keys", "# local copy is empty\n")
	} else {
		r.write(".trace-keys", key)
	}
	return r, sha, turn
}

func reviewDashboard(r *rewriteRepo) (http.Handler, func(string, int) string) {
	r.t.Helper()
	h, closeStore, err := (dashboardStart{}).open(r.t.Context(), r.root, 8787, testDashboardToken)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() {
		if err := closeStore(); err != nil {
			r.t.Error(err)
		}
		if _, err := os.Lstat(filepath.Join(r.root, ".trace")); !os.IsNotExist(err) {
			r.t.Errorf("review created local history or could not check it: %v", err)
		}
	})
	return h, dashboardGet(r.t, h)
}

func TestDashboardReviewClone(t *testing.T) {
	r, sha, turn := dashboardReviewClone(t, true)
	r.write("limits.txt", "uncommitted work must not appear\n")
	const path = "/api/lines?path=limits.txt"
	h, get := reviewDashboard(r)
	if !strings.Contains(get("/", 200), "<body data-notes>") {
		t.Fatal("clone opened the local dashboard")
	}
	for _, target := range []string{"/api/log", "/api/brief", "/api/stats", "/api/line-preview", "/api/lines?path=other.txt"} {
		get(target, 404)
	}
	get("/api/lines?path=LIMITS.txt", 404)
	get("/api/lines?path=.%2Flimits.txt", 404)
	get("/api/lines?path="+strings.Repeat("z", 4097), 404)
	if dashboardRequest(h, "GET", path, "127.0.0.1:8787", nil).Code != 403 ||
		dashboardRequest(h, "POST", path, "127.0.0.1:8787", validDashboardCookie()).Code != 405 {
		t.Fatal("review did not enforce the same launch and read-only rules")
	}
	meta := dashboardDecode[dashboardReview](t, get("/api/line-files", 200))
	if meta.Commit != sha || meta.TrustCommit != sha || meta.TrustProblems != 0 || meta.Skipped != 0 ||
		!slices.Equal(meta.Files, []string{"limits.txt"}) {
		t.Fatalf("review = %+v", meta)
	}
	data := get(path, 200)
	file := dashboardDecode[dashboardSource](t, data)
	if file.Version != "" || len(file.Edits) != 0 || len(file.Lines) != 3 ||
		strings.Contains(data, "private prompt") || strings.Contains(data, "uncommitted") || strings.Contains(data, "trace://") {
		t.Fatalf("unexpected review data: %s", data)
	}
	ai, human, unknown := file.Lines[0], file.Lines[1], file.Lines[2]
	if ai.Step != 0 || ai.Text != "retries 8" || ai.Kind != "note" || ai.Commit != sha || ai.Agent != "claude-code" ||
		ai.Note == nil || ai.Note.Turn != turn || ai.Note.Contributor != "ai" || ai.Note.Signature != "valid" || ai.Note.Signer == "" ||
		human.Kind != "note" || human.Note == nil || human.Note.Contributor != "human" || human.Note.Turn != "" ||
		human.Note.Signature != "valid" || unknown.Note != nil || unknown.Kind != "unknown" {
		t.Fatalf("claim vs local evidence: %s", data)
	}
	get(path+"&line=4", 416)
	get(path+"&line=-1", 400)
	r.git("commit", "-qm", "new version after opening review", "--", "limits.txt")
	r.git("notes", "--ref=trace", "remove", sha)
	if got := get(path, 200); got != data {
		t.Fatalf("the review moved during inspection: %s", got)
	}
	r.write(".traceignore", "limits.txt\n")
	get(path, 404)
	if files := dashboardDecode[dashboardReview](t, get("/api/line-files", 200)).Files; len(files) != 0 {
		t.Fatalf("ignored paths still visible: %v", files)
	}
}

func TestDashboardReviewTrust(t *testing.T) {
	r, sha, _ := dashboardReviewClone(t, false)
	raw, ok, err := gitx.ReadNote(r.root, sha)
	if err != nil || !ok {
		t.Fatalf("reading fixture: %v", err)
	}
	check := func(status string) {
		t.Helper()
		_, get := reviewDashboard(r)
		line := dashboardDecode[dashboardSource](t, get("/api/lines?path=limits.txt", 200)).Lines[0]
		if line.Kind != "note" || line.Confidence != attribution.Uncertain || line.Note == nil || line.Note.Signature != status || line.Request != "" || line.Step != 0 {
			t.Fatalf("expected %s claim only: %+v", status, line)
		}
	}
	check("unknown-key")
	note := dashboardDecode[map[string]any](t, string(raw))
	meta := note["metadata"].(map[string]any)["dev.usetrace"].(map[string]any)
	delete(meta, "signature")
	unlisted, err := json.Marshal(note)
	if err != nil {
		t.Fatal(err)
	}
	if err := gitx.WriteNote(r.root, sha, unlisted, true); err != nil {
		t.Fatal(err)
	}
	check("unsigned")
	if err := gitx.WriteNote(r.root, sha, []byte(strings.Replace(string(raw), "claude-code", "other-agent", 1)), true); err != nil {
		t.Fatal(err)
	}
	_, get := reviewDashboard(r)
	m := dashboardDecode[dashboardReview](t, get("/api/line-files", 200))
	if m.Skipped != 1 || len(m.Files) != 0 {
		t.Fatalf("invalid note was not skipped: %+v", m)
	}
	get("/api/lines?path=limits.txt", 404)
}

func TestDashboardReviewNeedsNotesOrHistory(t *testing.T) {
	a := newRewriteRepo(t, map[string]string{"f": "base\n"})
	if _, closeStore, err := (dashboardStart{}).open(t.Context(), a.root, 8787, testDashboardToken); err != nil {
		t.Fatal(err)
	} else if err := closeStore(); err != nil {
		t.Fatal(err)
	}
	reader := filepath.Join(t.TempDir(), "reviewer")
	a.git("clone", "-q", a.root, reader)
	if _, closeStore, err := (dashboardStart{}).open(t.Context(), reader, 8787, testDashboardToken); err == nil {
		closeStore()
		t.Fatal("expected an explanation for an empty clone")
	} else if !strings.Contains(err.Error(), "fetch") {
		t.Fatalf("error missing setup advice: %v", err)
	}
}

func TestDashboardReviewFromInitializedCheckout(t *testing.T) {
	r, sha, _ := dashboardReviewClone(t, true)
	r.initTrace()
	r.agentTurn("personal request", map[string]string{"limits.txt": "personal draft\n"})
	start := dashboardStart{review: true, path: "limits.txt", line: 2}
	h, closeStore, err := start.open(t.Context(), r.root, 8787, testDashboardToken)
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore()
	get := dashboardGet(t, h)
	get("/api/brief", 404)
	if page := get("/", 200); !strings.Contains(page, `<body data-notes data-line="2">`) || strings.Contains(page, "limits.txt") {
		t.Fatal("unexpected shared landing page")
	}
	data := get("/api/lines?start=1", 200)
	if strings.Contains(data, "personal") {
		t.Fatal("shared view contains personal recording")
	}
	f := dashboardDecode[dashboardSource](t, data)
	if len(f.Lines) != 3 || f.Lines[1].Commit != sha || f.Lines[1].Note == nil || f.Lines[1].Note.Signature != "valid" {
		t.Fatalf("expected a committed, verified line: %+v", f)
	}
	get("/api/lines?start=1&path=other.txt", 400)
	r.write(".traceignore", "limits.txt\n")
	get("/api/lines?start=1", 404)
}

func TestDashboardReviewPickerUsesCommit(t *testing.T) {
	r, _, _ := dashboardReviewClone(t, true)
	r.git("mv", "limits.txt", "moved.txt")
	r.git("commit", "-qm", "rename outside the recorder")
	r.write("limits.txt", "this draft does not belong to the note\n")
	_, get := reviewDashboard(r)
	if m := dashboardDecode[dashboardReview](t, get("/api/line-files", 200)); len(m.Files) != 0 || m.Files == nil {
		t.Fatalf("expected an empty picker for a missing path: %+v", m)
	}
	get("/api/lines?path=limits.txt", 404)
}
