package cli

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/revert"
)

func lineDashboard(r *rewriteRepo) func(string, int) string {
	r.t.Helper()
	reader, err := engine.OpenReadOnly(r.root)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { reader.Close() })
	h := newDashboardHandler(reader, 8787, testDashboardToken)
	return dashboardGet(r.t, h)
}

func dashboardGet(t *testing.T, h http.Handler) func(string, int) string {
	t.Helper()
	return func(path string, status int) string {
		t.Helper()
		rec := dashboardRequest(h, http.MethodGet, path, "127.0.0.1:8787", validDashboardCookie())
		if rec.Code != status || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: status %d, want %d (cache %q), %s", path, rec.Code, status, rec.Header().Get("Cache-Control"), rec.Body)
		}
		return rec.Body.String()
	}
}

func TestDashboardLineAttributionUsesDisplayedBytes(t *testing.T) {
	// A concurrent save can change a line without changing the line count.
	// Git must blame the same bytes that the caller will actually display.
	r := newRewriteRepo(t, map[string]string{"a": "old\nstays\n"})
	r.agentTurn("update", map[string]string{"a": "recorded\nstays\n"})
	r.git("commit", "-qam", "recorded")
	origins, err := attribution.ExplainLines(r.e.DB, r.e.Blobs, r.root, "a", "unobserved\nstays\n", []int{1, 2}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(origins) != 2 || len(origins[0]) != 1 || origins[0][0].Confidence != attribution.Uncertain || origins[0][0].TurnID != "" {
		t.Fatalf("displayed line incorrectly attributed to the file now on disk: %+v", origins)
	}
}

func dashboardDecode[T any](t *testing.T, data string) T {
	t.Helper()
	var value T
	if err := json.Unmarshal([]byte(data), &value); err != nil {
		t.Fatalf("reading response: %v\n%.512s", err, data)
	}
	return value
}

func (s dashboardSource) preview(step int64) string {
	return fmt.Sprintf("/api/line-preview?path=%s&step=%d&version=%s", url.QueryEscape(s.Path), step, s.Version)
}

func TestDashboardLineHistoryAndPreview(t *testing.T) {
	const path = "billing/retry.go"
	p := newPullRequest(t)
	get := lineDashboard(p.rewriteRepo)
	committed := p.read(path)
	draft := committed + "\n// Uncommitted edit at the end\n"
	p.write(path, draft)
	p.watch(path)
	p.write("local.txt", "unsaved work\n")
	p.git("add", "local.txt")
	index := p.read(".git/index")
	head := p.git("rev-parse", "HEAD")
	objects := objectCount(t, p.root)
	history := get("/api/stats", 200)
	recent := dashboardDecode[[]string](t, get("/api/line-files", 200))
	if !slices.Contains(recent, path) || slices.Contains(recent, "local.txt") {
		t.Fatalf("recent files = %v", recent)
	}
	source := dashboardDecode[dashboardSource](t, get("/api/lines?path="+path, 200))
	if source.Total != 9 || source.Path != path || len(source.Lines) != source.Total || len(source.Version) != 64 ||
		len(source.Edits) != 2 || source.Edits[0].Step != 3 || source.Edits[1].Step != 1 {
		t.Fatalf("source = %+v", source)
	}
	line := source.Lines[3]
	if line.Number != 4 || line.Text != "\treturn n * 2" || line.Step != 3 || line.Agent != "claude-code" ||
		line.Request != promptCanary+" retry faster" || line.Kind != "turn" || line.Confidence != attribution.Exact ||
		line.Evidence != attribution.ByTool || line.Commit != head || source.Lines[0].Step != 1 ||
		source.Lines[6].Kind != "human" || source.Lines[8].Kind != "human" {
		t.Fatalf("wrong attribution: %+v", source.Lines)
	}
	data := get(source.preview(3), 200)
	preview := dashboardDecode[dashboardRevert](t, data)
	if preview.Status != "clean" || preview.Command != "trace revert 3 --file=billing/retry.go --preview" ||
		preview.Removed != 1 || preview.Restored != 1 || !strings.Contains(preview.Patch, "-\treturn n * 2\n+\treturn n\n") ||
		strings.Contains(data, "--apply") || strings.Contains(data, "plan_id") || strings.Contains(data, promptCanary) {
		t.Fatalf("wrong preview: %s", data)
	}
	blocked := dashboardDecode[dashboardRevert](t, get(source.preview(1), 200))
	if blocked.Status != "conflict" || len(blocked.Conflicts) != 1 || !strings.Contains(blocked.Conflicts[0].Reason, "later edits") || blocked.Patch != "" {
		t.Fatalf("file creation with later edits = %+v", blocked)
	}
	get(source.preview(2), 404)
	if p.read(path) != draft || p.read(".git/index") != index || get("/api/stats", 200) != history ||
		objectCount(t, p.root) != objects || p.git("rev-parse", "HEAD") != head {
		t.Fatal("inspecting a line or preview changed the repository, history or objects")
	}
	p.write(path, strings.Replace(draft, "n * 2", "n * 3", 1))
	get(source.preview(3), 409)
	changed := dashboardDecode[dashboardSource](t, get("/api/lines?path="+path, 200))
	if changed.Lines[3].Kind != "unknown" || changed.Lines[3].Step != 0 || changed.Lines[3].Confidence != attribution.Uncertain {
		t.Fatalf("unrecorded change was attributed: %+v", changed.Lines[3])
	}
	blocked = dashboardDecode[dashboardRevert](t, get(changed.preview(3), 200))
	if blocked.Status != "conflict" || len(blocked.Conflicts) != 1 || blocked.Conflicts[0].Reason != revert.ReasonOverlap ||
		blocked.Conflicts[0].Start != 4 || blocked.Patch != "" {
		t.Fatalf("overlapping later edit = %+v", blocked)
	}
	// The planner can prove a no-op on the exact pre-turn file. An
	// independently edited file with the same line is still an overlap.
	p.write(path, strings.Replace(committed, "n * 2", "n", 1))
	removed := dashboardDecode[dashboardSource](t, get("/api/lines?path="+path, 200))
	nothing := dashboardDecode[dashboardRevert](t, get(removed.preview(3), 200))
	if nothing.Status != "nothing" || nothing.Patch != "" {
		t.Fatalf("already taken back = %+v", nothing)
	}
}

func TestDashboardLineRedactionAndPaging(t *testing.T) {
	const path = "changes with spaces.txt"
	const private = "never-display-this-value"
	before := strings.Repeat("same\n", 95) + "<private>\n" + strings.Repeat(private+"\n", 7) + "old text\n" + strings.Repeat(private+"\n", 5) + "</private>\nlast line"
	r := newRewriteRepo(t, map[string]string{path: before})
	after := strings.Replace(before, "old text", "new text", 1)
	r.agentTurn("<script>alert(1)</script> <private>hidden request</private>", map[string]string{
		path: after, "weird$(name).txt": "<script>raw source</script>\n", "empty.txt": "",
	})
	get := lineDashboard(r)
	target := "/api/lines?path=" + url.QueryEscape(path)
	first := dashboardDecode[dashboardSource](t, get(target, 200))
	if len(first.Lines) != dashboardPageLines || first.Lines[0].Kind != "baseline" || first.Total != 111 {
		t.Fatalf("page 1 has %d of %d lines, first = %+v", len(first.Lines), first.Total, first.Lines[0])
	}
	body := get(target+"&line=104", 200)
	page := dashboardDecode[dashboardSource](t, body)
	if page.Lines[0].Number != 101 || page.Lines[3].Step != 1 || page.Lines[10].Text != "last line" || first.Version != page.Version {
		t.Fatalf("page 2 = %+v", page)
	}
	patch := get(page.preview(1), 200)
	out := dashboardDecode[dashboardRevert](t, patch)
	if out.Status != "clean" || !strings.Contains(out.Patch, "@@") || out.Command != `trace revert 1 --file="changes with spaces.txt" --preview` {
		t.Fatalf("preview = %+v", out)
	}
	odd := get("/api/lines?path="+url.QueryEscape("weird$(name).txt"), 200)
	preview := get(dashboardDecode[dashboardSource](t, odd).preview(1), 200)
	if out := dashboardDecode[dashboardRevert](t, preview); out.Command != "" || out.Action != engine.RevertDelete {
		t.Fatalf("unexpected command for an unusual file name: %+v", out)
	}
	for _, data := range []string{get(target, 200), body, patch, odd, preview} {
		for _, denied := range []string{"hidden request", private, "old text", "new text", "<script>"} {
			if strings.Contains(data, denied) {
				t.Fatalf("exposed %q in response", denied)
			}
		}
	}
	get(target+"&line=112", 416)
	empty := dashboardDecode[dashboardSource](t, get("/api/lines?path=empty.txt", 200))
	if empty.Total != 0 || empty.Lines == nil || len(empty.Lines) != 0 {
		t.Fatalf("empty file = %+v", empty)
	}
}

func TestDashboardLineFileRestrictions(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{"base.txt": "baseline\n"})
	const marker = "HIDDEN-SAMPLE-CONTENT"
	r.agentTurn("edit", map[string]string{"file.txt": "new\n", "dir/plain.txt": "text\n", "binary.dat": "\x00" + marker,
		"invalid.txt": "\xff", "huge.txt": "small", "ignored.txt": "exclude later\n", "link.txt": "sample", "private.txt": "private"})
	get := lineDashboard(r)
	before := dashboardDecode[dashboardSource](t, get("/api/lines?path=private.txt", 200))
	r.write("huge.txt", strings.Repeat("x", attribution.MaxTextBytes+1))
	r.write("unrecorded.txt", marker)
	r.write(".env", marker)
	r.write(".traceignore", "private.txt\n")
	r.write(".gitignore", "ignored.txt\n")
	for _, path := range []string{"binary.dat", "invalid.txt", "huge.txt"} {
		if body := get("/api/lines?path="+path, 422); strings.Contains(body, marker) {
			t.Fatal("error contains file content")
		}
	}
	if paths := get("/api/line-files", 200); strings.Contains(paths, "ignored.txt") || strings.Contains(paths, "private.txt") {
		t.Fatalf("ignored paths exposed: %s", paths)
	}
	get(before.preview(1), 404)
	// A case-insensitive checkout can resolve a second spelling of an
	// existing file. Only the exact record can select a file or preview.
	get("/api/lines?path=FILE.txt", 404)
	get("/api/lines?path=dir%2Fplain.txt", 200)
	get("/api/lines?path=dir%2F%2Fplain.txt", 404)
	get("/api/lines?path="+strings.Repeat("z", 4097), 404)
	for _, path := range []string{"base.txt", "unrecorded.txt", ".env", ".git/config", ".trace/trace.db", "/file.txt", "../file.txt",
		"file.txt\x00", "./file.txt", "dir/../file.txt", "private.txt", "ignored.txt", "file.txt\n"} {
		if body := get("/api/lines?path="+url.QueryEscape(path), 404); strings.Contains(body, marker) {
			t.Fatal("error contains file content")
		}
	}
	if err := os.Rename(filepath.Join(r.root, "dir"), filepath.Join(r.root, "renamed")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(r.root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"link.txt": ".env", "dir": "renamed"} {
		if err := os.Symlink(target, filepath.Join(r.root, name)); err != nil {
			t.Skipf("no symlinks: %v", err)
		}
	}
	for _, path := range []string{"link.txt", "dir/plain.txt"} {
		get("/api/lines?path="+path, 404)
	}
	files := dashboardDecode[[]string](t, get("/api/line-files", 200))
	if !slices.Contains(files, "file.txt") || slices.Contains(files, "dir/plain.txt") || slices.Contains(files, "link.txt") || slices.Contains(files, "huge.txt") {
		t.Fatalf("list with unavailable files = %v", files)
	}
	r.write(".traceignore", "invalid/**\n")
	get("/api/lines?path=file.txt", 404)
}

func TestDashboardLineRequests(t *testing.T) {
	h := dashboardTestHandler(t)
	const host = "127.0.0.1:8787"
	for _, endpoint := range []string{"/api/lines", "/api/line-files", "/api/line-preview"} {
		for _, bad := range []struct {
			method, host string
			cookie       *http.Cookie
			status       int
		}{
			{"GET", host, nil, 403}, {"POST", host, validDashboardCookie(), 405}, {"GET", "foreign.invalid:8787", validDashboardCookie(), 403},
		} {
			if rec := dashboardRequest(h, bad.method, endpoint, bad.host, bad.cookie); rec.Code != bad.status {
				t.Fatalf("%s %s: %d", bad.method, endpoint, rec.Code)
			}
		}
	}
	for _, target := range []string{"/api/lines", "/api/lines?path=a&path=b", "/api/lines?path=x&line=0",
		"/api/lines?path=x&line=1&line=2", "/api/lines?path=x&line=abc", "/api/lines?path=x&line=-1",
		"/api/line-preview?path=a&step=1", "/api/line-preview?path=x&step=1&version=abc",
		"/api/line-preview?path=x&step=1&version=" + strings.Repeat("0", 64) + "&apply=1"} {
		if rec := dashboardRequest(h, "GET", target, host, validDashboardCookie()); rec.Code != 400 {
			t.Errorf("%s got %d", target, rec.Code)
		}
	}
}

func TestDashboardLineCreatedFile(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{"README.md": "sample\n"})
	const path = "docs/retries.md"
	r.agentTurn("Add docs", map[string]string{path: "# Retries\n\nUse two retries with increasing delays.\n"})
	r.git("add", "docs")
	r.git("commit", "-qm", "docs")
	plan, err := r.e.PreviewRevert(r.lastTurn(), []string{path})
	if err != nil {
		t.Fatal(err)
	}
	out, err := displayDashboardRevert(t.Context(), r.e, plan, path)
	if err != nil || out.Action != engine.RevertDelete || !strings.Contains(out.Patch, "-# Retries") {
		t.Fatalf("created file: %+v, %v", out, err)
	}
	raw, err := revertPatch(t.Context(), r.e.Blobs, plan)
	if err != nil || strings.Contains(raw, ".trace/") || strings.Count(raw, "diff --git ") != 1 {
		t.Fatalf("unexpected patch content: %q, %v", raw, err)
	}
	check := exec.Command("git", "-C", r.root, "apply", "--check", "-")
	check.Stdin = strings.NewReader(raw)
	if data, err := check.CombinedOutput(); err != nil {
		t.Fatalf("git cannot apply the preview: %s, %v", data, err)
	}
}

