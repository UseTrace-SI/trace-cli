package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/syncclient"
	"github.com/spf13/cobra"
)

const apiMaxResponseBytes = 1 << 20 // 1 MiB

var apiAllowedMethods = map[string]bool{
	http.MethodGet: true, http.MethodPost: true, http.MethodPut: true,
	http.MethodPatch: true, http.MethodDelete: true, http.MethodHead: true,
}

func apiCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var endpoint, remote, method, to, input string
	cmd := &cobra.Command{Use: "api <path>", Short: "Make an authenticated request to the Trace platform (like gh api)", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
		if endpoint == "" {
			if to == "cell" {
				endpoint = os.Getenv("TRACE_CELL_ENDPOINT")
				if endpoint == "" {
					return fmt.Errorf("--to cell requires TRACE_CELL_ENDPOINT (or --endpoint)")
				}
			} else {
				endpoint = defaultSyncEndpoint
			}
		}
		base, err := url.Parse(endpoint)
		if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
			return fmt.Errorf("invalid endpoint %q", endpoint)
		}
		method = strings.ToUpper(method)
		if !apiAllowedMethods[method] {
			return fmt.Errorf("unsupported HTTP method %q", method)
		}
		path := args[0]
		parsedPath, err := url.Parse(path)
		if err != nil || parsedPath.Scheme != "" || parsedPath.Host != "" || parsedPath.User != nil || parsedPath.Fragment != "" ||
			!strings.HasPrefix(parsedPath.Path, "/") || strings.HasPrefix(parsedPath.Path, "//") {
			return fmt.Errorf("path must start with a single '/'")
		}
		target := *base
		target.Path = strings.TrimSuffix(base.Path, "/") + parsedPath.Path
		target.RawQuery = parsedPath.RawQuery

		if input != "" || remote != "" {
			if base.User != nil || base.RawQuery != "" || base.Fragment != "" ||
				(base.Scheme != "https" && base.Hostname() != "localhost" && base.Hostname() != "127.0.0.1" && base.Hostname() != "::1") {
				return fmt.Errorf("authenticated or --input request requires an HTTPS endpoint or loopback HTTP without URL credentials, query or fragment")
			}
		}

		var data []byte
		if input != "" {
			if method != http.MethodPost && method != http.MethodPut && method != http.MethodPatch {
				return fmt.Errorf("--input requires POST, PUT or PATCH")
			}
			reader := c.InOrStdin()
			if input != "-" {
				f, err := os.Open(input)
				if err != nil {
					return fmt.Errorf("opening request body: %w", err)
				}
				defer f.Close()
				reader = f
			}
			data, err = io.ReadAll(io.LimitReader(reader, apiMaxResponseBytes+1))
			if err != nil {
				return fmt.Errorf("reading request body: %w", err)
			}
			if len(data) > apiMaxResponseBytes || !json.Valid(data) {
				return fmt.Errorf("request body must be valid JSON of at most %d bytes", apiMaxResponseBytes)
			}
		}
		req, err := http.NewRequestWithContext(c.Context(), method, target.String(), bytes.NewReader(data))
		if err != nil {
			return err
		}
		if input != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if remote != "" {
			config := syncclient.Config{Endpoint: endpoint, Remote: strings.ToLower(remote), Mode: "team"}
			creds, err := syncclient.LoadCredentials(config.CredentialKey())
			if err != nil {
				return fmt.Errorf("loading connection for %q: %w", remote, err)
			}
			if creds.AccessToken != "" {
				req.Header.Set("Authorization", "Bearer "+creds.AccessToken)
			}
		} else if root, err := initializedRoot(*repoPath); err == nil {
			if cfg, err := readSyncConfig(root); err == nil && strings.TrimRight(cfg.Endpoint, "/") == strings.TrimRight(endpoint, "/") {
				if provider, err := syncTokenProvider(cfg); err == nil {
					if tok, err := provider(c.Context()); err == nil && tok != "" {
						req.Header.Set("Authorization", "Bearer "+tok)
					}
				}
			}
		}
		hasAuth := req.Header.Get("Authorization") != ""
		client := &http.Client{Timeout: 60 * time.Second}
		if input != "" || remote != "" || hasAuth {
			client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, apiMaxResponseBytes+1))
		if err != nil {
			return err
		}
		if len(b) > apiMaxResponseBytes {
			return fmt.Errorf("response exceeds %d bytes", apiMaxResponseBytes)
		}
		if resp.StatusCode >= 400 || ((input != "" || remote != "" || hasAuth) && resp.StatusCode >= 300) {
			return fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(b))
		}
		if _, err := c.OutOrStdout().Write(b); err != nil {
			return err
		}
		if len(b) > 0 && b[len(b)-1] != '\n' {
			_, err = fmt.Fprintln(c.OutOrStdout())
		}
		return err
	}}
	cmd.Flags().StringVar(&endpoint, "endpoint", "", "platform endpoint (default https://usetrace.si)")
	cmd.Flags().StringVar(&to, "to", "core", "target host: core (control plane) or cell (TRACE_CELL_ENDPOINT)")
	cmd.Flags().StringVar(&remote, "remote", "", "saved connection remote for auth token")
	cmd.Flags().StringVar(&method, "method", "GET", "HTTP method (GET/POST/PUT/PATCH/DELETE/HEAD)")
	cmd.Flags().StringVar(&input, "input", "", "read a JSON request body from a file or - for stdin")
	_ = repoPath
	_ = jsonOutput
	return cmd
}
