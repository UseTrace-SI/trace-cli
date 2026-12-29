package cli

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/brief"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/explain"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/interop"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

// An initialized checkout keeps the handoff dashboard. A clone with only
// Trace notes gets a separate read-only router, pinned to one commit.
func (start dashboardStart) open(ctx context.Context, root string, port int, token string) (http.Handler, func() error, error) {
	if !start.review {
		if _, err := os.Stat(filepath.Join(root, ".trace", "trace.db")); !os.IsNotExist(err) {
			e, err := engine.OpenReadOnly(root)
			if err != nil {
				return nil, nil, err
			}
			return start.localHandler(e, port, token), e.Close, nil
		}
	}
	has, err := gitx.HasNotes(root)
	if err != nil {
		return nil, nil, err
	}
	if !has {
		if start.review {
			return nil, nil, errors.New("no local Trace notes to review. Fetch the project's notes first with `trace notes fetch`")
		}
		return nil, nil, fmt.Errorf("trace is not initialized in %s; run `trace init` there, or fetch the project's Trace notes", root)
	}
	start.review = true
	head, err := gitx.Head(root)
	if err != nil {
		return nil, nil, err
	}
	tip, err := gitx.TrustedTip(root)
	if err != nil {
		return nil, nil, err
	}
	trust, problems := notesig.CommittedTrust(root, tip)
	source, report, err := explain.OpenNoteReview(ctx, root, trust)
	if err != nil {
		return nil, nil, fmt.Errorf("opening shared attribution: %w", err)
	}
	meta := dashboardReview{
		Project: textutil.Truncate(textutil.Printable(source.Engine.Redactor.Text(filepath.Base(root))), 100),
		Commit:  head, TrustCommit: tip, TrustProblems: len(problems), Skipped: len(report.Skipped),
	}
	policy, err := gitx.CommittedPathPolicy(ctx, root, head)
	if err != nil {
		return nil, nil, errors.Join(err, source.Close())
	}
	return start.protectDashboard(meta.routes(source, policy), port, token), source.Close, nil
}

type dashboardReview struct {
	Project       string   `json:"project"`
	Commit        string   `json:"commit"`
	TrustCommit   string   `json:"trust_commit"`
	TrustProblems int      `json:"trust_problems"`
	Skipped       int      `json:"skipped"`
	Files         []string `json:"files"`
}

// No conversation text, note intents or session URLs are needed to
// inspect a shared claim. A signature verifies the claim's source only.
type dashboardNote struct {
	Contributor string `json:"contributor"`
	Signature   string `json:"signature"`
	Signer      string `json:"signer,omitempty"`
	Turn        string `json:"turn,omitempty"`
	CarriedFrom string `json:"carried_from,omitempty"`
	Inferred    bool   `json:"inferred,omitempty"`
}

var dashboardTurnID = textutil.LazyMatcher(`^[0-7][0-9A-HJKMNP-TV-Z]{25}$`)

func (line *dashboardLine) describeNote(e *engine.Engine, hint *attribution.ImportedOrigin) {
	if hint.Source != interop.SourceTraceNotes || !gitx.ValidSHA(hint.Commit) {
		return
	}
	line.Kind, line.Commit = "note", hint.Commit
	line.Agent = textutil.Truncate(textutil.Printable(e.Redactor.Text(hint.Tool)), 60)
	line.Model = textutil.Truncate(textutil.Printable(e.Redactor.Text(hint.Model)), 100)
	line.Note = &dashboardNote{Contributor: hint.Contributor, Signature: hint.Signature, Signer: hint.Signer, Inferred: hint.Evidence != ""}
	if turn, ok := attribution.ParseTurnURL(hint.Session); ok && dashboardTurnID(turn) {
		line.Note.Turn = turn
	}
	if gitx.ValidSHA(hint.CarriedFrom) {
		line.Note.CarriedFrom = hint.CarriedFrom
	}
}

