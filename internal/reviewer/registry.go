// Package reviewer is the registry of `trace review` reviewer modes. A
// reviewer is either a coding-agent adapter with a headless launch path
// (reviewed through the adapter registry) or an explicitly configured
// OpenAI-compatible endpoint. No endpoint is configured by default.
package reviewer

import (
	"fmt"
	"net/http"
	"os/exec"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/adapters"
)

// OpenAIName is the reviewer served by an OpenAI-compatible endpoint.
const OpenAIName = "openai-compatible"

// Kind is how a reviewer runs.
type Kind string

const (
	// CLI runs an agent adapter as a subprocess.
	CLI Kind = "cli"
	// OpenAICompatible sends the prompt to an HTTP chat-completions endpoint.
	OpenAICompatible Kind = "openai-compatible"
)

// Config is the explicit OpenAI-compatible endpoint configuration. An empty
// BaseURL disables that reviewer: Trace never guesses a local server.
type Config struct {
	BaseURL string
	Model   string
	// Client overrides the HTTP client; nil uses a direct, redirect-free
	// client. Tests use it to observe or fail requests.
	Client *http.Client
}

// Registry resolves reviewer names for one review command.
type Registry struct {
	config Config
}

// New returns a registry with the given endpoint configuration.
func New(config Config) Registry {
	return Registry{config: config}
}

// Launch is one resolved reviewer run.
type Launch struct {
	Name string
	Kind Kind

	// CLI fields.
	Binary string
	Args   []string
	// Stdin reports that the prompt must be written to standard input.
	Stdin bool

	// OpenAI-compatible fields.
	Endpoint string
	Model    string
	Client   *http.Client
}

// Names lists every selectable reviewer: adapters with a headless launch
// path, then the OpenAI-compatible mode. The endpoint mode is listed even
// when it is not configured, so selecting it can explain what it needs.
func (r Registry) Names() []string {
	return append(adapters.ReviewNames(), OpenAIName)
}

// Resolve maps a reviewer name to its launch. The prompt is embedded in the
// command of a Runner-backed adapter. Resolving never starts a process or
// makes a network request.
func (r Registry) Resolve(name, prompt string) (Launch, error) {
	if name == OpenAIName {
		return r.resolveOpenAI()
	}
	headless, ok := adapters.ReviewLaunchFor(name, prompt)
	if ok {
		return Launch{Name: name, Kind: CLI, Binary: headless.Binary, Args: headless.Args, Stdin: headless.Stdin}, nil
	}
	if _, known := adapters.Lookup(name); known {
		return Launch{}, fmt.Errorf("headless review is not supported for %q; choose %s", name, orList(r.Names()))
	}
	return Launch{}, fmt.Errorf("unknown reviewer %q; choose %s", name, orList(r.Names()))
}

func (r Registry) resolveOpenAI() (Launch, error) {
	if r.config.BaseURL == "" {
		return Launch{}, fmt.Errorf("the %s reviewer has no endpoint: pass --openai-base-url (for example http://127.0.0.1:11434/v1)", OpenAIName)
	}
	if r.config.Model == "" {
		return Launch{}, fmt.Errorf("the %s reviewer has no model: pass --openai-model", OpenAIName)
	}
	endpoint, err := ChatEndpoint(r.config.BaseURL)
	if err != nil {
		return Launch{}, err
	}
	client := r.config.Client
	if client == nil {
		client = DefaultClient()
	}
	return Launch{Name: OpenAIName, Kind: OpenAICompatible, Endpoint: endpoint, Model: r.config.Model, Client: client}, nil
}

// CheckInstalled reports whether a CLI reviewer's program is on PATH. It is
// checked just before launch, not for a --no-launch plan.
func (l Launch) CheckInstalled() error {
	if l.Kind != CLI {
		return nil
	}
	if _, err := exec.LookPath(l.Binary); err != nil {
		return fmt.Errorf("reviewer %q is not installed: %s was not found on PATH", l.Name, l.Binary)
	}
	return nil
}

// orList joins names as "a, b or c".
func orList(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	default:
		return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
	}
}
