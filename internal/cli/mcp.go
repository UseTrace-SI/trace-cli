package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	mcpserver "github.com/UseTrace-SI/trace-cli/internal/mcp"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"
)

func mcpCommand(repoPath *string, version string) *cobra.Command {
	var httpAddr, authToken string
	var stateless, jsonResponse, allowRemote bool
	var allowedOrigins []string
	cmd := &cobra.Command{Use: "mcp", Short: "Serve read-only Trace tools over MCP stdio", RunE: func(c *cobra.Command, _ []string) error {
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		if httpAddr == "" {
			return mcpserver.NewWithVersion(e, version).Run(context.Background(), &mcp.StdioTransport{})
		}
		if authToken == "" {
			authToken = os.Getenv("TRACE_MCP_AUTH_TOKEN")
		}
		if err := mcpserver.ValidateBindAddr(httpAddr, allowRemote, authToken); err != nil {
			return err
		}
		ln, err := net.Listen("tcp", httpAddr)
		if err != nil {
			return fmt.Errorf("listening for MCP Streamable HTTP: %w", err)
		}
		defer ln.Close()
		srv := &http.Server{
			Handler: mcpserver.NewHTTPHandler(e, version, mcpserver.HTTPOptions{
				Stateless:      stateless,
				JSONResponse:   jsonResponse,
				AllowRemote:    allowRemote,
				AuthToken:      authToken,
				AllowedOrigins: allowedOrigins,
			}),
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      60 * time.Second,
			IdleTimeout:       120 * time.Second,
			MaxHeaderBytes:    64 << 10,
		}
		fmt.Fprintf(c.ErrOrStderr(), "trace mcp serving Streamable HTTP on http://%s/mcp\n", ln.Addr().String())
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serving MCP Streamable HTTP: %w", err)
		}
		return nil
	}}
	cmd.Flags().StringVar(&httpAddr, "http", "", "serve Streamable HTTP on host:port at /mcp (e.g. 127.0.0.1:8765) instead of stdio")
	cmd.Flags().BoolVar(&stateless, "stateless", false, "http: enable stateless MCP 2026-07-28 mode (no Mcp-Session-Id; GET/DELETE return 405)")
	cmd.Flags().BoolVar(&jsonResponse, "json-response", false, "http: return application/json responses instead of text/event-stream")
	cmd.Flags().StringVar(&authToken, "auth-token", "", "http: require Authorization: Bearer <token> (or set TRACE_MCP_AUTH_TOKEN)")
	cmd.Flags().StringSliceVar(&allowedOrigins, "allowed-origin", nil, "http: additional allowed Origin headers beyond localhost")
	cmd.Flags().BoolVar(&allowRemote, "allow-remote", false, "http: permit non-loopback bind address (requires --auth-token)")
	return cmd
}
