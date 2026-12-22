package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/interop"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/spf13/cobra"
)

type blameLine struct {
	Line         int                         `json:"line"`
	Agent        string                      `json:"agent"`
	Model        string                      `json:"model,omitempty"`
	Step         int64                       `json:"step,omitempty"`
	TurnID       string                      `json:"turn_id,omitempty"`
	Intent       string                      `json:"intent,omitempty"`
	Time         int64                       `json:"time,omitempty"`
	Commit       string                      `json:"commit,omitempty"`
	OriginCommit string                      `json:"origin_commit,omitempty"`
	OriginalPath string                      `json:"original_path,omitempty"`
	Confidence   string                      `json:"confidence"`
	Evidence     attribution.Evidence        `json:"evidence,omitempty"`
	Candidates   []attribution.Candidate     `json:"candidates,omitempty"`
	RewriteChain []attribution.Rewrite       `json:"rewrite_chain,omitempty"`
	Message      string                      `json:"message,omitempty"`
	Imported     *attribution.ImportedOrigin `json:"imported,omitempty"`
}

type blameReport struct {
	File    string         `json:"file"`
	Lines   []blameLine    `json:"lines"`
	Summary map[string]int `json:"summary"`
}

func blameCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var imported bool
	cmd := &cobra.Command{Use: "blame <file>", Short: "Show who wrote each line of a file", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
		src, err := openAttribution(c.Context(), *repoPath, c.ErrOrStderr())
		if err != nil {
			return err
		}
		defer src.Close()
		root, e := src.root, src.engine
		file, err := attribution.ResolvePath(root, args[0])
		if err != nil {
			return err
		}
		excluded, err := manifest.CaptureExcluded(root, file)
		if err != nil {
			return fmt.Errorf("reading path exclusions: %w", err)
		}
		if excluded {
			return fmt.Errorf("file is excluded from Trace")
		}
		f, err := os.Open(filepath.Join(root, filepath.FromSlash(file)))
		if err != nil {
			return fmt.Errorf("reading file: %w", err)
		}
		b, err := io.ReadAll(io.LimitReader(f, attribution.MaxTextBytes+1))
		if err := errors.Join(err, f.Close()); err != nil {
			return fmt.Errorf("reading file: %w", err)
		}
		if len(b) > attribution.MaxTextBytes {
			return fmt.Errorf("file is larger than %d bytes", attribution.MaxTextBytes)
		}
		current := string(b)
		var text []string
		if current != "" {
			text = strings.Split(strings.TrimSuffix(current, "\n"), "\n")
		}
		lines := make([]int, len(text))
		for i := range lines {
			lines[i] = i + 1
		}
		notes := src.notes
		if imported {
			notes |= attribution.Imported
		}
		origins, err := attribution.ExplainLinesFrom(e.DB, e.Blobs, root, file, current, lines, false, notes)
		if err != nil {
			return err
		}
		report := blameReport{File: file, Lines: make([]blameLine, 0, len(lines)), Summary: map[string]int{}}
		for i, line := range origins {
			origin := src.origin(line[len(line)-1])
			report.Lines = append(report.Lines, blameLine{Line: i + 1, Agent: origin.Agent, Model: origin.Model, Step: origin.Step, TurnID: origin.Turn(), Time: origin.Time,
				Intent: origin.Intent(), Commit: origin.Commit, OriginCommit: origin.OriginCommit, OriginalPath: origin.Path, Confidence: string(origin.Confidence),
				Evidence: origin.Evidence, Candidates: origin.Candidates, RewriteChain: origin.Rewrites, Message: origin.Message, Imported: origin.Imported})
			report.Summary[origin.Agent]++
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(report)
		}
		for i, line := range report.Lines {
			label := line.Agent
			if line.Step > 0 {
				label = fmt.Sprintf("%s #%d", line.Agent, line.Step)
			}
			evidence := line.Confidence
			spokenEvidence := "confidence " + evidence
			if line.Imported != nil {
				label = importedLabel(line.Imported)
				evidence = "git-ai note"
				if line.Imported.Source == interop.SourceAgentTrace {
					evidence = "agent trace"
				}
				if line.Imported.Source == interop.SourceTraceNotes {
					// The model is in --json and `trace why`; the agent fits the column.
					// Only a note a trusted key signed reads as a plain note.
					label, evidence = line.Imported.Contributor, "trace note"
					if line.Imported.CarriedFrom != "" {
						evidence = "carried"
					}
					if line.Imported.Evidence != "" {
						evidence = "inferred"
					}
					if line.Imported.Signature != "valid" {
						evidence = "unverified"
					}
					if line.Imported.Tool != "" {
						label = line.Imported.Tool
					}
				}
				spokenEvidence = "source " + importedSourceName(line.Imported.Source)
				if sig := signatureLabel(line.Imported); sig != "" {
					spokenEvidence += ", " + sig
				}
				if line.Imported.CarriedFrom != "" {
					spokenEvidence += ", carried from commit " + shortSHA(line.Imported.CarriedFrom)
				}
				if line.Imported.Evidence != "" {
					spokenEvidence += ", inferred"
				}
			}
			commit := "working"
			if line.Commit != "" {
				commit = line.Commit[:min(8, len(line.Commit))]
				if len(line.RewriteChain) > 0 {
					commit += "*"
				}
			}
			if accessible() {
				if _, err := fmt.Fprintf(c.OutOrStdout(), "line %d: %s, commit %s, %s | %s\n", line.Line, label, commit, spokenEvidence, text[i]); err != nil {
					return err
				}
				continue
			}
			if _, err := fmt.Fprintf(c.OutOrStdout(), "%5d %-18s %-9s %-10s | %s\n", line.Line, label, commit, evidence, text[i]); err != nil {
				return err
			}
		}
		return nil
	}}
	cmd.Flags().BoolVar(&imported, "with-imported", false, "show matching authorship from imported Git AI notes and Agent Trace records")
	return cmd
}

func importedLabel(h *attribution.ImportedOrigin) string {
	label := h.Contributor
	if h.Tool != "" {
		label += " · " + h.Tool
	}
	if h.Model != "" {
		label += " · " + h.Model
	}
	return label
}
