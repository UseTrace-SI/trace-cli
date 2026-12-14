package mcpserver

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// maxTrailToolFindings bounds a trail tool result. A review attaches at most
// review.MaxFindings findings and repeated reviews update them by ID, so this
// only matters for a trail reviewed many times.
const maxTrailToolFindings = 200

var trailToolStatuses = map[string]bool{"open": true, "review": true, "done": true, "closed": true}
var trailFindingToolStatuses = map[string]bool{"open": true, "addressed": true, "resolved": true, "dismissed": true}

type Trail struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Kind      string `json:"kind"`
	Goal      string `json:"goal"`
	Status    string `json:"status"`
	BaseStep  int64  `json:"base_step"`
	HeadStep  int64  `json:"head_step"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

type TrailFinding struct {
	FindingID string `json:"finding_id"`
	Severity  string `json:"severity"`
	Summary   string `json:"summary"`
	File      string `json:"file,omitempty"`
	Line      int    `json:"line,omitempty"`
	Status    string `json:"status"`
}

type TrailListInput struct {
	Status string `json:"status,omitempty"`
}
type TrailListOutput struct {
	Trails       []Trail `json:"trails"`
	ContentTrust string  `json:"content_trust,omitempty"`
}
type TrailShowInput struct {
	ID string `json:"id"`
}
type TrailShowOutput struct {
	Trail          Trail          `json:"trail"`
	Steps          []Step         `json:"steps"`
	StepsTruncated bool           `json:"steps_truncated,omitempty"`
	Findings       []TrailFinding `json:"findings"`
	Truncated      bool           `json:"truncated,omitempty"`
	ContentTrust   string         `json:"content_trust,omitempty"`
}
type TrailFindingsInput struct {
	ID     string `json:"id"`
	Status string `json:"status,omitempty"`
}
type TrailFindingsOutput struct {
	Findings     []TrailFinding `json:"findings"`
	Truncated    bool           `json:"truncated,omitempty"`
	ContentTrust string         `json:"content_trust,omitempty"`
}

// trailFindings lists a trail's findings in severity order. An empty status
// lists every status; the boolean reports that the limit cut the result.
func trailFindings(e *engine.Engine, trailID, status string, limit int) ([]TrailFinding, bool, error) {
	query := `SELECT finding_id,severity,summary,COALESCE(file,''),COALESCE(line,0),status
FROM trail_findings WHERE trail_id=?`
	args := []any{trailID}
	if status != "" {
		query += " AND status=?"
		args = append(args, status)
	}
	query += ` ORDER BY CASE severity WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 4 END,
