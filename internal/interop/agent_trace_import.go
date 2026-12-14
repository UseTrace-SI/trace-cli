package interop

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// SourceAgentTrace names hints imported from Agent Trace records that
// another tool wrote (https://agent-trace.dev).
const SourceAgentTrace = "agent-trace"

// agentTraceRecord is the part of an Agent Trace record (spec 0.1) an
// import reads. Line numbers refer to the file at vcs.revision.
type agentTraceRecord struct {
	Version string `json:"version"`
	ID      string `json:"id"`
	VCS     *struct {
		Type     string `json:"type"`
		Revision string `json:"revision"`
	} `json:"vcs"`
	Tool *struct {
		Name string `json:"name"`
	} `json:"tool"`
	Files []struct {
		Path          string `json:"path"`
		Conversations []struct {
			URL         string                 `json:"url"`
			Contributor *agentTraceContributor `json:"contributor"`
			Ranges      []struct {
				StartLine   int                    `json:"start_line"`
				EndLine     int                    `json:"end_line"`
				Contributor *agentTraceContributor `json:"contributor"`
			} `json:"ranges"`
		} `json:"conversations"`
	} `json:"files"`
	// Metadata["dev.usetrace"].turns names the agent of each Trace turn
	// URL in records Trace itself exported.
	Metadata struct {
		Trace struct {
			Turns map[string]struct {
				Agent string `json:"agent"`
			} `json:"turns"`
		} `json:"dev.usetrace"`
	} `json:"metadata"`
}

type agentTraceContributor struct {
	Type    string `json:"type"`
	ModelID string `json:"model_id"`
}

// decodeAgentTrace reads Agent Trace records written as JSON Lines, as one
// (possibly indented) record, or as a JSON array of records. The spec
// leaves storage to each tool, so all three are accepted. In JSON Lines a
// line that is not JSON, such as one cut short by an interrupted append, is
// returned in skipped and the other lines still count.
func decodeAgentTrace(data []byte) (records []json.RawMessage, skipped []string, err error) {
	trimmed := bytes.TrimLeft(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), " \t\r\n")
	if bytes.HasPrefix(trimmed, []byte("[")) {
		if err := json.Unmarshal(trimmed, &records); err != nil {
			return nil, nil, fmt.Errorf("reading the record array: %w", err)
		}
		if len(records) > maxNotes {
			return nil, nil, fmt.Errorf("more than %d records", maxNotes)
		}
		return records, nil, nil
	}
	dec := json.NewDecoder(bufio.NewReader(bytes.NewReader(trimmed)))
	for {
		var raw json.RawMessage
		err := dec.Decode(&raw)
		if errors.Is(err, io.EOF) {
			return records, nil, nil
		}
		if err != nil {
			break
		}
		records = append(records, raw)
		if len(records) > maxNotes {
			return nil, nil, fmt.Errorf("more than %d records", maxNotes)
		}
	}
	// The stream is not well-formed: read it as JSON Lines, one record per
	// line, so one bad line does not lose the rest.
	records = records[:0]
	for i, line := range bytes.Split(trimmed, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		if !json.Valid(line) {
			skipped = append(skipped, fmt.Sprintf("line %d: not JSON", i+1))
			continue
		}
		records = append(records, json.RawMessage(line))
		if len(records) > maxNotes {
			return nil, nil, fmt.Errorf("more than %d records", maxNotes)
		}
	}
	if len(records) == 0 {
		return nil, skipped, errors.New("no readable record: the file is not JSON, JSON Lines or a JSON array")
	}
	return records, skipped, nil
}

// agentTraceHints turns one record into hints for commit. The tool is the
// record's tool.name, or the agent Trace's own metadata names for the
// conversation. Ranges whose contributor is mixed or unknown are counted,
// not imported: blame needs a side.
func agentTraceHints(rec agentTraceRecord, commit string) (hints []Hint, unattributed int) {
	tool := ""
	if rec.Tool != nil {
		tool = rec.Tool.Name
	}
	perPath := map[string]int{}
	for _, f := range rec.Files {
		for _, c := range f.Conversations {
			for _, r := range c.Ranges {
				who := c.Contributor
				if r.Contributor != nil {
					who = r.Contributor
				}
				if who == nil || (who.Type != "ai" && who.Type != "human") {
					unattributed++
					continue
				}
				if r.StartLine < 1 || r.EndLine < r.StartLine || f.Path == "" {
					continue
				}
				if len(hints) >= MaxHintsPerNote {
					return hints, unattributed
				}
				if perPath[f.Path] >= MaxHintsPerPath {
					continue
				}
				perPath[f.Path]++
				h := Hint{Source: SourceAgentTrace, Commit: commit, Path: f.Path, StartLine: r.StartLine, EndLine: r.EndLine,
					Contributor: who.Type, Session: c.URL}
				if who.Type == "ai" {
					h.Tool, h.Model = tool, who.ModelID
					if agent := rec.Metadata.Trace.Turns[c.URL].Agent; agent != "" {
						h.Tool = agent
					}
				} else {
					h.Session = HumanSession
				}
				if len(h.Session) > 250 || !safeNoteText(h.Session) {
					h.Session = ""
				}
				hints = append(hints, h)
			}
		}
	}
	return hints, unattributed
}

