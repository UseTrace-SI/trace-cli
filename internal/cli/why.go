package cli

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/explain"
	"github.com/spf13/cobra"
)

type whyResult struct {
	Revision string `json:"revision,omitempty"`
	Step     int64  `json:"step,omitempty"`
	// TurnID names the turn in every checkout; Step only in this one.
	TurnID    string `json:"turn_id,omitempty"`
	Agent     string `json:"agent"`
	Model     string `json:"model,omitempty"`
	Time      int64  `json:"time"`
	Prompt    string `json:"prompt,omitempty"`
	Intent    string `json:"intent,omitempty"`
	Reasoning string `json:"reasoning,omitempty"`
	// Commit is the commit that currently contains the line; OriginCommit
	// is where it was first committed when Git rewrites moved it since.
	Commit       string `json:"commit,omitempty"`
	OriginCommit string `json:"origin_commit,omitempty"`
	// OriginalPath is the file's name when the line was written, if it has
	// been renamed since.
	OriginalPath string `json:"original_path,omitempty"`
	Symbol       string `json:"symbol,omitempty"`
	Message      string `json:"message,omitempty"`
	// Confidence is exact, normalized (matched ignoring formatting),
	// inferred (matched by content to another commit, or by when the line
	// changed) or uncertain. Evidence says how the change was tied to its
	// author, and Candidates who else could have made it.
	Confidence   string                      `json:"confidence"`
	Evidence     attribution.Evidence        `json:"evidence,omitempty"`
	Candidates   []attribution.Candidate     `json:"candidates,omitempty"`
	RewriteChain []attribution.Rewrite       `json:"rewrite_chain,omitempty"`
	Messages     []whyMessage                `json:"messages,omitempty"`
	MoreMessages bool                        `json:"more_messages,omitempty"`
	Imported     *attribution.ImportedOrigin `json:"imported,omitempty"`
}

func newWhyResult(origin attribution.Origin) whyResult {
	return whyResult{Step: origin.Step, TurnID: origin.Turn(), Agent: origin.Agent, Model: origin.Model, Time: origin.Time, Prompt: origin.Prompt,
		Intent: origin.Intent(), Reasoning: origin.Reasoning, Commit: origin.Commit, OriginCommit: origin.OriginCommit, OriginalPath: origin.Path, Symbol: origin.Symbol,
		Message: origin.Message, Confidence: string(origin.Confidence), Evidence: origin.Evidence, Candidates: origin.Candidates,
		RewriteChain: origin.Rewrites, Imported: origin.Imported}
}

type whyMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	At      int64  `json:"at"`
}

func whyCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var all bool
	var messages bool
	var imported bool
	var revisionRef string
	cmd := &cobra.Command{Use: "why <file>:<line>", Short: "Show which prompt, agent and step wrote a line", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
		target, err := explain.ParseTarget(args[0])
		if err != nil {
			return err
		}
		if target.Link != nil {
			return fmt.Errorf("why takes FILE:LINE; `trace explain` also reads the address of a line on GitHub")
		}
		if c.Flags().Changed("rev") && (revisionRef == "" || all) {
			return fmt.Errorf("--rev requires a commit and cannot be combined with --all")
		}
		src, err := openAttribution(c.Context(), *repoPath, c.ErrOrStderr())
		if err != nil {
			return err
		}
		defer src.Close()
		target.Rev = revisionRef
		place, err := explain.Find(c.Context(), src.Root, currentDir(), target)
		if err != nil {
			return err
		}
		if imported {
			src.Notes |= attribution.Imported
		}
		origins, err := src.At(place, all)
		if err != nil {
			return err
		}
		results := make([]whyResult, 0, len(origins))
		for _, origin := range origins {
			result := newWhyResult(origin)
			result.Revision = place.Revision
			results = append(results, result)
		}
		if messages {
			for i := range results {
				if results[i].Step < 1 {
					continue
				}
				var err error
				results[i].Messages, results[i].MoreMessages, err = whyMessages(src.Engine, results[i].Step)
				if err != nil {
					return err
				}
			}
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(results)
		}
		if place.Revision != "" {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "Revision: %s\n", place.Revision); err != nil {
				return err
			}
		}
		for _, r := range results {
			if r.Symbol != "" {
				if _, err := fmt.Fprintf(c.OutOrStdout(), "Symbol: %s\n", r.Symbol); err != nil {
					return err
				}
			}
			if err := printProvenance(c.OutOrStdout(), r); err != nil {
				return err
			}
			if h := r.Imported; h != nil {
				name := explain.SourceName(h.Source)
				if sig := explain.Signature(h); sig != "" {
					name += " (" + sig + ")"
				}
				if h.CarriedFrom != "" {
					name += ", carried from " + shortSHA(h.CarriedFrom) + " (inferred)"
				}
				if h.Evidence != "" {
					name += ", inferred: " + cmp.Or(attribution.Evidence(h.Evidence).Reason(), "the note gives no known reason")
				}
				if _, err := fmt.Fprintf(c.OutOrStdout(), "Imported %s: %s · %q:%d at %s · session %s\n",
					name, importedLabel(h), h.Path, h.Line, shortSHA(h.Commit), h.Session); err != nil {
					return err
				}
				if h.Intent != "" && r.Step == 0 {
					if _, err := fmt.Fprintf(c.OutOrStdout(), "Intent: %s\n", h.Intent); err != nil {
						return err
					}
				}
			}
			if r.Step > 0 {
				if _, err := fmt.Fprintf(c.OutOrStdout(), "Step %d: %s — %s\n", r.Step, r.Agent, cmp.Or(r.Prompt, noPrompt)); err != nil {
					return err
				}
				for _, message := range r.Messages {
					if _, err := fmt.Fprintf(c.OutOrStdout(), "  [%s] %s\n", message.Role, message.Content); err != nil {
						return err
					}
				}
				if r.MoreMessages {
					if _, err := fmt.Fprintf(c.OutOrStdout(), "  More: trace messages --step %d --offset 20\n", r.Step); err != nil {
						return err
					}
				}
			} else {
				if _, err := fmt.Fprintln(c.OutOrStdout(), r.Message); err != nil {
					return err
				}
				for _, candidate := range r.Candidates {
					if _, err := fmt.Fprintf(c.OutOrStdout(), "  possibly: %s\n", candidateLabel(candidate)); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}}
	cmd.Flags().BoolVar(&all, "all", false, "show all matching edits")
	cmd.Flags().BoolVar(&messages, "messages", false, "include up to 20 messages from the matching turn")
	cmd.Flags().BoolVar(&imported, "with-imported", false, "show matching authorship from imported Git AI notes and Agent Trace records")
	cmd.Flags().StringVar(&revisionRef, "rev", "", "explain the exact line in a local Git commit")
	return cmd
}

