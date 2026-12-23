package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
	"github.com/spf13/cobra"
)

const maxReviewSourcePath = 512

type reviewSourceTarget struct {
	Side string `json:"side"`
	Kind string `json:"kind"`
	Path string `json:"path"`
	Line int    `json:"line"`
}

func validReviewSourcePath(file string) bool {
	return len(file) <= maxReviewSourcePath && utf8.ValidString(file) && filepath.IsLocal(file) &&
		(len(file) < 2 || file[1] != ':') && !strings.ContainsFunc(file, unicode.IsControl) &&
		manifest.Portable(file) && validImpactPath(file) && textutil.Printable(file) == file
}

type committedReviewSource struct {
	Protocol int    `json:"protocol"`
	Commit   string `json:"commit"`
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Text     string `json:"text"`
}

func reviewSourceCommand(repoPath *string) *cobra.Command {
	var base, head, policy, side string
	var line int
	cmd := &cobra.Command{
		Use:   "source --base COMMIT --head COMMIT --side base|head --line N -- FILE",
		Short: "Read a text file and line from the exact review commit as JSON",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !validReviewSourcePath(args[0]) || line < 1 || line > attribution.MaxTextBytes {
				return fmt.Errorf("review source requires a repository-relative file and a positive line")
			}
			if side != "base" && side != "head" {
				return fmt.Errorf("review source side must be base or head")
			}
			root, err := rootFromFlag(*repoPath)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Second)
			defer cancel()
			source, err := readCommittedReviewSource(ctx, root, base, head, policy, side, args[0], line)
			if err != nil {
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(source)
		},
	}
	cmd.Flags().StringVar(&base, "base", "", "exact base commit from the review")
	cmd.Flags().StringVar(&head, "head", "", "exact head commit from the review")
	cmd.Flags().StringVar(&policy, "review-policy-rev", "", "original merge base for a follow-up review")
	cmd.Flags().StringVar(&side, "side", "", "source side (base or head)")
	cmd.Flags().IntVar(&line, "line", 0, "one-based source line")
	return cmd
}

func readCommittedReviewSource(ctx context.Context, root, base, head, policy, side, file string, line int) (committedReviewSource, error) {
	commits := []string{base, head}
	if policy != "" && policy != base && policy != head {
		commits = append(commits, policy)
	}
	var policies []string
	for _, id := range commits {
		if !gitx.ValidSHA(id) || gitx.ZeroSHA(id) {
			return committedReviewSource{}, fmt.Errorf("review source requires full commit IDs")
		}
		if resolved, err := gitx.ResolveCommit(ctx, root, id); err != nil || resolved != id {
			return committedReviewSource{}, fmt.Errorf("a review commit is unavailable locally")
		}
		ignore, err := gitx.CommittedPathPolicy(ctx, root, id)
		if err != nil {
			return committedReviewSource{}, fmt.Errorf("reading committed review exclusions: %w", err)
		}
		policies = append(policies, ignore)
	}
	excluded, err := manifest.PathExclusions(root, policies...)
	if err != nil {
		return committedReviewSource{}, fmt.Errorf("reading review exclusions: %w", err)
	}
	if excluded(file) {
		return committedReviewSource{}, fmt.Errorf("file is excluded from Trace")
	}
	commit := head
	if side == "base" {
		commit = base
	}
	b, truncated, err := gitx.RegularFile(ctx, root, commit, file, attribution.MaxTextBytes)
	if errors.Is(err, gitx.ErrNoFile) {
		return committedReviewSource{}, err
	}
	content := string(b)
	if err != nil || truncated || !utf8.ValidString(content) || strings.ContainsRune(content, 0) ||
		strings.ContainsRune(strings.ReplaceAll(content, "\r\n", "\n"), '\r') {
		return committedReviewSource{}, fmt.Errorf("review source requires UTF-8 text of up to 1 MiB with LF or CRLF line endings")
	}
	lines := strings.Count(content, "\n")
	if content != "" && !strings.HasSuffix(content, "\n") {
		lines++
	}
	if line > lines {
		return committedReviewSource{}, fmt.Errorf("the requested line is absent at that commit")
	}
	return committedReviewSource{Protocol: 1, Commit: commit, Path: file, Line: line, Text: content}, nil
}
