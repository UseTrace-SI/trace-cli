package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/reviewer"
)

type openAIRequest struct {
	Model    string `json:"model"`
	Messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
}

// openAIServer answers one OpenAI-compatible chat request and reports what it
// received on the returned channel.
func openAIServer(t *testing.T, reply func(openAIRequest) (int, string)) (*httptest.Server, <-chan openAIRequest) {
	t.Helper()
	requests := make(chan openAIRequest, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		var request openAIRequest
		if err := json.Unmarshal(body, &request); err != nil {
			t.Errorf("request body: %v", err)
		}
		requests <- request
		status, answer := reply(request)
		w.WriteHeader(status)
		io.WriteString(w, answer)
	}))
	t.Cleanup(server.Close)
	return server, requests
}

func chatAnswer(t *testing.T, content string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestReviewOpenAICompatibleReviewer(t *testing.T) {
	root := reviewFixture(t)
	secret := "sk-abcdefghijklmnopqrstuvwxyz1234567890"
	server, requests := openAIServer(t, func(openAIRequest) (int, string) {
		content := `{"findings":[{"file":"source.go","start_line":1,"severity":"high","title":"Local model","detail":"leaked ` + secret + `"}]}`
		return http.StatusOK, chatAnswer(t, content)
	})
	out, err := runReview(t, root, true, "--agent", "openai-compatible",
		"--openai-base-url", server.URL, "--openai-model", "local", "--structured")
	if err != nil {
		t.Fatalf("review: %v %s", err, out)
	}
	var report reviewReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	r := report.Results[0]
	if r.Agent != "openai-compatible" || r.Status != "completed" || r.Findings == nil || len(*r.Findings) != 1 {
		t.Fatalf("result: %+v", r)
	}
	detail := (*r.Findings)[0].Detail
	if strings.Contains(detail, secret) || !strings.Contains(detail, "⟨redacted:api-key:") {
		t.Fatalf("answer not redacted: %q", detail)
	}
	request := <-requests
	if request.Model != "local" || len(request.Messages) != 1 || request.Messages[0].Role != "user" {
		t.Fatalf("request: %+v", request)
	}
	prompt := request.Messages[0].Content
	if !strings.Contains(prompt, "source.go") || strings.Contains(prompt, secret) || strings.Contains(prompt, "UNKNOWN_SECRET") {
		t.Fatalf("prompt not the redacted diff: %s", prompt)
	}
}

func TestReviewOpenAICompatibleMalformedAnswerFails(t *testing.T) {
	root := reviewFixture(t)
	server, _ := openAIServer(t, func(openAIRequest) (int, string) {
		return http.StatusOK, chatAnswer(t, "I think it is fine.")
	})
	out, err := runReview(t, root, true, "--agent", "openai-compatible",
		"--openai-base-url", server.URL, "--openai-model", "local", "--structured")
	if err == nil || !strings.Contains(err.Error(), "did not return the findings schema") {
		t.Fatalf("malformed answer accepted: %v", err)
	}
	var report reviewReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	r := report.Results[0]
	if r.Status != "failed" || !r.Unstructured || r.Findings != nil || r.Output != "I think it is fine." {
		t.Fatalf("malformed answer silently parsed: %+v", r)
	}
	if report.Findings == nil || len(*report.Findings) != 0 {
		t.Fatalf("text became findings: %+v", report.Findings)
	}
}

func TestReviewOpenAICompatibleTimeout(t *testing.T) {
	root := reviewFixture(t)
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-done:
		}
	}))
	defer server.Close()
	defer close(done)
	registry := reviewer.New(reviewer.Config{BaseURL: server.URL, Model: "local"})
	started := time.Now()
	result := runReviewAgent(context.Background(), registry, "openai-compatible", root, "prompt", 100*time.Millisecond)
	if result.Status != "timed_out" {
		t.Fatalf("timeout status: %+v", result)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("timeout took %s", elapsed)
	}
}

func TestReviewRunnerAdapterServesAsReviewer(t *testing.T) {
	root := reviewFixture(t)
	bin := t.TempDir()
	argsFile := filepath.Join(bin, "cn.args")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + argsFile + "'\ncat <<'TRACE_EOF'\n" +
		`{"findings":[{"file":"source.go","start_line":1,"severity":"medium","title":"Runner review"}]}` + "\nTRACE_EOF\n"
	if err := os.WriteFile(filepath.Join(bin, "cn"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := runReview(t, root, true, "--agent", "continue", "--structured")
	if err != nil {
		t.Fatalf("review: %v %s", err, out)
	}
	var report reviewReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	r := report.Results[0]
	if r.Agent != "continue" || r.Status != "completed" || r.Findings == nil || len(*r.Findings) != 1 {
		t.Fatalf("result: %+v", r)
	}
	args, err := os.ReadFile(argsFile)
	if err != nil || !strings.HasPrefix(string(args), "-p\n") || !strings.Contains(string(args), "source.go") ||
		strings.Contains(string(args), "sk-abcdefghijklmnopqrstuvwxyz") || strings.Contains(string(args), "UNKNOWN_SECRET") {
		t.Fatalf("runner arguments: %v\n%s", err, args)
	}
}

func TestReviewUnavailableReviewer(t *testing.T) {
	root := reviewFixture(t)
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(gitPath, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	if _, err := runReview(t, root, false, "--agent", "claude-code"); err == nil || !strings.Contains(err.Error(), `reviewer "claude-code" is not installed`) {
		t.Fatalf("unavailable reviewer: %v", err)
	}
	// A plan does not launch anything, so it does not need the agent installed.
	if out, err := runReview(t, root, false, "--agent", "claude-code", "--no-launch"); err != nil || !strings.Contains(out, "source.go") {
		t.Fatalf("plan without the agent: %v\n%s", err, out)
	}
}

func TestReviewEndpointIsOffByDefault(t *testing.T) {
	cmd := reviewCommand(new(string), new(bool))
	if got := cmd.Flags().Lookup("openai-base-url").DefValue; got != "" {
		t.Fatalf("default endpoint %q", got)
	}
	if got := cmd.Flags().Lookup("openai-model").DefValue; got != "" {
		t.Fatalf("default model %q", got)
	}
}
