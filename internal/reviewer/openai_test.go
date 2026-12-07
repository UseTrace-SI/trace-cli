package reviewer

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestChatEndpoint(t *testing.T) {
	for _, tc := range []struct{ base, want string }{
		{"http://127.0.0.1:11434", "http://127.0.0.1:11434/v1/chat/completions"},
		{"http://127.0.0.1:11434/", "http://127.0.0.1:11434/v1/chat/completions"},
		{"http://127.0.0.1:11434/v1", "http://127.0.0.1:11434/v1/chat/completions"},
		{"http://127.0.0.1:11434/v1/", "http://127.0.0.1:11434/v1/chat/completions"},
		{"https://example.com/openai", "https://example.com/openai/chat/completions"},
		{"https://example.com/v1/chat/completions", "https://example.com/v1/chat/completions"},
	} {
		got, err := ChatEndpoint(tc.base)
		if err != nil || got != tc.want {
			t.Errorf("ChatEndpoint(%q) = %q, %v; want %q", tc.base, got, err, tc.want)
		}
	}
	for _, base := range []string{
		"", "localhost:11434", "ftp://example.com", "http://user:pass@example.com",
		"http://example.com/v1?key=x", "http://example.com/v1#frag",
	} {
		if got, err := ChatEndpoint(base); err == nil {
			t.Errorf("ChatEndpoint(%q) = %q, want error", base, got)
		}
	}
}

func TestOpenAIReviewSuccess(t *testing.T) {
	var request chatRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("content type %q", got)
		}
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &request); err != nil {
			t.Errorf("request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"structured answer"}}]}`)
	}))
	defer server.Close()
	endpoint, err := ChatEndpoint(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := (OpenAI{Endpoint: endpoint, Model: "test-model"}).Review(context.Background(), "the prompt")
	if err != nil || answer != "structured answer" {
		t.Fatalf("Review = %q, %v", answer, err)
	}
	if request.Model != "test-model" || len(request.Messages) != 1 || request.Messages[0].Role != "user" ||
		request.Messages[0].Content != "the prompt" || request.Stream {
		t.Fatalf("request: %+v", request)
	}
}

func TestOpenAIReviewRejectsMalformedResponses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"invalid JSON", http.StatusOK, "not json", "decoding the OpenAI-compatible response"},
		{"no choices", http.StatusOK, `{"choices":[]}`, "no choices"},
		{"HTTP error", http.StatusInternalServerError, `{"error":{"message":"sk-secret"}}`, "HTTP 500"},
		{"oversized", http.StatusOK, strings.Repeat("x", MaxChatResponseBytes+1), "exceeds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			defer server.Close()
			endpoint, err := ChatEndpoint(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			answer, err := (OpenAI{Endpoint: endpoint, Model: "m"}).Review(context.Background(), "p")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Review = %q, %v; want error containing %q", answer, err, tc.want)
			}
			if strings.Contains(err.Error(), "sk-secret") {
				t.Fatalf("error leaks the response body: %v", err)
			}
		})
	}
}

func TestOpenAIReviewTimeout(t *testing.T) {
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-done:
		}
	}))
	defer server.Close()
	defer close(done)
	endpoint, err := ChatEndpoint(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	if answer, err := (OpenAI{Endpoint: endpoint, Model: "m"}).Review(ctx, "p"); err == nil {
		t.Fatalf("timed-out request returned %q", answer)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("timeout took %s", elapsed)
	}
}

func TestOpenAIReviewDoesNotFollowRedirects(t *testing.T) {
	reached := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		io.WriteString(w, `{"choices":[{"message":{"content":"redirected"}}]}`)
	}))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer server.Close()
	endpoint, err := ChatEndpoint(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if answer, err := (OpenAI{Endpoint: endpoint, Model: "m"}).Review(context.Background(), "p"); err == nil {
		t.Fatalf("redirect returned %q", answer)
	}
	if reached {
		t.Fatal("the redirect target was called")
	}
}
