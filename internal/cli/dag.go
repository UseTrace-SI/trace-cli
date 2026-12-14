package cli

import (
	"encoding/json"
	"fmt"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/spf13/cobra"
)

func shortOpID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func dagCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var limit int
	cmd := &cobra.Command{Use: "dag", Short: "Show the causal graph of edits (parent pointers)", RunE: func(c *cobra.Command, _ []string) error {
		if limit < 0 {
			return fmt.Errorf("limit must not be negative")
		}
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		type node struct {
			ID       string   `json:"id"`
			Path     string   `json:"path"`
			Kind     string   `json:"kind"`
			Source   string   `json:"source"`
			Parent   string   `json:"parent,omitempty"`
			Children []string `json:"children,omitempty"`
		}
		q := "SELECT id,path,kind,source,COALESCE(parent_op_id,'') FROM ops ORDER BY at ASC, id ASC"
		var args []any
		if limit > 0 {
			q += " LIMIT ?"
			args = append(args, limit)
		}
		rows, err := e.DB.Query(q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		nodes := map[string]*node{}
		var order []string
		for rows.Next() {
			var n node
			if err := rows.Scan(&n.ID, &n.Path, &n.Kind, &n.Source, &n.Parent); err != nil {
				return err
			}
			nodes[n.ID] = &n
			order = append(order, n.ID)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range order {
			if n := nodes[id]; n.Parent != "" {
				if p, ok := nodes[n.Parent]; ok {
					p.Children = append(p.Children, id)
				}
			}
		}
		out := make([]*node, 0, len(order))
		for _, id := range order {
			out = append(out, nodes[id])
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(out)
		}
		for _, n := range out {
			indent := ""
			if n.Parent != "" {
				indent = "  "
			}
			fmt.Fprintf(c.OutOrStdout(), "%s%s %s %s", indent, shortOpID(n.ID), n.Source, n.Path)
			if n.Parent != "" {
				fmt.Fprintf(c.OutOrStdout(), " (parent %s)", shortOpID(n.Parent))
			}
			fmt.Fprintln(c.OutOrStdout())
		}
		return nil
	}}
	cmd.Flags().IntVar(&limit, "limit", 500, "maximum operations to show (0 for all)")
	return cmd
}
