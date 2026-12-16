package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/platform"
	"github.com/UseTrace-SI/trace-cli/internal/policy"
	"github.com/UseTrace-SI/trace-cli/internal/report"
)

const (
	policyGraphTotalBudget = 20 * time.Second
	policyGraphCallTimeout = 3 * time.Second
	policyGraphMaxCalls    = 64
	policyGraphMaxStdout   = 1 << 20
	policyGraphMaxStderr   = 4096
)

func policyNeedsGraph(rules []policy.Rule) bool {
	for _, r := range rules {
		if r.Kind == policy.MaxUnreviewedAICallers {
			return true
		}
	}
	return false
}

type policyGraphBuffer struct {
	buf      bytes.Buffer
	limit    int
	cancel   context.CancelFunc
	exceeded bool
}

func (b *policyGraphBuffer) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.buf.Len() {
		b.exceeded = true
		b.cancel()
		return 0, errors.New("trace-graph output exceeds limit")
	}
	return b.buf.Write(p)
}

func regularPolicyGraphDB(root, dbPath string) (string, error) {
	info, err := os.Lstat(dbPath)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("graph database is not a regular file")
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	resolvedDB, err := filepath.EvalSymlinks(dbPath)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(resolvedRoot, resolvedDB)
	if err != nil {
		return "", err
	}
	rel = filepath.ToSlash(rel)
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return "", fmt.Errorf("graph database escapes repository root")
	}
	return resolvedRoot, nil
}

// formatGraphWhereFile formats a trace-graph --where file=<path> clause matching
// trace-graph's parseWhere rules. Returns ok=false if the file cannot be safely
// expressed as a --where clause.
func formatGraphWhereFile(file string) (string, bool) {
	if file == "" || len(file) > 1000 {
		return "", false
	}
	for _, r := range file {
		if r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	if strings.ContainsAny(file, " \t") || file[0] == '"' || file[0] == '\'' || file[len(file)-1] == '"' || file[len(file)-1] == '\'' {
		if !strings.ContainsRune(file, '"') {
			return `file="` + file + `"`, true
		}
		if !strings.ContainsRune(file, '\'') {
			return `file='` + file + `'`, true
		}
		return "", false
	}
	return "file=" + file, true
}

func runPolicyGraphCmd(ctx context.Context, bin, dir string, args ...string) ([]byte, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	callCtx, cancel := context.WithTimeout(ctx, policyGraphCallTimeout)
	defer cancel()
	cmd := exec.CommandContext(callCtx, bin, args...)
	cmd.Dir = dir
	group := platform.NewProcessGroup(cmd)
	cmd.Cancel = func() error {
		err := group.Kill()
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
	stdout := &policyGraphBuffer{limit: policyGraphMaxStdout, cancel: cancel}
	stderr := &policyGraphBuffer{limit: policyGraphMaxStderr, cancel: cancel}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := group.Run(); err != nil {
		return nil, err
	}
	if stdout.exceeded || stderr.exceeded {
		return nil, errors.New("trace-graph output exceeded limit")
	}
	return stdout.buf.Bytes(), nil
}

type graphQuerySymbol struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	File    string `json:"file"`
	Line    int    `json:"line"`
	EndLine int    `json:"end_line"`
}

// resolveSymbolEndLines fills missing end_line values (trace-graph indexes
// declaration start lines only) using the next symbol's start line in the same
// file or maxFileLine for the last symbol.
func resolveSymbolEndLines(syms []graphQuerySymbol, maxFileLine int) []graphQuerySymbol {
	out := make([]graphQuerySymbol, len(syms))
	copy(out, syms)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		return out[i].ID < out[j].ID
	})
	for i := range out {
		if out[i].Line <= 0 || out[i].EndLine >= out[i].Line {
			continue
		}
		nextLine := 0
		for j := i + 1; j < len(out); j++ {
			if out[j].Line > out[i].Line {
				nextLine = out[j].Line
				break
			}
		}
		if nextLine > out[i].Line {
			out[i].EndLine = nextLine - 1
		} else if maxFileLine >= out[i].Line {
			out[i].EndLine = maxFileLine
		} else {
			out[i].EndLine = out[i].Line
		}
	}
	return out
}

