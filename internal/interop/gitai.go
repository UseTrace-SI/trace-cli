// Package interop reads other provenance tools' Git metadata, read-only.
package interop

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// GitAINotesRef is the notes ref the Git AI Standard v3.0.0 requires
// (https://github.com/git-ai-project/git-ai/blob/main/specs/git_ai_standard_v3.0.0.md).
const GitAINotesRef = "refs/notes/ai"

// SourceGitAI names git-ai hints in imported_attributions.
const SourceGitAI = "git-ai"

const (
	maxNoteBytes = 4 << 20
	maxNotes     = 100000
	// MaxHintsPerNote and MaxHintsPerPath bound what one note can store;
	// ranges past either limit are dropped.
	MaxHintsPerNote = 20000
	MaxHintsPerPath = 2000
)

// Hint is one imported attributed range of a file as committed in Commit.
type Hint struct {
	// Source is the hint's origin, SourceGitAI or SourceTraceNotes.
	Source               string
	Commit, Path         string
	StartLine, EndLine   int
	Contributor          string // "ai" or "human"
	Tool, Model, Session string
	// Signature is the Trace note's signature status (valid, unknown-key or
	// unsigned) and Signer the key ID that signed it; both are empty for
	// git-ai notes.
	Signature, Signer string
	// CarriedFrom is the pull request commit a carried Trace note took this
	// range from; empty for a note written where the line was recorded.
	CarriedFrom string
	// Evidence is set when the note says the lines were tied to the turn only
	// by when they changed ("command" or "turn").
	Evidence string
	// Intent is the turn's one-line intent, when the Trace note carries it.
	Intent string
}

// Report summarizes an import.
type Report struct {
	Source   string   `json:"source"`
	Ref      string   `json:"ref"`
	Notes    int      `json:"notes"`
	Imported int      `json:"imported"`
	Existing int      `json:"already_imported"`
	Removed  int      `json:"removed"`
	Skipped  []string `json:"skipped"`
}

type agentID struct {
	Tool  string `json:"tool"`
	ID    string `json:"id"`
	Model string `json:"model"`
}

type gitAIMetadata struct {
	SchemaVersion string `json:"schema_version"`
	BaseCommitSHA string `json:"base_commit_sha"`
	Prompts       map[string]struct {
		AgentID *agentID `json:"agent_id"`
	} `json:"prompts"`
	Sessions map[string]struct {
		AgentID *agentID `json:"agent_id"`
	} `json:"sessions"`
	Humans map[string]struct {
		Author string `json:"author"`
	} `json:"humans"`
}