// commitsFor resolves full commit IDs with one git process. A revision that
// is not a commit in this repository maps to "".
func commitsFor(ctx context.Context, root string, revisions []string) (map[string]string, error) {
	out := map[string]string{}
	var input strings.Builder
	var asked []string
	for _, rev := range revisions {
		if _, done := out[rev]; done {
			continue
		}
		out[rev] = ""
		lower := strings.ToLower(rev)
		if !commitID(lower) {
			continue
		}
		asked = append(asked, rev)
		input.WriteString(lower + "\n")
	}
	if len(asked) == 0 {
		return out, nil
	}
	data, err := readGit(ctx, root, int64(len(asked))*256, strings.NewReader(input.String()),
		"cat-file", "--batch-check=%(objectname) %(objecttype)")
	if err != nil {
		return nil, fmt.Errorf("resolving record revisions: %w", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != len(asked) {
		return nil, fmt.Errorf("resolving record revisions: %d answers for %d revisions", len(lines), len(asked))
	}
	for i, line := range lines {
		if name, kind, ok := strings.Cut(line, " "); ok && kind == "commit" && strings.EqualFold(name, asked[i]) {
			out[asked[i]] = strings.ToLower(name)
		}
	}
	return out, nil
}

// ImportAgentTrace replaces the hints imported from Agent Trace records
// with the records in data. Each record must name a Git commit of this
// repository as vcs.revision; others are reported as skipped. name labels
// the input in the report.
func ImportAgentTrace(ctx context.Context, db *sql.DB, root, name string, data []byte) (Report, error) {
	report := Report{Source: SourceAgentTrace, Ref: name, Skipped: []string{}}
	raws, bad, err := decodeAgentTrace(data)
	if err != nil {
		return report, err
	}
	report.Skipped = append(report.Skipped, bad...)
	report.Notes = len(raws)
	records := make([]agentTraceRecord, len(raws))
	unreadable := map[int]bool{}
	var revisions []string
	for i, raw := range raws {
		if err := json.Unmarshal(raw, &records[i]); err != nil {
			unreadable[i] = true
			report.Skipped = append(report.Skipped, fmt.Sprintf("record %d: not an Agent Trace record: %v", i+1, err))
			continue
		}
		if records[i].VCS != nil {
			revisions = append(revisions, records[i].VCS.Revision)
		}
	}
	commits, err := commitsFor(ctx, root, revisions)
	if err != nil {
		return report, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return report, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, createStaging); err != nil {
		return report, err
	}
	defer conn.ExecContext(context.Background(), `DROP TABLE temp.notes_import`)
	insert, err := conn.PrepareContext(ctx, insertStaging)
	if err != nil {
		return report, err
	}
	defer insert.Close()
	for i, rec := range records {
		label := fmt.Sprintf("record %d", i+1)
		if rec.ID != "" && safeNoteText(rec.ID) && len(rec.ID) <= 64 {
			label += " (" + rec.ID + ")"
		}
		switch {
		case unreadable[i]:
			continue
		case !strings.HasPrefix(rec.Version, "0.") && !strings.HasPrefix(rec.Version, "1."):
			report.Skipped = append(report.Skipped, label+": unsupported version "+fmt.Sprintf("%q", safeNoteLabel(rec.Version)))
			continue
		case rec.VCS == nil || rec.VCS.Type != "git":
			report.Skipped = append(report.Skipped, label+": no Git revision; its line numbers cannot be placed")
			continue
		case commits[rec.VCS.Revision] == "":
			report.Skipped = append(report.Skipped, label+": revision is not a commit in this repository")
			continue
		}
		hints, unattributed := agentTraceHints(rec, commits[rec.VCS.Revision])
		if unattributed > 0 {
			report.Skipped = append(report.Skipped, fmt.Sprintf("%s: %d mixed or unknown ranges not imported", label, unattributed))
		}
		for _, h := range hints {
			if err := stageHint(ctx, insert, h); err != nil {
				return report, err
			}
		}
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	if err := replaceNotes(ctx, tx, SourceAgentTrace, &report); err != nil {
		return report, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO imported_refs(source,tip,imported_at) VALUES(?,?,?)
		ON CONFLICT(source) DO UPDATE SET tip=excluded.tip, imported_at=excluded.imported_at`,
		SourceAgentTrace, name, time.Now().UnixMilli()); err != nil {
		return report, err
	}
	return report, tx.Commit()
}
