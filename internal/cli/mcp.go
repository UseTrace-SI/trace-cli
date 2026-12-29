package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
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
		e, err := engine.OpenReadOnly(root)
		if err != nil {
			return err
		}
		defer e.Close()
		sigCtx, stop := signal.NotifyContext(c.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if httpAddr == "" {
			err := mcpserver.NewWithVersion(e, version).Run(sigCtx, &mcp.StdioTransport{})
			if errors.Is(err, context.Canceled) {
				return nil
			}
			return err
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
		// Omit WriteTimeout because Streamable HTTP serves long-lived SSE
		// event streams on GET /mcp.
		srv := &http.Server{
			Handler: mcpserver.NewHTTPHandler(e, version, mcpserver.HTTPOptions{
				Stateless:      stateless,
				JSONResponse:   jsonResponse,
				AllowRemote:    allowRemote,
				AuthToken:      authToken,
				AllowedOrigins: allowedOrigins,
			}),
			BaseContext:       func(net.Listener) context.Context { return sigCtx },
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       30 * time.Second,
			IdleTimeout:       120 * time.Second,
			MaxHeaderBytes:    64 << 10,
		}
		fmt.Fprintf(c.ErrOrStderr(), "trace mcp serving Streamable HTTP on http://%s/mcp\n", ln.Addr().String())
		shutdownDone := make(chan struct{})
		go func() {
			defer close(shutdownDone)
			<-sigCtx.Done()
			shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = srv.Shutdown(shutCtx)
		}()
		serveErr := srv.Serve(ln)
		stop()
		<-shutdownDone
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return fmt.Errorf("serving MCP Streamable HTTP: %w", serveErr)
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
