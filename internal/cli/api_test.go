package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAPICommand(t *testing.T) {
	var gotPath, gotQuery, gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery, gotMethod = r.URL.Path, r.URL.RawQuery, r.Method
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	run := func(args ...string) (string, error) {
		repoPath, jsonOutput := "", false
		cmd := apiCommand(&repoPath, &jsonOutput)
		cmd.SetArgs(args)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		err := cmd.Execute()
		return out.String(), err
	}

	out, err := run("--endpoint", srv.URL, "/api/health?detail=1")
	if err != nil || !strings.Contains(out, `{"ok":true}`) {
		t.Fatalf("GET: err=%v out=%q", err, out)
	}
	if gotPath != "/api/health" || gotQuery != "detail=1" || gotMethod != http.MethodGet {
		t.Fatalf("got %s %s?%s", gotMethod, gotPath, gotQuery)
	}

	if _, err := run("--endpoint", "http://example.invalid", "--remote", "org/repo", "/api/health"); err == nil {
		t.Fatal("expected HTTPS requirement when --remote is set")
	}

	if _, err := run("--endpoint", srv.URL, "--method", "TRACE", "/api/health"); err == nil {
		t.Fatal("expected unsupported method error")
	}
	if _, err := run("--endpoint", srv.URL, "api/health"); err == nil {
		t.Fatal("expected path validation error")
	}
	if _, err := run("--to", "cell", "/api/health"); err == nil {
		t.Fatal("expected missing cell endpoint error")
	}
}

func TestAPIInputValidation(t *testing.T) {
	for _, tc := range []struct {
		method, endpoint, body, want string
	}{
		{"GET", "https://example.invalid", "{}", "requires POST"},
		{"POST", "http://example.invalid", "{}", "requires an HTTPS endpoint"},
		{"POST", "https://example.invalid", "not JSON", "must be valid JSON"},
	} {
		cmd := apiCommand(new(string), new(bool))
		cmd.SetIn(strings.NewReader(tc.body))
		cmd.SetArgs([]string{"--input", "-", "--method", tc.method, "--endpoint", tc.endpoint, "/api/github-app/pr-report"})
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("got %v, want %q", err, tc.want)
		}
	}
}