func (m dashboardReview) routes(src *explain.Source, policy string) http.Handler {
	api := http.NewServeMux()
	// Enforce both the pinned commit's policy and any additional
	// exclusions made locally since launch.
	visible := func() (func(string) bool, error) {
		exclude, err := manifest.PathExclusions(src.Root, policy)
		if err != nil {
			return nil, err
		}
		return func(path string) bool { return brief.VisiblePath(path, src.Engine.Redactor, exclude) }, nil
	}
	db := src.Engine.DB
	api.HandleFunc("/api/line-files", func(w http.ResponseWriter, r *http.Request) {
		allowed, err := visible()
		if err != nil {
			http.Error(w, "could not read path exclusions", http.StatusInternalServerError)
			return
		}
		// Older notes may describe deleted or renamed files. Prefer the
		// launch commit and fill from other notes that still have a file.
		paths, err := dashboardRows(r, db.DB,
			`SELECT path FROM imported_attributions WHERE source=? GROUP BY path
			  ORDER BY MAX(commit_sha=?) DESC,path LIMIT ?`, []any{interop.SourceTraceNotes, m.Commit, dashboardRecentFiles * 4},
			func(rows *sql.Rows) (string, error) { var path string; err := rows.Scan(&path); return path, err })
		if err != nil {
			http.Error(w, "could not read note paths", http.StatusInternalServerError)
			return
		}
		visiblePaths := paths[:0]
		for _, path := range paths {
			if allowed(path) {
				visiblePaths = append(visiblePaths, path)
			}
		}
		sizes, err := gitx.RegularFileSizes(r.Context(), src.Root, m.Commit, visiblePaths)
		if err != nil {
			http.Error(w, "could not list committed files", http.StatusInternalServerError)
			return
		}
		meta := m
		meta.Files = []string{}
		for _, path := range visiblePaths {
			if size, ok := sizes[path]; ok && size <= attribution.MaxTextBytes {
				meta.Files = append(meta.Files, path)
				if len(meta.Files) == dashboardRecentFiles {
					break
				}
			}
		}
		writeDashboardJSON(w, meta)
	})
	slot := make(chan struct{}, 1)
	inspect := func(w http.ResponseWriter, r *http.Request) {
		q, err := url.ParseQuery(r.URL.RawQuery)
		var search dashboardSearch
		var ok bool
		if r.URL.Path == dashboardSearchPath {
			search, ok = parseDashboardSearch(r, q, true)
		} else {
			ok = validLineQuery(q, false)
		}
		if err != nil || !ok {
			http.Error(w, "invalid line selection", http.StatusBadRequest)
			return
		}
		select {
		case slot <- struct{}{}:
			defer func() { <-slot }()
		case <-r.Context().Done():
			return
		}
		// Resolve the lookup through the note store. Only a recorded,
		// policy-approved name can select a Git object in the pinned tree.
		requested := q.Get("path")
		allowed, err := visible()
		var path string
		if err != nil || len(requested) > 4096 || !manifest.Portable(requested) ||
			db.QueryRowContext(r.Context(), `SELECT path FROM imported_attributions
			WHERE source=? AND path=? COLLATE BINARY LIMIT 1`, interop.SourceTraceNotes, requested).Scan(&path) != nil ||
			path != requested || !allowed(path) {
			http.Error(w, "file unavailable", http.StatusNotFound)
			return
		}
		data, truncated, err := gitx.RegularFile(r.Context(), src.Root, m.Commit, path, attribution.MaxTextBytes)
		if err != nil {
			http.Error(w, "file unavailable", http.StatusNotFound)
			return
		}
		if truncated || !dashboardText(string(data)) {
			http.Error(w, "expected UTF-8 text up to 1 MiB", http.StatusUnprocessableEntity)
			return
		}
		if search.needle != "" {
			search.serve(w, r, src.Engine, string(data))
			return
		}
		line, _ := strconv.Atoi(q.Get("line"))
		file, numbers, err := dashboardLinePage(path, string(data), max(1, line))
		if err != nil {
			http.Error(w, "line out of range", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		origins, err := src.Commit(m.Commit, path, numbers)
		if err != nil || file.renderLines(src.Engine, string(data), numbers, origins) != nil {
			http.Error(w, "could not read attribution", http.StatusInternalServerError)
			return
		}
		writeDashboardJSON(w, file)
	}
	api.HandleFunc("/api/lines", inspect)
	api.HandleFunc(dashboardSearchPath, inspect)
	return api
}
