package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxCompanionToolBytes = 512 << 10

func companionBinary(name string) (string, error) {
	if self, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(self), name)
		if info, stErr := os.Stat(candidate); stErr == nil && !info.IsDir() && info.Mode()&0111 != 0 {
			return candidate, nil
		}
	}
	return exec.LookPath(name)
}

func runCompanionReadOnly(ctx context.Context, root, binary string, args ...string) ([]byte, error) {
	bin, err := companionBinary(binary)
	if err != nil {
		return nil, fmt.Errorf("%s not installed", binary)
	}
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(tctx, bin, args...)
	cmd.Dir = root
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &stdout, remaining: maxCompanionToolBytes}
	cmd.Stderr = &limitedWriter{w: &stderr, remaining: 4096}
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, errors.New(msg)
	}
	return stdout.Bytes(), nil
}

type limitedWriter struct {
	w         io.Writer
	remaining int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.remaining <= 0 {
		return len(p), nil
	}
	if len(p) > l.remaining {
		p = p[:l.remaining]
	}
	n, err := l.w.Write(p)
	l.remaining -= n
	return len(p), err
}

func registerCompanionGatewayTools(s *mcp.Server, e *engine.Engine) {
	type CompanionResult struct {
		Status string `json:"status"`
		Data   any    `json:"data,omitempty"`
		Text   string `json:"text,omitempty"`
		Error  string `json:"error,omitempty"`
	}

	mcp.AddTool(s, &mcp.Tool{
		Name:        "brain_check_stale",
		Description: "Cross-check Trace Brain temporal facts against Trace Graph for stale symbols and prompt-injection warnings (read-only)",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in struct {
		Scope string `json:"scope,omitempty"`
		Limit int    `json:"limit,omitempty"`
	}) (*mcp.CallToolResult, CompanionResult, error) {
		brainDB := companions.DBPath(e.Root, "brain")
		graphDB := companions.DBPath(e.Root, "graph")
		if _, err := os.Stat(brainDB); err != nil {
			return nil, CompanionResult{Status: "missing_index", Error: "trace-brain database not initialized"}, nil
		}
		args := []string{"--db", brainDB, "facts"}
		if strings.TrimSpace(in.Scope) != "" {
			args = append(args, "--scope", strings.TrimSpace(in.Scope))
		}
		args = append(args, "check-stale", "--graph-db", graphDB, "--json")
		if in.Limit > 0 && in.Limit <= 100 {
			args = append(args, "--limit", strconv.Itoa(in.Limit))
		}
		raw, err := runCompanionReadOnly(ctx, e.Root, "trace-brain", args...)
		if err != nil {
			return nil, CompanionResult{Status: "unavailable", Error: e.Redactor.Text(err.Error())}, nil
		}
		redacted := e.Redactor.Text(string(raw))
		var parsed any
		if json.Unmarshal([]byte(redacted), &parsed) == nil {
			return nil, CompanionResult{Status: "ready", Data: parsed}, nil
		}
		return nil, CompanionResult{Status: "ready", Text: redacted}, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "brain_export_markdown",
		Description: "Export redacted Trace Brain memories and active temporal facts as Markdown (optional Obsidian wikilinks; read-only)",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in struct {
		Scope     string `json:"scope,omitempty"`
		Wikilinks bool   `json:"wikilinks,omitempty"`
		Limit     int    `json:"limit,omitempty"`
	}) (*mcp.CallToolResult, CompanionResult, error) {
		brainDB := companions.DBPath(e.Root, "brain")
		if _, err := os.Stat(brainDB); err != nil {
			return nil, CompanionResult{Status: "missing_index", Error: "trace-brain database not initialized"}, nil
		}
		args := []string{"--db", brainDB, "export", "--format", "md"}
		if strings.TrimSpace(in.Scope) != "" {
			args = append(args, "--scope", strings.TrimSpace(in.Scope))
		}
		if in.Wikilinks {
			args = append(args, "--wikilinks")
		}
		if in.Limit > 0 && in.Limit <= 500 {
			args = append(args, "--limit", strconv.Itoa(in.Limit))
		}
		raw, err := runCompanionReadOnly(ctx, e.Root, "trace-brain", args...)
		if err != nil {
			return nil, CompanionResult{Status: "unavailable", Error: e.Redactor.Text(err.Error())}, nil
		}
		return nil, CompanionResult{Status: "ready", Text: e.Redactor.Text(string(raw))}, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "graph_report",
		Description: "Return structured Trace Graph architecture summary (symbol breakdown, hotspot files, most-connected symbols, call edges; read-only)",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in struct {
		Top int `json:"top,omitempty"`
	}) (*mcp.CallToolResult, CompanionResult, error) {
		graphDB := companions.DBPath(e.Root, "graph")
		if _, err := os.Stat(graphDB); err != nil {
			return nil, CompanionResult{Status: "missing_index", Error: "trace-graph index not built yet"}, nil
		}
		top := in.Top
		if top <= 0 || top > 50 {
			top = 15
		}
		raw, err := runCompanionReadOnly(ctx, e.Root, "trace-graph",
			"--db", graphDB, "--repo", e.Root, "report", "--format", "md", "--top", strconv.Itoa(top), "--json")
		if err != nil {
			return nil, CompanionResult{Status: "unavailable", Error: e.Redactor.Text(err.Error())}, nil
		}
		redacted := e.Redactor.Text(string(raw))
		var parsed any
		if json.Unmarshal([]byte(redacted), &parsed) == nil {
			return nil, CompanionResult{Status: "ready", Data: parsed}, nil
		}
		return nil, CompanionResult{Status: "ready", Text: redacted}, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "graph_impact",
		Description: "Trace transitive callers or callees of a symbol via Trace Graph for safe refactoring (read-only)",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in struct {
		Symbol    string `json:"symbol"`
		Direction string `json:"direction,omitempty"`
		Depth     int    `json:"depth,omitempty"`
	}) (*mcp.CallToolResult, CompanionResult, error) {
		symbol := strings.TrimSpace(in.Symbol)
		if symbol == "" || len(symbol) > 512 {
			return nil, CompanionResult{}, fmt.Errorf("symbol must be 1-512 characters")
		}
		graphDB := companions.DBPath(e.Root, "graph")
		if _, err := os.Stat(graphDB); err != nil {
			return nil, CompanionResult{Status: "missing_index", Error: "trace-graph index not built yet"}, nil
		}
		args := []string{"--db", graphDB, "--repo", e.Root, "impact", symbol, "--json"}
		if in.Direction == "callers" || in.Direction == "callees" {
			args = append(args, "--direction", in.Direction)
		}
		if in.Depth > 0 && in.Depth <= 10 {
			args = append(args, "--depth", strconv.Itoa(in.Depth))
		}
		raw, err := runCompanionReadOnly(ctx, e.Root, "trace-graph", args...)
		if err != nil {
			return nil, CompanionResult{Status: "unavailable", Error: e.Redactor.Text(err.Error())}, nil
		}
		redacted := e.Redactor.Text(string(raw))
		var parsed any
		if json.Unmarshal([]byte(redacted), &parsed) == nil {
			return nil, CompanionResult{Status: "ready", Data: parsed}, nil
		}
		return nil, CompanionResult{Status: "ready", Text: redacted}, nil
	})
}