var (
	sessionKey = regexp.MustCompile(`^(s_[0-9a-f]{14})::t_[0-9a-f]{14}$`)
	humanKey   = regexp.MustCompile(`^h_[0-9a-f]{14}$`)
	legacyKey  = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

// ParseGitAINote parses one authorship log attached to commit. Ranges whose
// key cannot be resolved in the metadata are skipped. Human authors' names
// and emails are not kept.
func ParseGitAINote(commit string, note []byte) ([]Hint, error) {
	text := strings.ReplaceAll(string(note), "\r\n", "\n")
	attest, meta, ok := strings.Cut(text, "\n---\n")
	if !ok {
		if rest, found := strings.CutPrefix(text, "---\n"); found {
			attest, meta, ok = "", rest, true
		}
	}
	if !ok {
		return nil, errors.New("missing --- separator")
	}
	var md gitAIMetadata
	if err := json.Unmarshal([]byte(meta), &md); err != nil {
		return nil, fmt.Errorf("parsing metadata: %w", err)
	}
	if !strings.HasPrefix(md.SchemaVersion, "authorship/3.") {
		return nil, fmt.Errorf("unsupported schema_version %q", md.SchemaVersion)
	}
	var hints []Hint
	perPath := map[string]int{}
	path := ""
	sc := bufio.NewScanner(strings.NewReader(attest))
	sc.Buffer(make([]byte, 64<<10), maxNoteBytes)
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !strings.HasPrefix(line, " ") {
			path = line
			if strings.HasPrefix(line, `"`) {
				unq, err := strconv.Unquote(line)
				if err != nil {
					path = ""
					continue
				}
				path = unq
			}
			continue
		}
		entry, found := strings.CutPrefix(line, "  ")
		if !found || path == "" {
			continue
		}
		key, ranges, found := strings.Cut(entry, " ")
		if !found {
			continue
		}
		h := Hint{Source: SourceGitAI, Commit: commit, Path: path}
		switch {
		case sessionKey.MatchString(key):
			s, ok := md.Sessions[sessionKey.FindStringSubmatch(key)[1]]
			if !ok || s.AgentID == nil {
				continue
			}
			h.Contributor, h.Tool, h.Model, h.Session = "ai", s.AgentID.Tool, s.AgentID.Model, sessionKey.FindStringSubmatch(key)[1]
		case humanKey.MatchString(key):
			if _, ok := md.Humans[key]; !ok {
				continue
			}
			h.Contributor, h.Session = "human", key
		case legacyKey.MatchString(key):
			p, ok := md.Prompts[key]
			if !ok || p.AgentID == nil {
				continue
			}
			h.Contributor, h.Tool, h.Model, h.Session = "ai", p.AgentID.Tool, p.AgentID.Model, key
		default:
			continue
		}
		for _, r := range strings.Split(ranges, ",") {
			a, b, isRange := strings.Cut(r, "-")
			start, err1 := strconv.Atoi(a)
			end := start
			var err2 error
			if isRange {
				end, err2 = strconv.Atoi(b)
			}
			if err1 != nil || err2 != nil || start < 1 || end < start {
				continue
			}
			if len(hints) >= MaxHintsPerNote {
				return hints, nil
			}
			if perPath[path] >= MaxHintsPerPath {
				break
			}
			perPath[path]++
			h.StartLine, h.EndLine = start, end
			hints = append(hints, h)
		}
	}
	return hints, sc.Err()
}

// HintsFor returns the imported git-ai hints for path as committed in commit.
func HintsFor(db querier, commit, path string) ([]Hint, error) {
	return SourceHintsFor(db, SourceGitAI, commit, path)
}

type querier interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

// SourceHintsFor returns source's imported hints for path as committed in commit.
func SourceHintsFor(db querier, source, commit, path string) ([]Hint, error) {
	if !safeNoteText(path) {
		return nil, nil
	}
	const fields = `SELECT start_line,end_line,contributor,tool,model,conversation,signature,signer,carried_from,intent,`
	const query = ` FROM imported_attributions WHERE source=? AND commit_sha=? AND path=? ORDER BY start_line,end_line LIMIT ?`
	rows, err := db.Query(fields+"evidence"+query, source, commit, path, MaxHintsPerPath+1)
	if err != nil {
		// A read-only dashboard on 0.0.3 has no timing evidence column.
		// Keep the common path to a single query. Never omit the field if
		// the schema claims to have it, even when that query failed.
		var version int
		if db.QueryRow("SELECT max(version) FROM schema_version").Scan(&version) == nil && version < 33 {
			rows, err = db.Query(fields+"''"+query, source, commit, path, MaxHintsPerPath+1)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("reading hints: %w", err)
	}
	var out []Hint
	for rows.Next() {
		h := Hint{Source: source, Commit: commit, Path: path}
		if err := rows.Scan(&h.StartLine, &h.EndLine, &h.Contributor, &h.Tool, &h.Model, &h.Session, &h.Signature, &h.Signer, &h.CarriedFrom, &h.Intent, &h.Evidence); err != nil {
			rows.Close()
			return nil, err
		}
		h.Tool, h.Model, h.Session = safeNoteLabel(h.Tool), safeNoteLabel(h.Model), safeNoteLabel(h.Session)
		h.Signature, h.Signer = safeNoteLabel(h.Signature), safeNoteLabel(h.Signer)
		if !commitID(h.CarriedFrom) {
			h.CarriedFrom = ""
		}
		h.Evidence = safeNoteLabel(h.Evidence)
		out = append(out, h)
	}
	return out, errors.Join(rows.Err(), rows.Close())
}
