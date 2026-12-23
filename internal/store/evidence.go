package store

import (
	"database/sql"
	"strings"
)

// evidenceTable is the log of review evidence that a team can share: the
// statements of others as they came, and those of this computer, which name
// no signer. Personal sync does not upload it.
//
// A finding has one row for each time it changed. after names the rows that
// were current then, so a row that no other one names is current now.
const evidenceTable = `CREATE TABLE IF NOT EXISTS evidence (
  signer TEXT NOT NULL DEFAULT '',
  id TEXT NOT NULL,
  kind TEXT NOT NULL,
  revision TEXT NOT NULL DEFAULT '',
  subject TEXT NOT NULL DEFAULT '',
  after TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL DEFAULT 0,
  body TEXT NOT NULL,
  source TEXT NOT NULL DEFAULT '',
  received_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (signer, id)
);
CREATE INDEX IF NOT EXISTS evidence_subject ON evidence(subject);
CREATE INDEX IF NOT EXISTS evidence_kind ON evidence(kind, revision);
CREATE INDEX IF NOT EXISTS evidence_expiry ON evidence(expires_at) WHERE expires_at>0;
CREATE INDEX IF NOT EXISTS evidence_file ON evidence(` + EvidenceFile + `) WHERE kind='finding';
CREATE INDEX IF NOT EXISTS evidence_closed ON evidence(` + EvidenceClosed + `) WHERE kind='finding';`

// What a version of a finding says about its place, as the log is indexed.
const (
	EvidenceFile   = `COALESCE(json_extract(body,'$.finding.file'),'')`
	EvidenceClosed = `COALESCE(json_extract(body,'$.finding.closed_revision'),'')`
)

// findingVersion adds a version of the finding in ROW. It has no signature and
// takes its ID and time from the row's columns.
const findingVersion = `INSERT INTO evidence(signer,id,kind,revision,subject,after,at,body)
SELECT '',lower(hex(randomblob(16))),'finding',ROW.review_head,ROW.trail_id||'/'||ROW.finding_id,
  COALESCE((SELECT group_concat(v.id,' ') FROM evidence v WHERE v.subject=ROW.trail_id||'/'||ROW.finding_id AND ` + isCurrent + `),''),
  WHEN_AT,
  json_object('trace_evidence',1,'kind','finding','revision',ROW.review_head,'pull_request',ROW.review_pull_number,
    'finding',json_object('trail',ROW.trail_id,'id',ROW.finding_id,'status',ROW.status,'severity',ROW.severity,
      'title',ROW.summary,'file',COALESCE(ROW.file,''),'line',COALESCE(ROW.line,0),'rule',ROW.rule,'reviewer',ROW.agent,
      'closed_revision',` + closedAt + `,'reason',` + closedWhy + `))`

// closedAt and closedWhy are empty for an open finding, also when a program
// from before these columns opened it again and left them as they were.
const (
	closedAt  = `CASE ROW.status WHEN 'open' THEN '' WHEN 'addressed' THEN ROW.addressed_head ELSE ROW.closed_head END`
	closedWhy = `CASE ROW.status WHEN 'open' THEN '' ELSE ROW.reason END`
)

// isCurrent tells for a version v whether no other one replaced it.
const isCurrent = `NOT EXISTS (SELECT 1 FROM evidence w WHERE w.subject=v.subject AND instr(' '||w.after||' ',' '||v.id||' ')>0)`

// alreadySaid tells whether a current version says the same as ROW. It is so
// after the row took over what somebody else decided.
const alreadySaid = `EXISTS (SELECT 1 FROM evidence v WHERE v.subject=ROW.trail_id||'/'||ROW.finding_id AND ` + isCurrent + `
  AND v.revision=ROW.review_head AND json_extract(v.body,'$.finding.status')=ROW.status AND json_extract(v.body,'$.finding.severity')=ROW.severity
  AND COALESCE(json_extract(v.body,'$.finding.title'),'') IN ('',ROW.summary)
  AND COALESCE(json_extract(v.body,'$.finding.file'),'')=COALESCE(ROW.file,'') AND COALESCE(json_extract(v.body,'$.finding.line'),0)=COALESCE(ROW.line,0)
  AND COALESCE(json_extract(v.body,'$.finding.closed_revision'),'')=` + closedAt + `
  AND COALESCE(json_extract(v.body,'$.finding.reason'),'')=` + closedWhy + `)`

const sqlNow = `CAST((julianday('now')-2440587.5)*86400000 AS INTEGER)`

func addEvidence(tx *sql.Tx) error {
	for _, column := range []string{"closed_head", "reason"} {
		present, err := hasColumn(tx, "trail_findings", column)
		if err != nil {
			return err
		}
		if present {
			continue
		}
		if _, err := tx.Exec("ALTER TABLE trail_findings ADD COLUMN " + column + " TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	fill := func(text, row, at string) string {
		return strings.NewReplacer("ROW.", row+".", "WHEN_AT", at).Replace(text)
	}
	triggers := evidenceTable
	for _, event := range []string{"INSERT", "UPDATE"} {
		triggers += "\nCREATE TRIGGER IF NOT EXISTS trail_findings_" + strings.ToLower(event) + " AFTER " + event +
			" ON trail_findings WHEN NOT " + fill(alreadySaid, "NEW", "") + "\nBEGIN\n" + fill(findingVersion, "NEW", sqlNow) + ";\nEND;"
	}
	triggers += `
CREATE TRIGGER IF NOT EXISTS trail_findings_delete AFTER DELETE ON trail_findings
BEGIN DELETE FROM evidence WHERE signer='' AND subject=OLD.trail_id||'/'||OLD.finding_id; END;`
	if _, err := tx.Exec(triggers); err != nil {
		return err
	}
	// Findings from before the log get one version, with the best time known.
	_, err := tx.Exec(fill(findingVersion, "f", "MAX(f.addressed_at,COALESCE((SELECT MAX(t.updated_at,t.created_at) FROM trails t WHERE t.id=f.trail_id),0),1)") +
		" FROM trail_findings f WHERE NOT " + fill(alreadySaid, "f", ""))
	return err
}