func TestDashboardLaunchAtLine(t *testing.T) {
	const file = "src/file with spaces.txt"
	r := newRewriteRepo(t, map[string]string{"other.txt": "base\n"})
	r.agentTurn("add source", map[string]string{file: strings.Repeat("line\n", 100) + "last\n"})
	start := dashboardStart{path: file, line: 101}
	h, closeStore, err := start.open(t.Context(), r.root, 8787, testDashboardToken)
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore()
	get := dashboardGet(t, h)
	if page := get("/", 200); !strings.Contains(page, `<body data-line="101">`) || strings.Contains(page, file) {
		t.Fatal("launch path in HTML or no launch line")
	}
	source := dashboardDecode[dashboardSource](t, get("/api/lines?start=1", 200))
	if source.Path != file || len(source.Lines) != 1 || source.Lines[0].Number != 101 || source.Lines[0].Text != "last" {
		t.Fatalf("did not land on expected page: %+v", source)
	}
	// Each launch's freshness check is private to the launch and file.
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(r.read(file))))
	if source.Version == digest || source.Version == dashboardVersion("different", file, digest) ||
		source.Version == dashboardVersion(testDashboardToken, "other.txt", digest) {
		t.Fatal("file versions should not be reusable")
	}
	r.write(".traceignore", "src/\n")
	get("/api/lines?start=1", 404)
	normal := lineDashboard(r)
	normal("/api/lines?start=1", 400)
}

func TestDashboardRejectsBadLaunchArguments(t *testing.T) {
	jsonOut, root := false, t.TempDir()
	for _, target := range []string{"README", "../other:1", "f:0", "f:1048577", "https://github.com/org/repo/blob/main/f#L2", ".git/config:1", ""} {
		if _, err := runTestCommand(t, dashboardCommand(&root, &jsonOut), "--line", target); err == nil || !strings.Contains(err.Error(), "FILE:LINE") {
			t.Errorf("invalid launch target %q: %v", target, err)
		}
	}
}