func symbolOverlapsLines(sym graphQuerySymbol, aiLines []int) bool {
	if sym.Line <= 0 {
		return len(aiLines) > 0
	}
	end := sym.EndLine
	if end < sym.Line {
		end = sym.Line
	}
	for _, ln := range aiLines {
		if ln >= sym.Line && ln <= end {
			return true
		}
	}
	return false
}

// collectCompanionGraphImpact queries an installed trace-graph binary for
// transitive caller counts of symbols in AI-modified files. Returns ok=false
// when trace-graph is absent, its database is missing/invalid, or any query or
// impact lookup fails so policy.Check fails closed cleanly.
func collectCompanionGraphImpact(ctx context.Context, root string, lines []report.Line) ([]policy.GraphImpactSymbol, bool) {
	aiLinesByFile := map[string][]int{}
	maxLineByFile := map[string]int{}
	for _, l := range lines {
		if l.Class == report.AI && l.Path != "" {
			aiLinesByFile[l.Path] = append(aiLinesByFile[l.Path], l.Line)
			if l.Line > maxLineByFile[l.Path] {
				maxLineByFile[l.Path] = l.Line
			}
		}
	}
	if len(aiLinesByFile) == 0 {
		return nil, true
	}
	bin, err := companions.Program("trace-graph")
	if err != nil {
		return nil, false
	}
	dbPath := companions.DBPath(root, "graph")
	resolvedRoot, err := regularPolicyGraphDB(root, dbPath)
	if err != nil {
		return nil, false
	}

	files := make([]string, 0, len(aiLinesByFile))
	for p := range aiLinesByFile {
		files = append(files, p)
	}
	sort.Strings(files)

	budgetCtx, cancelBudget := context.WithTimeout(ctx, policyGraphTotalBudget)
	defer cancelBudget()

	calls := 0
	var out []policy.GraphImpactSymbol
	for _, file := range files {
		whereExpr, ok := formatGraphWhereFile(file)
		if !ok {
			return nil, false
		}
		calls++
		if calls > policyGraphMaxCalls {
			return nil, false
		}
		raw, err := runPolicyGraphCmd(budgetCtx, bin, resolvedRoot,
			"--db", dbPath, "--repo", resolvedRoot,
			"query", "--where", whereExpr, "--limit", "1000", "--json")
		if err != nil {
			return nil, false
		}
		var q struct {
			Symbols   *[]graphQuerySymbol `json:"symbols"`
			Truncated bool                `json:"truncated"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || q.Symbols == nil || q.Truncated {
			return nil, false
		}
		syms := resolveSymbolEndLines(*q.Symbols, maxLineByFile[file])
		aiLines := aiLinesByFile[file]
		for _, sym := range syms {
			if !symbolOverlapsLines(sym, aiLines) {
				continue
			}
			if sym.ID == "" {
				return nil, false
			}
			calls++
			if calls > policyGraphMaxCalls {
				return nil, false
			}
			iraw, err := runPolicyGraphCmd(budgetCtx, bin, resolvedRoot,
				"--db", dbPath, "--repo", resolvedRoot,
				"impact", sym.ID, "--direction", "callers", "--json")
			if err != nil {
				return nil, false
			}
			var imp struct {
				Nodes            *[]json.RawMessage `json:"nodes"`
				Truncated        bool               `json:"truncated"`
				DeadlineExceeded bool               `json:"deadline_exceeded"`
			}
			if err := json.Unmarshal(iraw, &imp); err != nil || imp.Nodes == nil || imp.Truncated || imp.DeadlineExceeded {
				return nil, false
			}
			out = append(out, policy.GraphImpactSymbol{
				Path:      file,
				Symbol:    sym.Name,
				StartLine: sym.Line,
				EndLine:   sym.EndLine,
				Callers:   len(*imp.Nodes),
			})
		}
	}
	return out, true
}
