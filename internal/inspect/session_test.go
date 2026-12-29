package inspect

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestParseLocation(t *testing.T) {
	want := Location{Path: "src/über example.ts", Line: 137}
	if got, err := ParseLocation("src/über example.ts:137"); err != nil || got != want {
		t.Fatalf("got %#v, %v", got, err)
	}
	for _, s := range []string{"", ".", ":1", "a", "a:", "a:0", "a:-1", "a:1:2", "a:+1",
		"a:1e2", "a:1048577", "/a:3", "../a:3", "nested/../a:3", "C:/a:3", "a\nb:3"} {
		if _, err := ParseLocation(s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestSelectionLimits(t *testing.T) {
	for _, path := range []string{"../private", "/file", "C:\\root\\x", "..", "a/../b", "x:y", "./x", "\x00", "x\nz", ""} {
		if validPath(path) {
			t.Errorf("accepted path %q", path)
		}
	}
	for _, path := range []string{"src/normal.ts", "a folder/last edit.go", "docs/café.md", "-option"} {
		if !validPath(path) {
			t.Errorf("rejected path %q", path)
		}
	}
	for _, address := range []string{"http://unix/", "http://localhost:80/", "http://127.0.0.1.example.org:81/", "https://127.0.0.1:81/", "http://127.0.0.1:80/proxy/"} {
		if launchPattern.MatchString("dashboard listening on " + address + "?token=" + strings.Repeat("a", 43) + " (Ctrl-C to stop)") {
			t.Errorf("accepted %s", address)
		}
	}
	secret := "fixture-only"
	if strings.Contains(startupError("error "+secret).Error(), secret) {
		t.Fatal("raw stderr appeared in the UI")
	}
	buf := &boundedBuffer{limit: 10}
	if _, err := io.Copy(buf, strings.NewReader(strings.Repeat("x", 2048))); err == nil || len(buf.Bytes()) != 10 {
		t.Fatal("output cap was bypassed")
	}
}

func TestExecutableAndIndexBoundaries(t *testing.T) {
	root := t.TempDir()
	if _, err := checkout(root); err == nil {
		t.Fatal("accepted directory without Git")
	}
	if err := os.Mkdir(filepath.Join(root, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := checkout(root); err != nil {
		t.Fatal(err)
	}
	tools := t.TempDir()
	if _, err := executable(root, root, "trace"); err == nil {
		t.Fatal("accepted executable from the checkout")
	}
	if runtime.GOOS != "windows" {
		untrusted := filepath.Join(root, "fake")
		if err := os.WriteFile(untrusted, []byte("unused"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(untrusted, filepath.Join(tools, "trace")); err != nil {
			t.Fatal(err)
		}
		if _, err := executable(tools, root, "trace"); err == nil {
			t.Fatal("accepted a linked checkout executable")
		}
		if err := os.Symlink(untrusted, filepath.Join(root, ".trace-brain")); err != nil {
			t.Fatal(err)
		}
		if _, err := (&Session{root: root}).database("brain", "memory.db"); err == nil {
			t.Fatal("opened linked index")
		}
	}
	t.Setenv("TRACE_BRAIN_DB", "PRIVATE-TEST")
	t.Setenv("GIT_DIR", "PRIVATE-TEST")
	t.Setenv("FACTORY_API_KEY", "PRIVATE-TEST")
	t.Setenv("PATH", root+string(os.PathListSeparator)+"."+string(os.PathListSeparator)+tools)
	env := strings.Join(environment(root), "\n")
	if strings.Contains(env, "PRIVATE-TEST") || strings.Contains(env, "PATH="+root) {
		t.Fatal("unwanted ambient environment")
	}
}

func TestClosedReviewAndStaleView(t *testing.T) {
	s := &Session{project: Project{Review: true, Files: []string{"ok.ts"}}}
	v := &View{owner: s, steps: map[int64]bool{1: true}, lines: map[int]bool{1: true}}
	if _, err := s.Preview(v, 1); !errors.Is(err, errReview) {
		t.Fatal(err)
	}
	if _, err := s.Brief(v, 1); !errors.Is(err, errReview) {
		t.Fatal(err)
	}
	if _, err := s.Memory("test"); !errors.Is(err, errReview) {
		t.Fatal(err)
	}
	if _, err := s.ReviewMemory(nil, 0, 0); !errors.Is(err, errReview) {
		t.Fatal(err)
	}
	if _, err := s.Impact(v, 1); !errors.Is(err, errReview) {
		t.Fatal(err)
	}
	if _, _, err := s.Read("other.ts", 1); !errors.Is(err, errScope) {
		t.Fatal(err)
	}
	if _, _, err := s.Read("ok.ts", 0); !errors.Is(err, errScope) {
		t.Fatal(err)
	}
	s.project.Review = false
	if _, err := s.Preview(v, 5); !errors.Is(err, errScope) {
		t.Fatal(err)
	}
	if _, err := new(Session).Brief(v, 1); !errors.Is(err, errScope) {
		t.Fatal(err)
	}
	if _, err := s.Impact(v, 99); !errors.Is(err, errScope) {
		t.Fatal(err)
	}
}

func TestBridgeResponseChecks(t *testing.T) {
	cases := []struct {
		body          string
		review, valid bool
	}{
		{`{"path":"ok.ts","lines":[{"number":1,"kind":"note"}],"total":1}`, true, true},
		{`{"path":"ok.ts","lines":[{"number":1,"kind":"turn","step":2}],"total":1}`, true, false},
		{`{"path":"ok.ts","lines":[{"number":1,"request":"private"}],"total":1}`, true, false},
		{`{"path":"other","lines":[{"number":1}],"total":1}`, true, false},
		{`{"path":"ok.ts","lines":[{"number":2}],"total":1}`, true, false},
		{`{"path":"ok.ts","lines":[],"total":0}`, false, false},
		{`{"path":"ok.ts","lines":[],"total":0,"version":"` + strings.Repeat("a", 64) + `"}`, false, true},
	}
	for _, tc := range cases {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/lines" || r.Header.Get("Cookie") != "fixture=1" {
				t.Error("incorrect session request")
			}
			io.WriteString(w, tc.body)
		}))
		s := &Session{ctx: context.Background(), project: Project{Files: []string{"ok.ts"}, Review: tc.review}, client: server.Client(), origin: server.URL, cookie: "fixture=1"}
		_, _, err := s.Read("ok.ts", 1)
		server.Close()
		if (err == nil) != tc.valid {
			t.Errorf("review=%v valid=%v err=%v", tc.review, tc.valid, err)
		}
	}
}

func TestRealToolchain(t *testing.T) {
	base, tools := os.Getenv("TRACE_DESKTOP_FIXTURE"), os.Getenv("TRACE_DESKTOP_TOOLS")
	if base == "" || tools == "" {
		t.Skip("run make integration to create the disposable checkout")
	}
	open := func(name string, review bool) *Session {
		s, err := Open(t.Context(), filepath.Join(base, name), tools, review)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		return s
	}
	const file = "src/delivery.ts"
	s := open("parcel-service", false)
	if s.Project().Review || len(s.Project().Files) != 4 {
		t.Fatalf("wrong workspace %v", s.Project())
	}
	src, v, err := s.Read(file, 8)
	if err != nil {
		t.Fatal(err)
	}
	if src.Lines[7].Step != 3 || src.Lines[7].Agent != "claude-code" || src.Lines[3].Kind != "human" {
		t.Fatal("mixed authorship lost")
	}
	if lines, err := s.Find(v, "base_delay_ms", false); err != nil || !reflect.DeepEqual(lines, []int{5, 8}) {
		t.Fatalf("find in recorded file: %v %v", lines, err)
	}
	if lines, err := s.Find(v, "base_delay_ms", true); err != nil || len(lines) != 0 {
		t.Fatalf("case sensitive: %v %v", lines, err)
	}
	report, err := s.Brief(v, 3)
	if err != nil || len(report.Turns) == 0 {
		t.Fatalf("no handoff %v", err)
	}
	preview, err := s.Preview(v, 3)
	if err != nil || preview.Status != "clean" || !strings.Contains(preview.Patch, "BASE_DELAY_MS") {
		t.Fatalf("no clean preview %v %v", preview, err)
	}
	recall, err := s.Memory("retryDelay")
	if err != nil || len(recall.Memories) != 1 || recall.Memories[0].Scope != file {
		t.Fatalf("memory failed %v %v", recall, err)
	}
	decisions, err := s.ReviewMemory(nil, 7, 0)
	if err != nil || decisions.Total != 4 {
		t.Fatalf("project review failed %v %v", decisions, err)
	}
	byTool := map[string]MemoryPair{}
	for _, pair := range decisions.Items {
		byTool[pair.Later.Object] = pair
	}
	if byTool["sqlite"].Kind != "exception" || !strings.Contains(byTool["sqlite"].Later.Quote, "Only for local tests") ||
		byTool["vitest"].Earlier.Object != "jest" || byTool["vitest"].Later.Requested ||
		byTool["vitest"].Later.Origin != "extracted" || !byTool["ruff"].Later.Requested ||
		byTool["ruff"].Earlier.Object != "black" {
		t.Fatalf("unexpected decision evidence: %v", decisions.Items)
	}
	scoped, err := s.ReviewMemory(v, 0, 0)
	if err != nil || scoped.Scope != file || scoped.Total != 0 || scoped.Notes != 1 {
		t.Fatalf("file review failed %v %v", scoped, err)
	}
	impact, err := s.Impact(v, 8)
	if err != nil || len(impact.Changed) != 1 || impact.Changed[0].Name != "retryDelay" || len(impact.Tests) != 2 || impact.Freshness.State != "fresh" {
		t.Fatalf("impact failed %v %v", impact, err)
	}
	for _, name := range []string{"parcel-service", "notes-only"} {
		review := open(name, name == "parcel-service")
		public, rv, err := review.Read(file, 8)
		if err != nil {
			t.Fatal(err)
		}
		if !review.Project().Review || public.Lines[7].Note == nil || public.Lines[7].Request != "" || len(public.Edits) != 0 {
			t.Fatal("missing committed note or private history in review")
		}
		if lines, err := review.Find(rv, "BASE_DELAY_MS", true); err != nil || !reflect.DeepEqual(lines, []int{5, 8}) {
			t.Fatalf("find in pinned file: %v %v", lines, err)
		}
		if lines, err := review.Find(rv, "Use exponential backoff", false); err != nil || len(lines) != 0 {
			t.Fatal("review matched private request text")
		}
		if _, err = review.Preview(rv, 3); !errors.Is(err, errReview) {
			t.Fatal(err)
		}
	}
	after, _, err := s.Read(file, 8)
	if err != nil || !reflect.DeepEqual(after, src) {
		t.Fatalf("preview changed history %v", err)
	}
	// A descriptor from a different document must never be accepted.
	stale := *v
	stale.version = strings.Repeat("0", 64)
	if _, err := s.Find(&stale, "delay", false); !errors.Is(err, errStale) {
		t.Fatalf("used stale search version: %v", err)
	}
	if _, _, err := s.ReadMatch(&stale, 5); !errors.Is(err, errStale) {
		t.Fatalf("jumped into a different version: %v", err)
	}
	if _, err = s.Preview(&stale, 3); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("stale version accepted %v", err)
	}
}
