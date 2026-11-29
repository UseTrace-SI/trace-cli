package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAPICommand(t *testing.T) {
	var gotPath, gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod = r.URL.Path, r.Method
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

	out, err := run("--endpoint", srv.URL, "/api/health")
	if err != nil || !strings.Contains(out, `{"ok":true}`) {
		t.Fatalf("GET: err=%v out=%q", err, out)
	}
	if gotPath != "/api/health" || gotMethod != http.MethodGet {
		t.Fatalf("got %s %s", gotMethod, gotPath)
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
