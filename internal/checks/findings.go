package checks

import (
	"context"
	"fmt"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
)

// Finding is an open review finding from a local trail. Its text stays out,
// because reports that name findings can be public.
type Finding struct {
	TrailID  string `json:"trail_id"`
	ID       string `json:"finding_id"`
	Severity string `json:"severity"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
}

// OpenFindings lists the open findings of trails whose review covered head or
// one of its ancestors, the most severe first.
func OpenFindings(ctx context.Context, db Querier, root, head string) ([]Finding, error) {
	rows, err := db.QueryContext(ctx, `SELECT trail_id,finding_id,severity,COALESCE(file,''),COALESCE(line,0),COALESCE(review_head,'')
		FROM trail_findings WHERE status='open' ORDER BY CASE severity WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 4 END,file,line,finding_id`)
	if err != nil {
		return nil, fmt.Errorf("reading findings: %w", err)
	}
	defer rows.Close()
	out := []Finding{}
	related := map[string]bool{"": false, head: head != ""}
	for rows.Next() {
		var f Finding
		var reviewed string
		if err := rows.Scan(&f.TrailID, &f.ID, &f.Severity, &f.File, &f.Line, &reviewed); err != nil {
			return nil, err
		}
		in, known := related[reviewed]
		if !known {
			in = gitx.IsAncestor(root, reviewed, head)
			related[reviewed] = in
		}
		if in {
			out = append(out, f)
		}
	}
	return out, rows.Err()
}
