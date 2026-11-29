package cli

import (
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/UseTrace-SI/trace-cli/internal/syncclient"
	"github.com/spf13/cobra"
)

func apiCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var endpoint, remote, method, to string
	cmd := &cobra.Command{Use: "api <path>", Short: "Make an authenticated request to the Trace platform (like gh api)", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
		if endpoint == "" {
			endpoint = defaultSyncEndpoint
		}
		if to == "cell" {
			endpoint = os.Getenv("TRACE_CELL_ENDPOINT")
			if endpoint == "" {
				endpoint = defaultSyncEndpoint
			}
		}
		if method == "" {
			method = http.MethodGet
		}
		url := endpoint + args[0]
		req, err := http.NewRequest(method, url, nil)
		if err != nil {
			return err
		}
		if remote != "" {
			if creds, err := syncclient.LoadCredentials(remote); err == nil && creds.AccessToken != "" {
				req.Header.Set("Authorization", "Bearer "+creds.AccessToken)
			}
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode >= 400 {
			return fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(b))
		}
		os.Stdout.Write(b)
		if len(b) > 0 && b[len(b)-1] != '\n' {
			fmt.Println()
		}
		return nil
	}}
	cmd.Flags().StringVar(&endpoint, "endpoint", "", "platform endpoint (default https://usetrace.si)")
	cmd.Flags().StringVar(&to, "to", "core", "target host: core (control plane) or cell (data cell, TRACE_CELL_ENDPOINT)")
	cmd.Flags().StringVar(&remote, "remote", "", "saved connection remote for auth token")
	cmd.Flags().StringVar(&method, "method", "GET", "HTTP method")
	_ = repoPath
	_ = jsonOutput
	return cmd
}