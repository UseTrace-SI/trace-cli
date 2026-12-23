package evidence

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
)

// FromNotes is the source of statements from the repository's evidence notes.
const FromNotes = "git"

const refreshed = "trace-evidence" // in imported_refs

// Refresh takes in the repository's evidence notes and never asks a remote.
// It reads what changed since the last time, and judges everything again when
// the trusted keys or the rules are different. Both are read at the trusted
// branch, so they are asked for only when that moved.
func Refresh(ctx context.Context, db *sql.DB, root string, team func() notesig.Trust, rules func(context.Context) (Rules, error)) (Received, error) {
	tip, err := gitx.EvidenceTip(ctx, root)
	if err != nil {
		return Received{}, err
	}
	if tip == "" {
		// Statements can come from files as well.
		var any bool
		if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM evidence WHERE signer<>'')").Scan(&any); err != nil || !any {
			return Received{}, err
		}
	}
	now := seen{notes: tip, key: ownKey()}
	now.trusted, _ = gitx.TrustedTip(root) // there may be no commit yet
	var stored string
	if err := db.QueryRowContext(ctx, "SELECT tip FROM imported_refs WHERE source=?", refreshed).Scan(&stored); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Received{}, fmt.Errorf("reading shared evidence: %w", err)
	}
	last := parseSeen(stored)
	now.judged = last.judged
	if now == last && last.judged != "" {
		return Received{}, nil
	}
	allowed, err := rules(ctx)
	if err != nil {
		return Received{}, fmt.Errorf("reading what may not be shared: %w", err)
	}
	trust := team()
	sum := sha256.Sum256([]byte(trust.Fingerprint() + "\n" + allowed.ID))
	now.judged = hex.EncodeToString(sum[:16])
	since := last.notes
	if now.judged != last.judged {
		since, allowed.Again = "", true
	}
	notes, err := gitx.EvidenceSince(ctx, root, since)
	if err != nil {
		return Received{}, err
	}
	var lines [][]byte
	for _, commit := range slices.Sorted(maps.Keys(notes)) {
		lines = append(lines, notes[commit]...)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Received{}, err
	}
	defer tx.Rollback()
	report, err := Receive(ctx, tx, NewReader(tx, trust), FromNotes, lines, allowed)
	if err != nil {
		return report, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO imported_refs(source,tip,imported_at) VALUES(?,?,?)
		ON CONFLICT(source) DO UPDATE SET tip=excluded.tip, imported_at=excluded.imported_at`, refreshed, now.String(), time.Now().UnixMilli()); err != nil {
		return report, fmt.Errorf("storing shared evidence: %w", err)
	}
	return report, tx.Commit()
}

// seen says what the log was brought up to date with: the notes, the trusted
// branch and this computer's key, and by which keys and rules it was judged.
type seen struct{ notes, trusted, key, judged string }

func (s seen) String() string {
	return strings.Join([]string{s.notes, s.trusted, s.key, s.judged}, "/")
}

func parseSeen(text string) seen {
	parts := strings.Split(text, "/")
	if len(parts) != 4 {
		return seen{}
	}
	return seen{parts[0], parts[1], parts[2], parts[3]}
}

func ownKey() string {
	key, ok, err := notesig.LoadKey()
	if err != nil || !ok {
		return ""
	}
	return notesig.KeyID(key.Public().(ed25519.PublicKey))
}

// ByFile applies a rule about files to statements: only findings name one.
func ByFile(withhold func(file string) string) func(Statement) string {
	return func(s Statement) string {
		if s.Finding == nil {
			return ""
		}
		return withhold(s.Finding.File)
	}
}
