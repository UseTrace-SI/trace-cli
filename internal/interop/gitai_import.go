package interop

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
	"unicode"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
)

var errGitOutputLimit = errors.New("git output exceeds the size limit")

func readGit(ctx context.Context, root string, limit int64, input io.Reader, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root, "--no-pager"}, args...)...)
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1", "GIT_ALLOW_PROTOCOL=")
	cmd.Stdin = input
	// A warning about a broken ref must not be treated as a missing ref.
	var warnings strings.Builder
	if args[0] == "for-each-ref" {
		cmd.Stderr = &warnings
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	b, readErr := io.ReadAll(io.LimitReader(out, limit+1))
	if int64(len(b)) > limit {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, errGitOutputLimit
	}
	if err := errors.Join(readErr, cmd.Wait(), ctx.Err()); err != nil {
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	if warnings.Len() > 0 {
		return nil, errors.New("could not verify the authorship notes ref")
	}
	return b, nil
}

func notesTip(ctx context.Context, root string) (string, error) {
	out, err := readGit(ctx, root, 1<<20, nil, "for-each-ref", "--format=%(objectname) %(refname)", GitAINotesRef)
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(string(out), "\n") {
		sha, ref, _ := strings.Cut(line, " ")
		if ref == GitAINotesRef {
			if !gitx.ValidSHA(sha) {
				return "", errors.New("invalid Git authorship notes ref")
			}
			return sha, nil
		}
	}
	return "", nil
}

type gitAINote struct{ target, blob string }

// Read the immutable notes tree so a concurrent change to the ref cannot mix
// entries from two snapshots. Git splits fan-out directories every two digits.
func snapshotNotes(ctx context.Context, root, tip string) ([]gitAINote, error) {
	if tip == "" {
		return nil, nil
	}
	out, err := readGit(ctx, root, 32<<20, nil, "ls-tree", "-r", "-z", "--full-tree", tip)
	if err != nil {
		return nil, err
	}
	var notes []gitAINote
	seen := map[string]bool{}
	for row := range strings.SplitSeq(string(out), "\x00") {
		prefix, name, ok := strings.Cut(row, "\t")
		parts := strings.Fields(prefix)
		if !ok || len(parts) != 3 || parts[1] != "blob" || (parts[0] != "100644" && parts[0] != "100755") {
			continue
		}
		path := strings.Split(name, "/")
		for _, dir := range path[:len(path)-1] {
			if len(dir) != 2 {
				name = ""
				break
			}
		}
		sha := strings.ToLower(strings.ReplaceAll(name, "/", ""))
		if len(sha) != len(tip) || !gitx.ValidSHA(sha) || !gitx.ValidSHA(parts[2]) {
			continue
		}
		if seen[sha] {
			return nil, fmt.Errorf("duplicate Git authorship note for %s", sha)
		}
		seen[sha] = true
		notes = append(notes, gitAINote{target: sha, blob: parts[2]})
		if len(notes) > maxNotes {
			return nil, fmt.Errorf("more than %d notes", maxNotes)
		}
	}
	return notes, nil
}

func noteObjectTypes(ctx context.Context, root string, notes []gitAINote) ([]string, error) {
	var input strings.Builder
	for _, note := range notes {
		input.WriteString(note.target + "\n")
	}
	out, err := readGit(ctx, root, 8<<20, strings.NewReader(input.String()), "cat-file", "--batch-check=%(objectname) %(objecttype)")
	if err != nil {
		return nil, err
	}
	rows := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(rows) != len(notes) {
		return nil, errors.New("git returned an incomplete authorship note target list")
	}
	for i, row := range rows {
		sha, objectType, _ := strings.Cut(row, " ")
		if sha != notes[i].target || objectType == "" {
			return nil, errors.New("git returned an invalid authorship note target")
		}
		rows[i] = objectType
	}
	return rows, nil
}

func safeNoteLabel(value string) string {
	if len(value) > 250 || !safeNoteText(value) {
		return ""
	}
	return value
}

func safeNoteText(value string) bool {
	return !strings.ContainsFunc(value, unicode.IsControl) && (redact.Redactor{}).Text(value) == value
}

func stageNotes(ctx context.Context, conn *sql.Conn, root string, notes []gitAINote, report *Report) error {
	if len(notes) == 0 {
		return nil
	}
	types, err := noteObjectTypes(ctx, root, notes)
	if err != nil {
		return err
	}
	insert, err := conn.PrepareContext(ctx, `INSERT OR IGNORE INTO temp.git_ai_import
		(commit_sha,path,start_line,end_line,contributor,tool,model,conversation) VALUES(?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer insert.Close()
	for i, note := range notes {
		if types[i] != "commit" {
			report.Skipped = append(report.Skipped, note.target+": target is not a local commit")
			continue
		}
		data, err := readGit(ctx, root, maxNoteBytes, nil, "cat-file", "blob", note.blob)
		if errors.Is(err, errGitOutputLimit) {
			report.Skipped = append(report.Skipped, note.target+": note exceeds 4 MiB")
			continue
		}
		if err != nil {
			return fmt.Errorf("reading Git authorship note for %s: %w", note.target, err)
		}
		hints, err := ParseGitAINote(note.target, data)
		if err != nil {
			report.Skipped = append(report.Skipped, note.target+": invalid or unsupported authorship note")
			continue
		}
		for _, h := range hints {
			if manifest.Excluded(h.Path) || !manifest.Portable(h.Path) || !safeNoteText(h.Path) {
				continue
			}
			if _, err := insert.ExecContext(ctx, h.Commit, h.Path, h.StartLine, h.EndLine,
				h.Contributor, safeNoteLabel(h.Tool), safeNoteLabel(h.Model), h.Session); err != nil {
				return err
			}
		}
	}
	return nil
}

// ImportGitAI refreshes local hints from the Git notes currently available.
// Git objects and refs are only read. One transaction replaces stale hints.
func ImportGitAI(ctx context.Context, db *sql.DB, root string) (Report, error) {
	report := Report{Source: SourceGitAI, Ref: GitAINotesRef, Skipped: []string{}}
	tip, err := notesTip(ctx, root)
	if err != nil {
		return report, err
	}
	notes, err := snapshotNotes(ctx, root, tip)
	if err != nil {
		return report, err
	}
	report.Notes = len(notes)
	conn, err := db.Conn(ctx)
	if err != nil {
		return report, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `CREATE TEMP TABLE git_ai_import (
		commit_sha TEXT NOT NULL, path TEXT NOT NULL, start_line INTEGER NOT NULL, end_line INTEGER NOT NULL,
		contributor TEXT NOT NULL, tool TEXT NOT NULL, model TEXT NOT NULL, conversation TEXT NOT NULL,
		PRIMARY KEY(commit_sha,path,start_line,end_line,conversation)) WITHOUT ROWID`); err != nil {
		return report, err
	}
	defer conn.ExecContext(context.Background(), `DROP TABLE temp.git_ai_import`)
	if err := stageNotes(ctx, conn, root, notes, &report); err != nil {
		return report, err
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	if err := replaceNotes(ctx, tx, &report); err != nil {
		return report, err
	}
	current, err := notesTip(ctx, root)
	if err != nil {
		return report, err
	}
	if current != tip {
		return report, errors.New("git-ai notes changed during import. Run the import again")
	}
	return report, tx.Commit()
}

func replaceNotes(ctx context.Context, tx *sql.Tx, report *Report) error {
	removed, err := tx.ExecContext(ctx, `DELETE FROM imported_attributions WHERE source=? AND NOT EXISTS (
		SELECT 1 FROM temp.git_ai_import AS hint WHERE
		(hint.commit_sha,hint.path,hint.start_line,hint.end_line,hint.conversation) =
		(imported_attributions.commit_sha,imported_attributions.path,imported_attributions.start_line,
		 imported_attributions.end_line,imported_attributions.conversation))`, SourceGitAI)
	if err != nil {
		return err
	}
	saved, err := tx.ExecContext(ctx, `INSERT INTO imported_attributions
		(source,commit_sha,path,start_line,end_line,contributor,tool,model,conversation,imported_at)
		SELECT ?,commit_sha,path,start_line,end_line,contributor,tool,model,conversation,? FROM temp.git_ai_import WHERE true
		ON CONFLICT(source,commit_sha,path,start_line,end_line,conversation) DO UPDATE SET
		contributor=excluded.contributor, tool=excluded.tool, model=excluded.model, imported_at=excluded.imported_at
		WHERE (imported_attributions.contributor,imported_attributions.tool,imported_attributions.model)
			IS NOT (excluded.contributor,excluded.tool,excluded.model)`, SourceGitAI, time.Now().UnixMilli())
	if err != nil {
		return err
	}
	var total int64
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM temp.git_ai_import`).Scan(&total); err != nil {
		return err
	}
	changed, savedErr := saved.RowsAffected()
	deleted, removedErr := removed.RowsAffected()
	if err := errors.Join(savedErr, removedErr); err != nil {
		return err
	}
	report.Imported, report.Existing, report.Removed = int(changed), int(total-changed), int(deleted)
	return nil
}
