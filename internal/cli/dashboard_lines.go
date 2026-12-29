package cli

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/brief"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

const (
	dashboardPageLines   = 100
	dashboardRecentFiles = 100
	dashboardRecentEdits = 20
)

// The dashboard only exposes short intents, never full conversations,
// reasoning, raw operations or tool inputs. A match and the evidence tying
// a change to a turn are separate facts.
type dashboardLine struct {
	Note         *dashboardNote         `json:"note,omitempty"`
	Number       int                    `json:"number"`
	Text         string                 `json:"text"`
	Kind         string                 `json:"kind"`
	Step         int64                  `json:"step,omitempty"`
	Agent        string                 `json:"agent,omitempty"`
	Model        string                 `json:"model,omitempty"`
	Request      string                 `json:"request,omitempty"`
	Confidence   attribution.Confidence `json:"confidence"`
	Evidence     attribution.Evidence   `json:"evidence,omitempty"`
	Message      string                 `json:"message,omitempty"`
	Commit       string                 `json:"commit,omitempty"`
	OriginCommit string                 `json:"origin_commit,omitempty"`
	Rewrites     []string               `json:"rewrites,omitempty"`
}

type dashboardEdit struct {
	Step        int64  `json:"step"`
	Agent       string `json:"agent"`
	Request     string `json:"request"`
	Interrupted bool   `json:"interrupted"`
}

type dashboardSource struct {
	Path      string          `json:"path"`
	Version   string          `json:"version,omitempty"`
	Total     int             `json:"total"`
	Lines     []dashboardLine `json:"lines"`
	Edits     []dashboardEdit `json:"edits"`
	MoreEdits bool            `json:"more_edits,omitempty"`
}