COALESCE(file,''),COALESCE(line,0),finding_id LIMIT ?`
	args = append(args, limit+1)
	rows, err := e.DB.DB.Query(query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	findings := []TrailFinding{}
	for rows.Next() {
		var f TrailFinding
		if err := rows.Scan(&f.FindingID, &f.Severity, &f.Summary, &f.File, &f.Line, &f.Status); err != nil {
			return nil, false, err
		}
		f.Summary = e.Redactor.Text(f.Summary)
		findings = append(findings, f)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(findings) > limit {
		return findings[:limit], true, nil
	}
	return findings, false, nil
}

func registerTrailTools(s *mcp.Server, e *engine.Engine) {
	mcp.AddTool(s, &mcp.Tool{Name: "trail_list", Description: "List trails with their goal, status and recorded step range." + untrustedNotice}, func(_ context.Context, _ *mcp.CallToolRequest, in TrailListInput) (*mcp.CallToolResult, TrailListOutput, error) {
		if in.Status != "" && !trailToolStatuses[in.Status] {
			return nil, TrailListOutput{}, fmt.Errorf("invalid trail status %q", in.Status)
		}
		query := "SELECT id,title,kind,goal,status,base_step,head_step,created_at,updated_at FROM trails"
		var args []any
		if in.Status != "" {
			query += " WHERE status=?"
			args = append(args, in.Status)
		}
		query += " ORDER BY created_at DESC LIMIT 100"
		rows, err := e.DB.Query(query, args...)
		if err != nil {
			return nil, TrailListOutput{}, err
		}
		defer rows.Close()
		out := TrailListOutput{Trails: []Trail{}, ContentTrust: ContentTrust}
		for rows.Next() {
			var t Trail
			if err := rows.Scan(&t.ID, &t.Title, &t.Kind, &t.Goal, &t.Status, &t.BaseStep, &t.HeadStep, &t.CreatedAt, &t.UpdatedAt); err != nil {
				return nil, out, err
			}
			t.Title = e.Redactor.Text(t.Title)
			t.Goal = e.Redactor.Text(t.Goal)
			out.Trails = append(out.Trails, t)
		}
		return nil, out, rows.Err()
	})
	mcp.AddTool(s, &mcp.Tool{Name: "trail_show", Description: "Show a trail's goal, member checkpoints and open findings." + untrustedNotice}, func(_ context.Context, _ *mcp.CallToolRequest, in TrailShowInput) (*mcp.CallToolResult, TrailShowOutput, error) {
		out := TrailShowOutput{Steps: []Step{}, Findings: []TrailFinding{}, ContentTrust: ContentTrust}
		t := &out.Trail
		err := e.DB.QueryRow("SELECT id,title,kind,goal,status,base_step,head_step,created_at,updated_at FROM trails WHERE id=?",
			in.ID).Scan(&t.ID, &t.Title, &t.Kind, &t.Goal, &t.Status, &t.BaseStep, &t.HeadStep, &t.CreatedAt, &t.UpdatedAt)
		if err == sql.ErrNoRows {
			return nil, out, fmt.Errorf("trail not found: %s", in.ID)
		}
		if err != nil {
			return nil, out, err
		}
		t.Title = e.Redactor.Text(t.Title)
		t.Goal = e.Redactor.Text(t.Goal)
		rows, err := e.DB.Query(`SELECT k.seq,COALESCE(s.agent,''),COALESCE(t.prompt,'')
FROM keyframes k LEFT JOIN turns t ON t.id=k.turn_id LEFT JOIN sessions s ON s.id=t.session_id
WHERE k.seq BETWEEN ? AND ? ORDER BY k.seq LIMIT 101`, t.BaseStep, t.HeadStep)
		if err != nil {
			return nil, out, err
		}
		defer rows.Close()
		for rows.Next() {
			var step Step
			if err := rows.Scan(&step.Step, &step.Agent, &step.Prompt); err != nil {
				return nil, out, err
			}
			step.Prompt = e.Redactor.Text(step.Prompt)
			step.Intent = textutil.Intent(step.Prompt)
			if len(step.Prompt) > 120 {
				step.Prompt = textutil.Truncate(step.Prompt, 120)
			}
			out.Steps = append(out.Steps, step)
		}
		if err := rows.Err(); err != nil {
			return nil, out, err
		}
		if len(out.Steps) > 100 {
			out.Steps, out.StepsTruncated = out.Steps[:100], true
		}
		out.Findings, out.Truncated, err = trailFindings(e, t.ID, "open", maxTrailToolFindings)
		return nil, out, err
	})
	mcp.AddTool(s, &mcp.Tool{Name: "trail_findings", Description: "List a trail's review findings, optionally filtered by status." + untrustedNotice}, func(_ context.Context, _ *mcp.CallToolRequest, in TrailFindingsInput) (*mcp.CallToolResult, TrailFindingsOutput, error) {
		if in.Status != "" && !trailFindingToolStatuses[in.Status] {
			return nil, TrailFindingsOutput{}, fmt.Errorf("invalid finding status %q", in.Status)
		}
		var exists int
		if err := e.DB.QueryRow("SELECT EXISTS(SELECT 1 FROM trails WHERE id=?)", in.ID).Scan(&exists); err != nil {
			return nil, TrailFindingsOutput{}, err
		}
		if exists == 0 {
			return nil, TrailFindingsOutput{}, fmt.Errorf("trail not found: %s", in.ID)
		}
		findings, truncated, err := trailFindings(e, in.ID, in.Status, maxTrailToolFindings)
		return nil, TrailFindingsOutput{Findings: findings, Truncated: truncated, ContentTrust: ContentTrust}, err
	})
}
