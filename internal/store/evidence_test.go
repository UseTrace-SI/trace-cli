package store

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// version is a row of the evidence log, as far as the triggers fill it.
type version struct{ id, status, after, body string }

func versions(t *testing.T, db *DB, subject string) []version {
	t.Helper()
	rows, err := db.Query("SELECT id,json_extract(body,'$.finding.status'),after,body FROM evidence WHERE signer='' AND subject=? ORDER BY rowid", subject)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []version
	for rows.Next() {
		var v version
		if err := rows.Scan(&v.id, &v.status, &v.after, &v.body); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func statuses(list []version) string {
	var out []string
	for _, v := range list {
		out = append(out, v.status)
	}
	return strings.Join(out, " ")
}

// Whatever changes a finding leaves a version that names the one it replaces.
func TestFindingsLeaveVersions(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO trails(id,title,kind,base_step,head_step,created_at) VALUES('t','T','feature',0,0,5)")
	exec("INSERT INTO trail_findings(trail_id,finding_id,severity,summary,file,line,status,review_head,review_pull_number,rule,agent) VALUES('t','f','high','say \"no\" <&> to é','a.go',3,'open','c1',7,'api/**','codex')")
	exec("INSERT INTO trail_findings(trail_id,finding_id,severity,summary,status) VALUES('t','other','low','x','open')")

	exec("UPDATE trail_findings SET status='dismissed', closed_head='c2', reason='by design' WHERE finding_id='f'")
	exec("UPDATE trail_findings SET severity=severity WHERE finding_id='f'") // changes nothing
	exec("UPDATE trail_findings SET status='open', closed_head='', reason='' WHERE finding_id='f'")
	got := versions(t, db, "t/f")
	if statuses(got) != "open dismissed open" {
		t.Fatalf("versions: %s", statuses(got))
	}
	if got[0].after != "" || got[1].after != got[0].id || got[2].after != got[1].id {
		t.Errorf("each version must name the one before it: %+v", got)
	}
	var body struct {
		Revision string `json:"revision"`
		Pull     int    `json:"pull_request"`
		Finding  map[string]any
	}
	if err := json.Unmarshal([]byte(got[1].body), &body); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]any{"trail": "t", "id": "f", "status": "dismissed", "severity": "high", "title": `say "no" <&> to é`, "file": "a.go", "line": 3.0,
		"rule": "api/**", "reviewer": "codex", "closed_revision": "c2", "reason": "by design"} {
		if body.Finding[key] != want {
			t.Errorf("%s: %v, want %v", key, body.Finding[key], want)
		}
	}
	if body.Revision != "c1" || body.Pull != 7 {
		t.Errorf("revision %q, pull request %d", body.Revision, body.Pull)
	}

	// Two people closed it without knowing of each other; whoever changes it
	// next has seen both.
	exec("INSERT INTO evidence(signer,id,kind,subject,after,at,body) VALUES('ben','b1','finding','t/f',?,9,'{\"finding\":{\"status\":\"resolved\"}}')", got[2].id)
	exec("INSERT INTO evidence(signer,id,kind,subject,after,at,body) VALUES('cem','c1','finding','t/f',?,9,'{\"finding\":{\"status\":\"open\"}}')", got[2].id)
	exec("UPDATE trail_findings SET severity='low' WHERE finding_id='f'")
	got = versions(t, db, "t/f")
	if last := got[len(got)-1]; last.after != "b1 c1" && last.after != "c1 b1" {
		t.Errorf("after two versions of others: %q", last.after)
	}

	// Taking over what somebody else said is no statement of our own.
	exec("INSERT INTO evidence(signer,id,kind,revision,subject,after,at,body) VALUES('ben','b2','finding','c1','t/f',?,9,?)", got[len(got)-1].id,
		`{"finding":{"status":"resolved","severity":"low","file":"a.go","line":3,"closed_revision":"c3"}}`)
	count := len(got)
	exec("UPDATE trail_findings SET status='resolved', closed_head='c3' WHERE finding_id='f'")
	if got = versions(t, db, "t/f"); len(got) != count {
		t.Errorf("the row took over ben's version and added %q", statuses(got[count:]))
	}
	// Going back to an earlier state is a change, although it was said before.
	exec("UPDATE trail_findings SET status='open', closed_head='' WHERE finding_id='f'")
	if got = versions(t, db, "t/f"); len(got) != count+1 || got[count].after != "b2" {
		t.Errorf("after opening it again: %+v", got[count:])
	}

	// A follow-up review confirmed it: the commit is the review's.
	exec("UPDATE trail_findings SET status='addressed', addressed_head='c4', addressed_at=1 WHERE finding_id='f'")
	got = versions(t, db, "t/f")
	if last := got[len(got)-1]; last.status != "addressed" || !strings.Contains(last.body, `"closed_revision":"c4"`) {
		t.Errorf("addressed: %+v", last)
	}

	exec("DELETE FROM trail_findings WHERE finding_id='f'")
	var others int
	if err := db.QueryRow("SELECT COUNT(*) FROM evidence WHERE subject='t/f' AND signer<>''").Scan(&others); err != nil {
		t.Fatal(err)
	}
	if got = versions(t, db, "t/f"); len(got) != 0 || others != 3 || len(versions(t, db, "t/other")) != 1 {
		t.Errorf("after deleting the finding: %d own versions, %d of others", len(got), others)
	}
}
