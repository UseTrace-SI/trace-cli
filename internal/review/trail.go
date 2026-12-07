package review

import "fmt"

// TrailFinding is one review finding stored on a trail. Line is the finding's
// start line; 0 means it has no line.
type TrailFinding struct {
	ID       string `json:"finding_id"`
	Severity string `json:"severity"`
	Summary  string `json:"summary"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	Status   string `json:"status"`
}

// Location renders file:line, file or "".
func (f TrailFinding) Location() string {
	switch {
	case f.File == "":
		return ""
	case f.Line == 0:
		return f.File
	default:
		return fmt.Sprintf("%s:%d", f.File, f.Line)
	}
}

// Trail is the trail a review belongs to, with the findings stored on it.
type Trail struct {
	ID       string         `json:"id"`
	Title    string         `json:"title"`
	Goal     string         `json:"goal,omitempty"`
	Status   string         `json:"status"`
	BaseStep int64          `json:"base_step"`
	HeadStep int64          `json:"head_step"`
	Findings []TrailFinding `json:"findings"`
}

// normalized copies t with a non-nil findings list, so every format writes a
// stable empty array instead of null.
func (t Trail) normalized() Trail {
	if t.Findings == nil {
		t.Findings = []TrailFinding{}
	}
	return t
}