func dashboardLineRoutes(api *http.ServeMux, e *engine.Engine, token string) {
	api.HandleFunc("/api/line-files", func(w http.ResponseWriter, r *http.Request) {
		files, err := recentDashboardFiles(r.Context(), e)
		if err != nil {
			http.Error(w, "could not list recent files", http.StatusInternalServerError)
			return
		}
		writeDashboardJSON(w, files)
	})
	// Bound simultaneous Git walks and scratch stores, even with multiple
	// tabs open. Waiters disappear when the user switches files or leaves.
	slot := make(chan struct{}, 1)
	inspect := func(w http.ResponseWriter, r *http.Request) {
		q, err := url.ParseQuery(r.URL.RawQuery)
		preview := r.URL.Path == "/api/line-preview"
		var search dashboardSearch
		var ok bool
		if r.URL.Path == dashboardSearchPath {
			search, ok = parseDashboardSearch(r, q, false)
		} else {
			ok = validLineQuery(q, preview)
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
		path, ok := dashboardRecordedFile(r.Context(), e, q.Get("path"))
		if !ok {
			http.Error(w, "file unavailable", http.StatusNotFound)
			return
		}
		if search.needle != "" {
			data, err := dashboardFileText(e.Root, path)
			switch {
			case errors.Is(err, errDashboardText):
				http.Error(w, "expected UTF-8 text up to 1 MiB", http.StatusUnprocessableEntity)
			case err != nil:
				http.Error(w, "file unavailable", http.StatusNotFound)
			case dashboardContentVersion(token, path, data) != q.Get("version"):
				http.Error(w, "file changed", http.StatusConflict)
			default:
				search.serve(w, r, e, data)
			}
			return
		}
		if preview {
			step, _ := strconv.ParseInt(q.Get("step"), 10, 64)
			dashboardPreview(w, r, e, path, step, q.Get("version"), token)
			return
		}
		line, _ := strconv.Atoi(q.Get("line"))
		source, err := readDashboardSource(r.Context(), e, path, max(1, line), token)
		switch {
		case errors.Is(err, errDashboardFile):
			http.Error(w, "file unavailable", http.StatusNotFound)
		case errors.Is(err, errDashboardText):
			http.Error(w, "expected UTF-8 text up to 1 MiB", http.StatusUnprocessableEntity)
		case errors.Is(err, errDashboardLine):
			http.Error(w, "line out of range", http.StatusRequestedRangeNotSatisfiable)
		case err != nil:
			http.Error(w, "could not read line history", http.StatusInternalServerError)
		default:
			writeDashboardJSON(w, source)
		}
	}
	api.HandleFunc("/api/lines", inspect)
	api.HandleFunc("/api/line-preview", inspect)
	api.HandleFunc(dashboardSearchPath, inspect)
}

func validLineQuery(q url.Values, preview bool) bool {
	if len(q["path"]) != 1 || q.Get("path") == "" {
		return false
	}
	if preview {
		step, err := strconv.ParseInt(q.Get("step"), 10, 64)
		version, decodeErr := hex.DecodeString(q.Get("version"))
		return len(q) == 3 && len(q["step"]) == 1 && step > 0 && err == nil &&
			len(q["version"]) == 1 && len(version) == sha256.Size && decodeErr == nil
	}
	if len(q) == 1 {
		return true
	}
	n, err := strconv.Atoi(q.Get("line"))
	return len(q) == 2 && len(q["line"]) == 1 && n >= 1 && n <= attribution.MaxTextBytes && err == nil
}

// Require a saved turn with a recorded file change. A tool merely naming a
// path (possibly a read) does not make that file available to the browser.
const dashboardEdits = ` FROM ops o JOIN keyframes k ON k.turn_id=o.turn_id
	JOIN turns t ON t.id=k.turn_id JOIN sessions s ON s.id=t.session_id
	WHERE k.seq>0 AND o.path<>'' AND (o.before_hash IS NOT NULL OR o.after_hash IS NOT NULL)`

func recentDashboardFiles(ctx context.Context, e *engine.Engine) ([]string, error) {
	exclude, err := manifest.PathExclusions(e.Root)
	if err != nil {
		return nil, err
	}
	rows, err := e.DB.QueryContext(ctx, "SELECT o.path"+dashboardEdits+
		" GROUP BY o.path ORDER BY MAX(k.seq) DESC,o.path LIMIT ?", dashboardRecentFiles)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	root, err := os.OpenRoot(e.Root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files := []string{}
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		if !brief.VisiblePath(path, e.Redactor, exclude) {
			continue
		}
		// Skip missing files and links before the batched Git ignore
		// check. A path beneath a link can make Git reject the whole list.
		if resolved, err := repo.RelativePath(e.Root, path); err != nil || resolved != path {
			continue
		}
		if info, err := root.Lstat(path); err == nil && info.Mode().IsRegular() && info.Size() <= attribution.MaxTextBytes {
			files = append(files, path)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	left, err := manifest.LeftOut(e.Root, files)
	if err != nil {
		return nil, err
	}
	visible := files[:0]
	for _, path := range files {
		if !left[path] {
			visible = append(visible, path)
		}
	}
	return visible, nil
}

// The query string is only a lookup key. Pass the exact stored name to
// the filesystem, Git and the preview planner. A recorded path still has
// to pass today's policy and refer to the same regular file.
func dashboardRecordedFile(ctx context.Context, e *engine.Engine, requested string) (string, bool) {
	if len(requested) > 4096 || !manifest.Portable(requested) {
		return "", false
	}
	var path string
	err := e.DB.QueryRowContext(ctx, "SELECT o.path"+dashboardEdits+
		" AND o.path=? COLLATE BINARY LIMIT 1", requested).Scan(&path)
	if err != nil || path != requested {
		return "", false
	}
	exclude, err := manifest.PathExclusions(e.Root)
	if err != nil || !brief.VisiblePath(path, e.Redactor, exclude) {
		return "", false
	}
	resolved, err := attribution.ResolvePath(e.Root, path)
	if err != nil || resolved != path {
		return "", false
	}
	left, err := manifest.LeftOut(e.Root, []string{path})
	if err != nil || left[path] {
		return "", false
	}
	return path, true
}

var (
	errDashboardFile = errors.New("unavailable working file")
	errDashboardText = errors.New("unsupported working file")
	errDashboardLine = errors.New("line out of range")
)

// Read a bounded, regular working file beneath the repository root. Paths
// were checked against current exclusions, including Git ignores, above.
func dashboardFileText(root, path string) (string, error) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return "", errDashboardFile
	}
	defer dir.Close()
	// Reuse the component-by-component local file opener. It refuses
	// links in parent directories as well as at the file itself.
	f, err := openCloudFile(dir, path)
	if err != nil {
		return "", errDashboardFile
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, attribution.MaxTextBytes+1))
	if err != nil {
		return "", errDashboardFile
	}
	data := string(b)
	if !dashboardText(data) {
		return "", errDashboardText
	}
	return data, nil
}

func dashboardText(data string) bool {
	return len(data) <= attribution.MaxTextBytes && utf8.ValidString(data) && !strings.ContainsRune(data, 0)
}

// The browser can detect a stale preview without receiving a stable digest
// of the unredacted file or a value reusable in another dashboard launch.
func dashboardVersion(token, path, hash string) string {
	mac := hmac.New(sha256.New, []byte(token))
	io.WriteString(mac, path+"\x00"+hash)
	return hex.EncodeToString(mac.Sum(nil))
}

