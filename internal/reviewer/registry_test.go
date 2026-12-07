package reviewer

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestNamesIncludeAdaptersAndTheEndpointMode(t *testing.T) {
	want := []string{"claude-code", "codex", "continue", "vibe", "crush", "aider", OpenAIName}
	if got := New(Config{}).Names(); !slices.Equal(got, want) {
		t.Fatalf("Names() = %v, want %v", got, want)
	}
}

func TestResolveCLIReviewers(t *testing.T) {
	registry := New(Config{})
	claude, err := registry.Resolve("claude-code", "prompt")
	if err != nil {
		t.Fatal(err)
	}
	if claude.Kind != CLI || claude.Binary != "claude" || !claude.Stdin || len(claude.Args) == 0 {
		t.Fatalf("claude-code launch: %+v", claude)
	}
	runner, err := registry.Resolve("continue", "review this")
	if err != nil {
		t.Fatal(err)
	}
	if runner.Kind != CLI || runner.Binary != "cn" || runner.Stdin || !slices.Equal(runner.Args, []string{"-p", "review this"}) {
		t.Fatalf("continue launch: %+v", runner)
	}
}

func TestResolveUnknownAndUnsupportedReviewers(t *testing.T) {
	registry := New(Config{})
	if _, err := registry.Resolve("nope", ""); err == nil || !strings.Contains(err.Error(), `unknown reviewer "nope"`) {
		t.Fatalf("unknown: %v", err)
	}
	if _, err := registry.Resolve("cursor", ""); err == nil || !strings.Contains(err.Error(), `headless review is not supported for "cursor"`) {
		t.Fatalf("unsupported: %v", err)
	}
}

func TestResolveOpenAIRequiresExplicitEndpointAndModel(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config Config
		want   string
	}{
		{"no endpoint", Config{}, "--openai-base-url"},
		{"no model", Config{BaseURL: "http://127.0.0.1:11434"}, "--openai-model"},
		{"invalid endpoint", Config{BaseURL: "ftp://example.com", Model: "m"}, "invalid OpenAI-compatible base URL"},
		{"endpoint with query", Config{BaseURL: "http://127.0.0.1:11434/v1?key=x", Model: "m"}, "invalid OpenAI-compatible base URL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := New(tc.config).Resolve(OpenAIName, ""); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
	launch, err := New(Config{BaseURL: "http://127.0.0.1:11434", Model: "llama3.1"}).Resolve(OpenAIName, "")
	if err != nil {
		t.Fatal(err)
	}
	if launch.Kind != OpenAICompatible || launch.Endpoint != "http://127.0.0.1:11434/v1/chat/completions" || launch.Model != "llama3.1" {
		t.Fatalf("endpoint launch: %+v", launch)
	}
	if _, err := New(Config{BaseURL: "http://127.0.0.1:11434/v1", Model: "m"}).Resolve(OpenAIName, ""); err != nil {
		t.Fatal(err)
	}
}

func TestCheckInstalled(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	registry := New(Config{BaseURL: "http://127.0.0.1:11434", Model: "m"})
	claude, err := registry.Resolve("claude-code", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := claude.CheckInstalled(); err == nil || !strings.Contains(err.Error(), `reviewer "claude-code" is not installed`) {
		t.Fatalf("installed check: %v", err)
	}
	local, err := registry.Resolve(OpenAIName, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := local.CheckInstalled(); err != nil {
		t.Fatalf("an endpoint reviewer has no program to install: %v", err)
	}
}

// countingTransport fails if anything tries to use the network, and counts
// the attempts so a test can prove there were none.
type countingTransport struct{ calls int }

func (t *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	t.calls++
	return nil, errors.New("network disabled in test")
}

func TestNoNetworkWithoutAnEndpoint(t *testing.T) {
	transport := &countingTransport{}
	registry := New(Config{Client: &http.Client{Transport: transport}})
	if _, err := registry.Resolve(OpenAIName, ""); err == nil {
		t.Fatal("the endpoint reviewer resolved without an endpoint")
	}
	if transport.calls != 0 {
		t.Fatalf("%d network calls without an endpoint", transport.calls)
	}
}
