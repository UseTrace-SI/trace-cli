package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/policy"
	"github.com/UseTrace-SI/trace-cli/internal/report"
	"github.com/spf13/cobra"
)

// policyGateExit makes a failed policy check exit 2 without an error message.
type policyGateExit struct{}

func (policyGateExit) Error() string { return "the policy check failed" }

func policyCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	cmd := &cobra.Command{Use: "policy", Short: "Check commits against the rules in " + policy.File}
	var rev, policyFile, policyRev, trustRev, format, graphImpactFile string
	var approved, trustReviewTrailers bool
	check := &cobra.Command{Use: "check --rev BASE..HEAD", Short: "Check the lines a range of commits added against " + policy.File,
		Long: "Reads the rules in " + policy.File + " as committed at the range's base (so a pull request cannot change its own " +
			"gate), or from --policy-rev or --policy FILE, attributes the lines the range added as `trace report` does, and " +
			"checks them. Trusted keys are read from " + notesig.TrustFile + " at the same commit as the policy. Rules, one per line: require-signed-notes; max-ai-share PERCENT% [GLOB]; forbid-agent AGENT [GLOB]; " +
			"forbid-model MODEL-PATTERN [GLOB]; require-review GLOB (AI lines need --approved from a verified review gate, or " +
			"a Reviewed-by trailer when --trust-review-trailers is explicitly set); max-unreviewed-ai-callers N [GLOB] (fails closed if trace-graph impact is unavailable unless --graph-impact is provided); " +
			"require-tests-on-ai-impact [GLOB]; protect-agent-configs. It exits 2 when a rule is broken and 1 on any other error.",
		Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(c *cobra.Command, _ []string) error {
			if *jsonOutput {
				format = "json"
			}
			if format != "text" && format != "json" && format != "sarif" {
				return errors.New("--format must be text, json or sarif")
			}
			if policyFile != "" && policyRev != "" {
				return errors.New("--policy and --policy-rev cannot be combined")
			}
			root, err := rootFromFlag(*repoPath)
			if err != nil {
				return err
			}
			reportRev, base, err := policyRange(root, rev)
			if err != nil {
				return err
			}
			var rules []policy.Rule
			from := ""
			switch {
			case policyFile != "":
				data, err := os.ReadFile(policyFile)
				if err != nil {
					return err
				}
				rules, err = policy.Parse(data)
				if err != nil {
					return err
				}
			default:
				from = base
				if policyRev != "" {
					if from, err = resolveOne(root, policyRev); err != nil {
						return err
					}
				}
				if from == "" {
					return errors.New("the range has no base to read " + policy.File + " from; pass --policy-rev or --policy")
				}
				if rules, err = policy.Load(root, from); err != nil {
					return fmt.Errorf("%w (the policy is read from the range's base; pass --policy-rev or --policy to use another)", err)
				}
			}
			// Trusted keys come from the same commit as the policy, so the
			// range cannot add a key of its own.
			if trustRev == "" {
				trustRev = from
			}
			var trustFor func(string) (notesig.Trust, error)
			if trustRev != "" {
				trustFor = committedTrust(trustRev, c.ErrOrStderr())
			}
			src, err := openAttributionWith(c.Context(), *repoPath, c.ErrOrStderr(), trustFor)
			if err != nil {
				return err
			}
			defer src.Close()
			var lines []report.Line
			e := src.engine
			explain := func(sha, file string, ls []int) ([]attribution.Origin, error) {
				origins, err := attribution.ExplainCommitLinesFrom(e.DB, e.Blobs, root, sha, file, ls, src.notes)
				for i := range origins {
					origins[i] = src.origin(origins[i])
				}
				return origins, err
			}
			r, err := report.Build(root, explain, report.Options{Rev: reportRev, NoDurability: true, Visit: func(l report.Line) { lines = append(lines, l) }})
			if err != nil {
				return err
			}
			if r.Range.Truncated {
				return fmt.Errorf("the range has more than %d commits", report.MaxCommits)
			}
			commits := make([]string, len(r.Commits))
			for i, cs := range r.Commits {
				commits[i] = cs.Commit
			}
			var graphImpact []policy.GraphImpactSymbol
			graphImpactLoaded := false
			if graphImpactFile != "" {
				graphImpact, err = policy.LoadGraphImpact(graphImpactFile)
				if err != nil {
					return err
				}
				graphImpactLoaded = true
			} else if policyNeedsGraph(rules) {
				graphImpact, graphImpactLoaded = collectCompanionGraphImpact(c.Context(), root, lines)
			}
			res, err := policy.Check(rules, policy.Input{Root: root, Commits: commits, Lines: lines, Trust: src.trust,
				Approved: approved, TrustReviewTrailers: trustReviewTrailers, Tip: r.Range.Tip,
				GraphImpact: graphImpact, GraphImpactLoaded: graphImpactLoaded})
			if err != nil {
				return err
			}
			out := c.OutOrStdout()
			switch format {
			case "json":
				err = json.NewEncoder(out).Encode(res)
			case "sarif":
				var b []byte
				if b, err = policy.SARIF(res); err == nil {
					_, err = out.Write(b)
				}
			default:
				for _, v := range res.Violations {
					where := ""
					if v.Path != "" {
						where = fmt.Sprintf("%s:%d-%d ", v.Path, v.StartLine, v.EndLine)
					}
					if v.Commit != "" {
						where += "(" + shortSHA(v.Commit) + ") "
					}
					fmt.Fprintf(out, "FAIL %s: %s%s\n", v.Rule, where, v.Message)
				}
				status := "passed"
				if !res.Passed {
					status = "failed: " + count(len(res.Violations), "violation")
				}
				_, err = fmt.Fprintf(out, "policy %s (%s, %s, %s)\n", status, count(len(rules), "rule"), count(res.Commits, "commit"), count(res.Lines, "line"))
			}
			if err != nil {
				return err
			}
			if !res.Passed {
				c.SilenceErrors = true
				return policyGateExit{}
			}
			return nil
		}}
	check.Flags().StringVar(&rev, "rev", "", "BASE..HEAD, or one commit (checked alone)")
	check.Flags().StringVar(&policyFile, "policy", "", "read the rules from this file instead of the committed "+policy.File)
	check.Flags().StringVar(&policyRev, "policy-rev", "", "read "+policy.File+" as committed at this revision")
	check.Flags().StringVar(&trustRev, "trust-rev", "", "read "+notesig.TrustFile+" as committed at this revision (default: where the policy is read; the working tree with --policy)")
	check.Flags().StringVar(&format, "format", "text", "text, json or sarif")
	check.Flags().BoolVar(&approved, "approved", false, "a human approved the change outside Git (such as an approved pull request)")
	check.Flags().BoolVar(&trustReviewTrailers, "trust-review-trailers", false, "also accept Reviewed-by commit trailers for require-review (unverified; off by default)")
	check.Flags().StringVar(&graphImpactFile, "graph-impact", "", "JSON file of modified symbol caller counts for max-unreviewed-ai-callers")
	cmd.AddCommand(check)
	return cmd
}

// policyRange turns --rev into the report's revision and the base commit the
// policy is read from.
func policyRange(root, rev string) (reportRev, base string, err error) {
	if rev == "" {
		return "", "", errors.New("--rev is required: BASE..HEAD, such as origin/main..HEAD")
	}
	if a, b, ok := strings.Cut(rev, ".."); ok {
		if a == "" || b == "" || strings.HasPrefix(b, ".") {
			return "", "", errors.New("--rev takes BASE..HEAD or one commit")
		}
		if base, err = resolveOne(root, a); err != nil {
			return "", "", err
		}
		head, err := resolveOne(root, b)
		if err != nil {
			return "", "", err
		}
		return base + ".." + head, base, nil
	}
	sha, err := resolveOne(root, rev)
	if err != nil {
		return "", "", err
	}
	parents, err := gitx.Parents(root, sha)
	if err != nil {
		return "", "", err
	}
	if len(parents) > 0 {
		base = parents[0]
	}
	return sha + "^!", base, nil
}

func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