func readDashboardSource(ctx context.Context, e *engine.Engine, path string, line int, token string) (dashboardSource, error) {
	data, err := dashboardFileText(e.Root, path)
	if err != nil {
		return dashboardSource{}, err
	}
	out, numbers, err := dashboardLinePage(path, data, line)
	if err != nil {
		return out, err
	}
	out.Version = dashboardContentVersion(token, path, data)
	tx, err := e.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if err := out.readEdits(ctx, tx, e); err != nil || out.Total == 0 {
		return out, err
	}
	trails, err := attribution.ExplainLines(tx, e.Blobs, e.Root, path, data, numbers, false)
	if err != nil {
		return out, err
	}
	origins := make([]attribution.Origin, len(numbers))
	for i, trail := range trails {
		if len(trail) > 0 {
			origins[i] = trail[len(trail)-1]
		}
	}
	err = out.renderLines(e, data, numbers, origins)
	return out, err
}

func dashboardLinePage(path, data string, line int) (dashboardSource, []int, error) {
	out := dashboardSource{Path: path, Lines: []dashboardLine{}, Edits: []dashboardEdit{}}
	if data != "" {
		out.Total = strings.Count(strings.TrimSuffix(data, "\n"), "\n") + 1
	}
	if line > max(1, out.Total) {
		return out, nil, errDashboardLine
	}
	start := 1 + (line-1)/dashboardPageLines*dashboardPageLines
	numbers := make([]int, min(dashboardPageLines, out.Total-start+1))
	for i := range numbers {
		numbers[i] = start + i
	}
	return out, numbers, nil
}

func (out *dashboardSource) renderLines(e *engine.Engine, data string, numbers []int, origins []attribution.Origin) error {
	if len(numbers) == 0 {
		return nil
	}
	start := numbers[0]
	masked, err := dashboardMasked(e, data)
	if err != nil {
		return err
	}
	for i := 1; i < start; i++ {
		_, masked, _ = strings.Cut(masked, "\n")
	}
	for i, n := range numbers {
		var code string
		code, masked, _ = strings.Cut(masked, "\n")
		row := dashboardLine{Number: n, Text: dashboardDisplayLine(code), Kind: "unknown", Confidence: attribution.Uncertain}
		row.describe(e, origins[i])
		out.Lines = append(out.Lines, row)
	}
	return nil
}

func (s *dashboardSource) readEdits(ctx context.Context, tx *sql.Tx, e *engine.Engine) error {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT k.seq,s.agent,COALESCE(t.prompt,''),COALESCE(k.tag,'')='interrupted'`+
		dashboardEdits+" AND o.path=? ORDER BY k.seq DESC LIMIT ?", s.Path, dashboardRecentEdits+1)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if len(s.Edits) == dashboardRecentEdits {
			s.MoreEdits = true
			break
		}
		var item dashboardEdit
		if err := rows.Scan(&item.Step, &item.Agent, &item.Request, &item.Interrupted); err != nil {
			return err
		}
		item.Agent = textutil.Truncate(textutil.Printable(e.Redactor.Text(item.Agent)), 60)
		item.Request = textutil.Intent(textutil.Printable(e.Redactor.Text(item.Request)))
		s.Edits = append(s.Edits, item)
	}
	return rows.Err()
}

func (line *dashboardLine) describe(e *engine.Engine, o attribution.Origin) {
	if o.Imported != nil {
		line.describeNote(e, o.Imported)
		return
	}
	line.Confidence, line.Evidence = o.Confidence, o.Evidence
	line.Message = textutil.Truncate(textutil.Printable(e.Redactor.Text(o.Message)), 240)
	switch {
	case o.Step > 0 && o.TurnID != "" && o.Confidence != attribution.Uncertain:
		line.Kind, line.Step = "turn", o.Step
		line.Agent = textutil.Truncate(textutil.Printable(e.Redactor.Text(o.Agent)), 60)
		line.Model = textutil.Truncate(textutil.Printable(e.Redactor.Text(o.Model)), 100)
		line.Request = textutil.Intent(textutil.Printable(e.Redactor.Text(o.Prompt)))
	case o.TurnID == "" && (o.Agent == "human" || o.Agent == "baseline"):
		line.Kind = o.Agent
	}
	if gitx.ValidSHA(o.Commit) {
		line.Commit = o.Commit
	}
	if gitx.ValidSHA(o.OriginCommit) {
		line.OriginCommit = o.OriginCommit
	}
	for _, rewrite := range o.Rewrites {
		line.Rewrites = append(line.Rewrites, textutil.Truncate(textutil.Printable(e.Redactor.Text(rewrite.Kind)), 32))
	}
}

func dashboardMasked(e *engine.Engine, data string) (string, error) {
	// Redact the complete blob before selecting the page. A private block
	// can cross both the page boundary and the lines of a later patch.
	masked := e.Redactor.LineText(data)
	if strings.Count(masked, "\n") != strings.Count(data, "\n") {
		return "", errDashboardText
	}
	return masked, nil
}
