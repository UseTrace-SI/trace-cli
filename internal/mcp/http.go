package mcpserver

import (
	"crypto/subtle"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// DefaultMaxHTTPBodyBytes caps incoming Streamable HTTP JSON-RPC bodies at 1 MiB.
const DefaultMaxHTTPBodyBytes int64 = 1 << 20

// DefaultSessionTimeout bounds idle stateful Streamable HTTP sessions so
// abandoned clients cannot leak server memory indefinitely.
const DefaultSessionTimeout = 30 * time.Minute

// HTTPOptions configures the MCP Streamable HTTP transport (compatible with
// MCP 2025-11-25 stateful sessions and 2026-07-28 stateless requests).
type HTTPOptions struct {
	Stateless           bool
	JSONResponse        bool
	AllowRemote         bool
	AuthToken           string
	AllowedOrigins      []string
	MaxRequestBodyBytes int64
	SessionTimeout      time.Duration
}

// ValidateBindAddr enforces the MCP local security requirement that Streamable
// HTTP binds strictly to loopback unless remote access is explicitly enabled
// with a Bearer authentication token.
func ValidateBindAddr(addr string, allowRemote bool, authToken string) error {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return fmt.Errorf("invalid --http listen address %q (want host:port, e.g. 127.0.0.1:8765): %w", addr, err)
	}
	if isLoopbackHost(host) {
		return nil
	}
	if !allowRemote {
		return fmt.Errorf("refusing non-loopback MCP listen address %q without --allow-remote", addr)
	}
	if strings.TrimSpace(authToken) == "" {
		return fmt.Errorf("non-loopback MCP listen address %q requires --auth-token or TRACE_MCP_AUTH_TOKEN", addr)
	}
	return nil
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" {
		return true
	}
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func originAllowed(origin string, extra map[string]bool) bool {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return true
	}
	if extra[origin] {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	return isLoopbackHost(u.Hostname())
}

// NewHTTPHandler serves Trace's read-only MCP tools over Streamable HTTP at
// /mcp with DNS-rebinding Host validation, Origin enforcement, optional Bearer
// authentication and request body size limits.
func NewHTTPHandler(e *engine.Engine, version string, opts HTTPOptions) http.Handler {
	maxBody := opts.MaxRequestBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultMaxHTTPBodyBytes
	}
	sessionTimeout := opts.SessionTimeout
	if sessionTimeout <= 0 {
		sessionTimeout = DefaultSessionTimeout
	}
	streamable := mcp.NewStreamableHTTPHandler(func(_ *http.Request) *mcp.Server {
		return NewWithVersion(e, version)
	}, &mcp.StreamableHTTPOptions{
		Stateless:                    opts.Stateless,
		JSONResponse:                 opts.JSONResponse,
		SessionTimeout:               sessionTimeout,
		MaxRequestBodyBytes:          maxBody,
		PropagateRequestCancellation: true,
		DisableLocalhostProtection:   false,
	})
	allowedOrigins := make(map[string]bool, len(opts.AllowedOrigins))
	for _, o := range opts.AllowedOrigins {
		if o = strings.TrimSpace(o); o != "" {
			allowedOrigins[o] = true
		}
	}
	token := strings.TrimSpace(opts.AuthToken)
	mux := http.NewServeMux()
	mux.Handle("/mcp", streamable)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		// MCP OAuth 2.1 security: never accept bearer tokens in query parameters.
		q := r.URL.Query()
		if q.Has("token") || q.Has("access_token") {
			http.Error(w, "tokens must be sent in the Authorization: Bearer header, not query parameters", http.StatusBadRequest)
			return
		}
		if !opts.AllowRemote {
			reqHost := r.Host
			if hOnly, _, err := net.SplitHostPort(reqHost); err == nil {
				reqHost = hOnly
			}
			if !isLoopbackHost(reqHost) {
				http.Error(w, "forbidden host", http.StatusForbidden)
				return
			}
		}
		if origin := r.Header.Get("Origin"); origin != "" && !originAllowed(origin, allowedOrigins) {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		if token != "" {
			auth := r.Header.Get("Authorization")
			got, ok := strings.CutPrefix(auth, "Bearer ")
			if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
				w.Header().Set("WWW-Authenticate", `Bearer realm="trace-mcp"`)
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}
		if r.URL.Path != "/mcp" {
			http.NotFound(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
