package cli

import (
	"context"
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
	"github.com/UseTrace-SI/trace-cli/internal/verify"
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
			"require-tests-on-ai-impact [GLOB]; protect-agent-configs; require-check NAME (that check passed on the last commit, as `trace trail eval` recorded it; `trace verify --github` reads GitHub's results); " +
			"require-relevant-tests [GLOB] (a test that uses each changed function passed on the last commit, by the reports of `trace trail eval --report`; `trace verify --tests` reads those of CI). It exits 2 when a rule is broken and 1 on any other error.",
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
			in := policy.Input{Approved: approved, TrustReviewTrailers: trustReviewTrailers}
			evals, err := allEvals(c.Context(), src)
			if err != nil {
				return err
			}
			in.Checks, in.ChecksLoaded, in.CheckOptions = evalRuns(evals), true, verify.Options{CleanInput: true}
			if policy.Has(rules, policy.RequireRelevantTests) {
				head := rangeHead(reportRev)
				if runs, err := evalTestRuns(evals, head); err != nil {
					in.TestsProblem = err.Error()
				} else if in.Tests, in.TestsProblem, err = changeTests(c.Context(), root, base, head, runs); err != nil {
					return err
				}
			}
			res, err := runPolicy(c.Context(), src, rules, reportRev, graphImpactFile, in)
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
					switch {
					case v.StartLine > 0:
						where = fmt.Sprintf("%s:%d-%d ", v.Path, v.StartLine, v.EndLine)
					case v.Path != "":
						where = v.Path + " "
					}
					if v.Commit != "" {
						where += "(" + shortSHA(v.Commit) + ") "
					}
					fmt.Fprintf(out, "FAIL %s: %s%s\n", v.Rule, where, v.Message)
					if v.Action != "" {
						fmt.Fprintf(out, "  next: %s\n", v.Action)
					}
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

// rangeHead is the last commit of a range policyRange returned.
func rangeHead(reportRev string) string {
	if _, head, ok := strings.Cut(reportRev, ".."); ok {
		return head
	}
	return strings.TrimSuffix(reportRev, "^!")
}

// runPolicy attributes the lines reportRev added and checks them.
func runPolicy(ctx context.Context, src *attributionSource, rules []policy.Rule, reportRev, graphImpactFile string, in policy.Input) (policy.Result, error) {
	root, e := src.root, src.engine
	explain := func(sha, file string, ls []int) ([]attribution.Origin, error) {
		origins, err := attribution.ExplainCommitLinesFrom(e.DB, e.Blobs, root, sha, file, ls, src.notes)
		for i := range origins {
			origins[i] = src.origin(origins[i])
		}
		return origins, err
	}
	r, err := report.Build(root, explain, report.Options{Rev: reportRev, NoDurability: true, Visit: func(l report.Line) { in.Lines = append(in.Lines, l) }})
	if err != nil {
		return policy.Result{}, err
	}
	if r.Range.Truncated {
		return policy.Result{}, fmt.Errorf("the range has more than %d commits", report.MaxCommits)
	}
	for _, cs := range r.Commits {
		in.Commits = append(in.Commits, cs.Commit)
	}
	if graphImpactFile != "" {
		if in.GraphImpact, err = policy.LoadGraphImpact(graphImpactFile); err != nil {
			return policy.Result{}, err
		}
		in.GraphImpactLoaded = true
	} else if policyNeedsGraph(rules) {
		in.GraphImpact, in.GraphImpactLoaded = collectCompanionGraphImpact(ctx, root, in.Lines)
	}
	in.Root, in.Trust, in.Tip = root, src.trust, r.Range.Tip
	return policy.Check(rules, in)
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
