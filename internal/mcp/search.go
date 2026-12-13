package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/historysearch"
	"github.com/UseTrace-SI/trace-cli/internal/search"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// UnifiedSearchInput is the MCP `search` tool's input.
type UnifiedSearchInput struct {
	Query  string `json:"query"`
	Source string `json:"source,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// UnifiedSearchOutput adds the MCP content-trust marker to the unified schema.
type UnifiedSearchOutput struct {
	search.Output
	ContentTrust string `json:"content_trust,omitempty"`
}

func registerSearchTool(s *mcp.Server, e *engine.Engine) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "search",
		Description: "Search recorded history, saved memories and the code map in one call. source selects history, memory, code or all (default); each source reports ok, unavailable or error. search_history is the history-only alias." + untrustedNotice,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in UnifiedSearchInput) (*mcp.CallToolResult, UnifiedSearchOutput, error) {
		if strings.TrimSpace(in.Query) == "" {
			return nil, UnifiedSearchOutput{}, fmt.Errorf("query is required")
		}
		sources, err := search.ParseSources(in.Source)
		if err != nil {
			return nil, UnifiedSearchOutput{}, err
		}
		limit := capLimit(in.Limit)
		out := search.Output{Query: in.Query}
		if search.Contains(sources, search.History) {
			hits, err := historysearch.Search(e.DB.DB, historysearch.Options{Query: in.Query, Limit: limit})
			if err != nil {
				out.Set(search.History, search.Error(e.Redactor.Text(err.Error())))
			} else {
				for i := range hits {
					hits[i].Prompt = e.Redactor.Text(hits[i].Prompt)
					hits[i].Snippet = e.Redactor.Text(hits[i].Snippet)
				}
				out.Set(search.History, search.OK(search.FromHistory(hits)))
			}
		}
		for _, name := range []string{search.Memory, search.Code} {
			if !search.Contains(sources, name) {
				continue
			}
			if name == search.Memory {
				out.Set(name, search.MemorySource(ctx, e.Root, in.Query, limit))
			} else {
				out.Set(name, search.CodeSource(ctx, e.Root, in.Query, limit))
			}
		}
		return nil, UnifiedSearchOutput{Output: out, ContentTrust: ContentTrust}, nil
	})
}
