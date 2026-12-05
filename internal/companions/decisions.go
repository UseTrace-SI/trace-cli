package companions

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type ReviewDecision struct {
	ID         string `json:"id"`
	Subject    string `json:"subject"`
	Predicate  string `json:"predicate"`
	Object     string `json:"object"`
	RecordedAt int64  `json:"recorded_at"`
}

type ReviewDecisions struct {
	Database      string           `json:"database"`
	TraceDB       string           `json:"trace_db"`
	AsOf          int64            `json:"as_of"`
	ValidAt       *int64           `json:"valid_at,omitempty"`
	EvidenceCheck string           `json:"evidence_check"`
	Claims        []ReviewDecision `json:"claims"`
	Truncated     bool             `json:"truncated"`
}

var reviewFactID = regexp.MustCompile(`^fact-[a-f0-9]{32}$`)

// DecisionsForReview reads the project's Brain index, checks its identity and
// requested cutoff, and accepts only the bounded assertion metadata contract.
func DecisionsForReview(ctx context.Context, root, query string, cutoff, validAt time.Time) (ReviewDecisions, State) {
	root, err := canonicalRoot(root)
	if err != nil {
		return ReviewDecisions{}, State{Status: "failed"}
	}
	database, err := localReviewDatabase(root, DBPath(root, "brain"))
	if err != nil {
		return ReviewDecisions{}, State{Status: "invalid_database"}
	}
	if database == "" {
		return ReviewDecisions{}, State{Status: "missing_index"}
	}
	traceDB, err := localReviewDatabase(root, filepath.Join(root, ".trace", "trace.db"))
	if err != nil {
		return ReviewDecisions{}, State{Status: "invalid_database"}
	}
	args := []string{"--db", database, "facts", "review", "--query=" + query, "--as-of", cutoff.UTC().Format(time.RFC3339Nano)}
	requestedValidity := cutoff.UnixMilli()
	if !validAt.IsZero() {
		requestedValidity = validAt.UnixMilli()
		args = append(args, "--valid-at", validAt.UTC().Format(time.RFC3339Nano))
	}
	if traceDB != "" {
		args = append(args, "--trace-db", traceDB)
	}
	var report ReviewDecisions
	state := run(ctx, root, "trace-brain", 5*time.Second, &report, args...)
	if state.Status != "ready" {
		return ReviewDecisions{}, state
	}
	if report.Database != database || report.TraceDB != traceDB || report.AsOf != cutoff.UnixMilli() ||
		(!validAt.IsZero() && report.ValidAt == nil) || (report.ValidAt != nil && *report.ValidAt != requestedValidity) ||
		report.EvidenceCheck != "assertion_capture_hash" || report.Claims == nil || len(report.Claims) > 8 {
		return ReviewDecisions{}, State{Status: "invalid_response"}
	}
	for _, claim := range report.Claims {
		if !reviewFactID.MatchString(claim.ID) || claim.RecordedAt < 0 || claim.RecordedAt > report.AsOf ||
			len(claim.Subject) == 0 || len(claim.Subject) > 256 || len(claim.Predicate) == 0 || len(claim.Predicate) > 64 ||
			len(claim.Object) == 0 || len(claim.Object) > 1024 {
			return ReviewDecisions{}, State{Status: "invalid_response"}
		}
	}
	return report, state
}

func localReviewDatabase(root, name string) (string, error) {
	path, err := filepath.EvalSymlinks(name)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", os.ErrPermission
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", os.ErrInvalid
	}
	return path, nil
}
