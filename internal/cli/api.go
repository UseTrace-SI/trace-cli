package cli

import (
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
	var endpoint, remote, method, to string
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
		if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
			return fmt.Errorf("path must start with a single '/'")
		}
		target := *base
		target.Path = strings.TrimSuffix(base.Path, "/") + path
		target.RawQuery = ""

		req, err := http.NewRequest(method, target.String(), nil)
		if err != nil {
			return err
		}
		if remote != "" {
			if creds, err := syncclient.LoadCredentials(remote); err == nil && creds.AccessToken != "" {
				req.Header.Set("Authorization", "Bearer "+creds.AccessToken)
			}
		}
		client := &http.Client{Timeout: 15 * time.Second}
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
		if resp.StatusCode >= 400 {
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
	_ = repoPath
	_ = jsonOutput
	return cmd
}