func whyMessages(e *engine.Engine, step int64) ([]whyMessage, bool, error) {
	rows, err := e.DB.Query(`SELECT m.role,COALESCE(m.content,''),m.at FROM messages m
		JOIN keyframes k ON k.turn_id=m.turn_id WHERE k.seq=? ORDER BY m.at,m.rowid LIMIT 21`, step)
	if err != nil {
		return nil, false, fmt.Errorf("finding step messages: %w", err)
	}
	defer rows.Close()
	messages := make([]whyMessage, 0)
	for rows.Next() {
		var message whyMessage
		if err := rows.Scan(&message.Role, &message.Content, &message.At); err != nil {
			return nil, false, fmt.Errorf("reading step message: %w", err)
		}
		messages = append(messages, message)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("reading step messages: %w", err)
	}
	if len(messages) > 20 {
		return messages[:20], true, nil
	}
	return messages, false, nil
}

// printProvenance reports where a committed line has been since it was
// written: its commit, the rewrites that carried it there and how closely it
// matched.
func printProvenance(out io.Writer, r whyResult) error {
	if r.Model != "" {
		if _, err := fmt.Fprintf(out, "Model: %s\n", r.Model); err != nil {
			return err
		}
	}
	if r.TurnID != "" {
		if _, err := fmt.Fprintf(out, "Turn: %s\n", attribution.TurnURL(r.TurnID)); err != nil {
			return err
		}
	}
	if r.Commit != "" {
		line := "Commit: " + shortSHA(r.Commit)
		if len(r.RewriteChain) > 0 {
			chain := shortSHA(r.RewriteChain[0].From)
			for _, rewrite := range r.RewriteChain {
				chain += " -> " + shortSHA(rewrite.To) + " (" + rewrite.Kind + ")"
			}
			line += ", rewritten " + chain
		}
		if _, err := fmt.Fprintln(out, line); err != nil {
			return err
		}
	}
	if r.OriginalPath != "" {
		if _, err := fmt.Fprintf(out, "Written in: %s (renamed since)\n", r.OriginalPath); err != nil {
			return err
		}
	}
	if r.Confidence != "" && r.Confidence != string(attribution.Exact) && r.Confidence != string(attribution.Uncertain) {
		confidence := r.Confidence
		if r.Evidence.Inferred() {
			confidence += " (" + r.Message + ")"
		}
		_, err := fmt.Fprintf(out, "Confidence: %s\n", confidence)
		return err
	}
	return nil
}

// candidateLabel names a turn that could have made a change.
func candidateLabel(c attribution.Candidate) string {
	label := cmp.Or(c.Agent, "an agent turn")
	if c.Step > 0 {
		label += fmt.Sprintf(" step %d", c.Step)
	}
	return label + ", " + attribution.TurnURL(c.TurnID)
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
