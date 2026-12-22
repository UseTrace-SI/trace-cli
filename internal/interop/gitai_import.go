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
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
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

// notesSource describes one notes ref Trace reads attribution hints from.
type notesSource struct {
	name, ref, label string
	maxBytes         int64
	parse            func(commit string, note []byte) ([]Hint, error)
	// remotes also reads the copies fetched from remotes, after ref.
	remotes bool
	// keySuffix is added to the refresh key: whatever else, besides the
	// refs, changes what the notes mean.
	keySuffix string
}

var (
	gitAINotes = notesSource{name: SourceGitAI, ref: GitAINotesRef, label: "git-ai", maxBytes: maxNoteBytes, parse: ParseGitAINote}
	traceNotes = notesSource{name: SourceTraceNotes, ref: gitx.NotesRef, label: "Trace", maxBytes: gitx.MaxNoteBytes, parse: ParseTraceNote, remotes: true}
)

// noteRefs returns the tips of src's notes refs in reading order (its own ref
// first) and a key that changes whenever any of them moves.
func noteRefs(ctx context.Context, root string, src notesSource) ([]string, string, error) {
	args := []string{"for-each-ref", "--format=%(objectname) %(refname)", src.ref}
	if src.remotes {
		args = append(args, gitx.RemoteNotesPrefix)
	}
	out, err := readGit(ctx, root, 1<<20, nil, args...)
	if err != nil {
		return nil, "", err
	}
	var local, key string
	var remote []string
	var remoteKey strings.Builder
	for line := range strings.SplitSeq(string(out), "\n") {
		sha, ref, _ := strings.Cut(line, " ")
		own := ref == src.ref
		if !own && (!src.remotes || !gitx.IsTraceNotesRef(ref)) {
			continue
		}
		if !gitx.ValidSHA(sha) {
			return nil, "", errors.New("invalid Git authorship notes ref")
		}
		if own {
			local, key = sha, sha+" "+ref+"\n"
		} else {
			remote = append(remote, sha)
			remoteKey.WriteString(sha + " " + ref + "\n")
		}
	}
	var tips []string
	if local != "" {
		tips = append(tips, local)
	}
	return append(tips, remote...), key + remoteKey.String(), nil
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

// createStaging is the temporary table an import fills before one
// transaction replaces the source's stored hints with it.
const createStaging = `CREATE TEMP TABLE notes_import (
		commit_sha TEXT NOT NULL, path TEXT NOT NULL, start_line INTEGER NOT NULL, end_line INTEGER NOT NULL,
		contributor TEXT NOT NULL, tool TEXT NOT NULL, model TEXT NOT NULL, conversation TEXT NOT NULL,
		signature TEXT NOT NULL, signer TEXT NOT NULL, carried_from TEXT NOT NULL, intent TEXT NOT NULL, evidence TEXT NOT NULL,
		PRIMARY KEY(commit_sha,path,start_line,end_line,conversation)) WITHOUT ROWID`

const insertStaging = `INSERT OR IGNORE INTO temp.notes_import
		(commit_sha,path,start_line,end_line,contributor,tool,model,conversation,signature,signer,carried_from,intent,evidence) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`

// stageHint stages h unless its path is a credential, ignored, unportable
// or unsafe to show.
func stageHint(ctx context.Context, insert *sql.Stmt, h Hint) error {
	if manifest.Excluded(h.Path) || !manifest.Portable(h.Path) || !safeNoteText(h.Path) {
		return nil
	}
	_, err := insert.ExecContext(ctx, h.Commit, h.Path, h.StartLine, h.EndLine,
		h.Contributor, safeNoteLabel(h.Tool), safeNoteLabel(h.Model), h.Session, h.Signature, h.Signer, h.CarriedFrom, h.Intent, safeNoteLabel(h.Evidence))
	return err
}

func stageNotes(ctx context.Context, conn *sql.Conn, root string, src notesSource, notes []gitAINote, report *Report) error {
	if len(notes) == 0 {
		return nil
	}
	types, err := noteObjectTypes(ctx, root, notes)
	if err != nil {
		return err
	}
	insert, err := conn.PrepareContext(ctx, insertStaging)
	if err != nil {
		return err
	}
	defer insert.Close()
	for i, note := range notes {
		if types[i] != "commit" {
			report.Skipped = append(report.Skipped, note.target+": target is not a local commit")
			continue
		}
		data, err := readGit(ctx, root, src.maxBytes, nil, "cat-file", "blob", note.blob)
		if errors.Is(err, errGitOutputLimit) {
			report.Skipped = append(report.Skipped, fmt.Sprintf("%s: note exceeds %d MiB", note.target, src.maxBytes>>20))
			continue
		}
		if err != nil {
			return fmt.Errorf("reading %s note for %s: %w", src.label, note.target, err)
		}
		hints, err := src.parse(note.target, data)
		if err != nil {
			reason := "invalid or unsupported authorship note"
			if src.name == SourceTraceNotes {
				reason = err.Error()
			}
			report.Skipped = append(report.Skipped, note.target+": "+reason)
			continue
		}
		for _, h := range hints {
			if err := stageHint(ctx, insert, h); err != nil {
				return err
			}
		}
	}
	return nil
}

// ImportGitAI refreshes local hints from the Git notes currently available.
// Git objects and refs are only read. One transaction replaces stale hints.
func ImportGitAI(ctx context.Context, db *sql.DB, root string) (Report, error) {
	report, _, err := importNotes(ctx, db, root, gitAINotes, false)
	return report, err
}

// RefreshTraceNotes brings the local hints from refs/notes/trace up to date.
// It reads the notes only when the ref has moved since the last refresh and
// reports whether any Trace note hints are available afterwards.
func RefreshTraceNotes(ctx context.Context, db *sql.DB, root string) (Report, bool, error) {
	trust, _ := notesig.RepositoryTrust(root)
	return RefreshTraceNotesWith(ctx, db, root, trust)
}

// RefreshTraceNotesWith is RefreshTraceNotes with the given trusted keys.
func RefreshTraceNotesWith(ctx context.Context, db *sql.DB, root string, trust notesig.Trust) (Report, bool, error) {
	report, _, err := importNotes(ctx, db, root, traceNotesWith(trust), true)
	if err != nil {
		return report, false, err
	}
	var any int
	err = db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM imported_attributions WHERE source=?)`, SourceTraceNotes).Scan(&any)
	return report, any == 1, err
}

// traceNotesFor reads Trace notes verified against root's trusted keys.
// Problems in the trust file are reported by `trace notes verify`; the keys
// that could be read still count.
func traceNotesFor(root string) notesSource {
	trust, _ := notesig.RepositoryTrust(root)
	return traceNotesWith(trust)
}

func traceNotesWith(trust notesig.Trust) notesSource {
	src := traceNotes
	src.parse = func(commit string, note []byte) ([]Hint, error) { return ParseVerifiedTraceNote(commit, note, trust) }
	src.keySuffix = "trust " + trust.Fingerprint() + "\n"
	return src
}

// importNotes replaces src's hints with those of the notes at its ref. With
// cached, an unchanged ref is not read again; the second result says whether
// the notes were read.
func importNotes(ctx context.Context, db *sql.DB, root string, src notesSource, cached bool) (Report, bool, error) {
	report := Report{Source: src.name, Ref: src.ref, Skipped: []string{}}
	tips, key, err := noteRefs(ctx, root, src)
	if err != nil {
		return report, false, err
	}
	key += src.keySuffix
	if cached {
		var last string
		err := db.QueryRowContext(ctx, `SELECT tip FROM imported_refs WHERE source=?`, src.name).Scan(&last)
		if err == nil && last == key {
			return report, false, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return report, false, err
		}
	}
	report, err = readNotes(ctx, db, root, src, tips, key, report)
	return report, err == nil, err
}

func readNotes(ctx context.Context, db *sql.DB, root string, src notesSource, tips []string, key string, report Report) (Report, error) {
	// A commit's note from an earlier ref (the local one) wins over a
	// fetched copy.
	var notes []gitAINote
	seen := map[string]bool{}
	for _, tip := range tips {
		snapshot, err := snapshotNotes(ctx, root, tip)
		if err != nil {
			return report, err
		}
		for _, n := range snapshot {
			if !seen[n.target] {
				seen[n.target] = true
				notes = append(notes, n)
			}
		}
		if len(notes) > maxNotes {
			return report, fmt.Errorf("more than %d notes", maxNotes)
		}
	}
	report.Notes = len(notes)
	conn, err := db.Conn(ctx)
	if err != nil {
		return report, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, createStaging); err != nil {
		return report, err
	}
	defer conn.ExecContext(context.Background(), `DROP TABLE temp.notes_import`)
	if err := stageNotes(ctx, conn, root, src, notes, &report); err != nil {
		return report, err
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	if err := replaceNotes(ctx, tx, src.name, &report); err != nil {
		return report, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO imported_refs(source,tip,imported_at) VALUES(?,?,?)
		ON CONFLICT(source) DO UPDATE SET tip=excluded.tip, imported_at=excluded.imported_at`,
		src.name, key, time.Now().UnixMilli()); err != nil {
		return report, err
	}
	_, current, err := noteRefs(ctx, root, src)
	if err != nil {
		return report, err
	}
	if current+src.keySuffix != key {
		return report, fmt.Errorf("%s notes changed during import. Run the import again", src.label)
	}
	return report, tx.Commit()
}

