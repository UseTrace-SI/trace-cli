// Package otel exports local Trace sessions, turns and tool executions as
// OpenTelemetry OTLP/HTTP JSON traces following the OpenTelemetry GenAI and
// VCS semantic conventions, and builds hierarchical subagent execution trees.
package otel

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/repo"
)

const endpointFile = "otlp-endpoint"

// Endpoint returns the repository's configured opt-in OTLP endpoint, or "".
func Endpoint(root string) string {
	b, err := os.ReadFile(filepath.Join(repo.TraceDir(root), endpointFile))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// SetEndpoint persists or clears the repository's opt-in OTLP endpoint.
func SetEndpoint(root, raw string) error {
	p := filepath.Join(repo.TraceDir(root), endpointFile)
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "off") {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	normalized, err := ValidateEndpoint(raw)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(normalized+"\n"), 0600)
}

// ValidateEndpoint checks that raw is a plain HTTP(S) URL without embedded
// credentials and returns the normalized endpoint string.
func ValidateEndpoint(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("invalid OTLP endpoint: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("OTLP endpoint must be an http:// or https:// URL")
	}
	if u.User != nil {
		return "", fmt.Errorf("OTLP endpoint must not embed credentials; use OTEL_EXPORTER_OTLP_HEADERS instead")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// ResolveTracesURL returns the target POST /v1/traces URL from (in precedence
// order) an explicit flag, OTEL_EXPORTER_OTLP_TRACES_ENDPOINT,
// OTEL_EXPORTER_OTLP_ENDPOINT, or the repository's opt-in .trace/otlp-endpoint.
func ResolveTracesURL(root, flagEndpoint string) (string, error) {
	if s := strings.TrimSpace(flagEndpoint); s != "" {
		return normalizeTracesURL(s, true)
	}
	if s := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT")); s != "" {
		return normalizeTracesURL(s, false)
	}
	if s := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")); s != "" {
		return normalizeTracesURL(s, true)
	}
	if root != "" {
		if s := Endpoint(root); s != "" {
			return normalizeTracesURL(s, true)
		}
	}
	return "", nil
}

func normalizeTracesURL(raw string, appendSuffix bool) (string, error) {
	norm, err := ValidateEndpoint(raw)
	if err != nil {
		return "", err
	}
	if appendSuffix && !strings.HasSuffix(norm, "/v1/traces") {
		return norm + "/v1/traces", nil
	}
	return norm, nil
}

// ParseHeaders parses an OTEL_EXPORTER_OTLP_HEADERS comma-separated "k=v" list.
func ParseHeaders(raw string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" {
			if decoded, err := url.QueryUnescape(v); err == nil {
				v = decoded
			}
			out[k] = v
		}
	}
	return out
}