func replaceNotes(ctx context.Context, tx *sql.Tx, source string, report *Report) error {
	removed, err := tx.ExecContext(ctx, `DELETE FROM imported_attributions WHERE source=? AND NOT EXISTS (
		SELECT 1 FROM temp.notes_import AS hint WHERE
		(hint.commit_sha,hint.path,hint.start_line,hint.end_line,hint.conversation) =
		(imported_attributions.commit_sha,imported_attributions.path,imported_attributions.start_line,
		 imported_attributions.end_line,imported_attributions.conversation))`, source)
	if err != nil {
		return err
	}
	saved, err := tx.ExecContext(ctx, `INSERT INTO imported_attributions
		(source,commit_sha,path,start_line,end_line,contributor,tool,model,conversation,signature,signer,carried_from,intent,evidence,imported_at)
		SELECT ?,commit_sha,path,start_line,end_line,contributor,tool,model,conversation,signature,signer,carried_from,intent,evidence,? FROM temp.notes_import WHERE true
		ON CONFLICT(source,commit_sha,path,start_line,end_line,conversation) DO UPDATE SET
		contributor=excluded.contributor, tool=excluded.tool, model=excluded.model,
		signature=excluded.signature, signer=excluded.signer, carried_from=excluded.carried_from, intent=excluded.intent, evidence=excluded.evidence, imported_at=excluded.imported_at
		WHERE (imported_attributions.contributor,imported_attributions.tool,imported_attributions.model,
		       imported_attributions.signature,imported_attributions.signer,imported_attributions.carried_from,imported_attributions.intent,imported_attributions.evidence)
			IS NOT (excluded.contributor,excluded.tool,excluded.model,excluded.signature,excluded.signer,excluded.carried_from,excluded.intent,excluded.evidence)`, source, time.Now().UnixMilli())
	if err != nil {
		return err
	}
	var total int64
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM temp.notes_import`).Scan(&total); err != nil {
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
