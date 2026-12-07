package export

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionMarkdownGolden(t *testing.T) {
	t.Setenv("TRACE_HOME", t.TempDir())
	root, db, _ := fixture(t)
	for _, q := range []string{
		"UPDATE turns SET prompt='deploy with AKIAIOSFODNN7EXAMPLE now',started_at=1769178600000,ended_at=1769178660000 WHERE id='t1'",
		"UPDATE sessions SET started_at=1769178600000,ended_at=1769178700000 WHERE id='s'",
		"INSERT INTO keyframes(id,turn_id,seq,manifest_hash,tag,created_at) VALUES('k','t1',3,'h','turn',2)",
		"INSERT INTO messages(id,session_id,turn_id,role,content,at) VALUES('m1','s','t1','assistant','early draft',5),('m2','s','t1','assistant','Done: edited f.txt',6),('m3','s','t1','user','hi',7)",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	got, err := SessionMarkdown(db, root, "s")
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"AKIAIOSFODNN7EXAMPLE", ".env", "secret/key.txt"} {
		if strings.Contains(got, leak) {
			t.Fatalf("leaked %q:\n%s", leak, got)
		}
	}
	// The redaction marker's digits depend on the per-install key.
	got = redactedMarker.ReplaceAllString(got, "⟨redacted:$1⟩")
	golden := filepath.Join("testdata", "session.md")
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	ids, err := Sessions(db)
	if err != nil || len(ids) != 1 || ids[0] != "s" {
		t.Fatalf("sessions %v %v", ids, err)
	}
	latest, err := LatestSession(db)
	if err != nil || latest != "s" {
		t.Fatalf("latest session %q %v", latest, err)
	}
}

func TestSessionPRMarkdownRedacted(t *testing.T) {
	t.Setenv("TRACE_HOME", t.TempDir())
	root, db, _ := fixture(t)
	for _, q := range []string{
		"UPDATE turns SET prompt='fix | table with AKIAIOSFODNN7EXAMPLE',started_at=1769178600000,ended_at=1769178660000 WHERE id='t1'",
		"UPDATE sessions SET started_at=1769178600000,ended_at=1769178700000 WHERE id='s'",
		"INSERT INTO keyframes(id,turn_id,seq,manifest_hash,tag,created_at) VALUES('k','t1',3,'h','turn',2)",
		"INSERT INTO messages(id,session_id,turn_id,role,content,at) VALUES('m1','s','t1','assistant','Updated f.txt safely',6)",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	got, err := SessionPRMarkdown(db, root, "s")
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"AKIAIOSFODNN7EXAMPLE", ".env", "secret/key.txt"} {
		if strings.Contains(got, leak) {
			t.Fatalf("leaked %q:\n%s", leak, got)
		}
	}
	for _, want := range []string{
		"## Trace PR Summary",
		"- **Session:** `s`",
		"| # | Step | Prompt | Files |",
		`fix \| table with`,
		"`f.txt`",
		"<details>",
		"Updated f.txt safely",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in PR markdown:\n%s", want, got)
		}
	}
}

func TestSessionMarkdownIncludesTrails(t *testing.T) {
	for _, tc := range []struct {
		name   string
		trail  bool
		want   []string
		absent []string
	}{
		{
			name:   "without trail data",
			absent: []string{"## Trails", "### Trails", "Rate limit", "Hard-coded key"},
		},
		{
			name:  "with trail data",
			trail: true,
			want: []string{
				"## Trails", "### Trail `tr1`: Rate limit", "- Goal: Protect the API", "- Status: review", "- Steps: 1..3",
				"| Severity | Location | Finding | Status |",
				"| high | `f.txt:2` | Hard-coded key | open |",
				"| low | — | Odd name | resolved |",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TRACE_HOME", t.TempDir())
			root, db, _ := fixture(t)
			if _, err := db.Exec("INSERT INTO keyframes(id,turn_id,seq,manifest_hash,tag,created_at) VALUES('k','t1',3,'h','turn',2)"); err != nil {
				t.Fatal(err)
			}
			if tc.trail {
				for _, q := range []string{
					"INSERT INTO trails(id,title,kind,base_step,head_step,created_at,goal,status,updated_at) VALUES('tr1','Rate limit','feature',1,3,1,'Protect the API','review',2)",
					"INSERT INTO trail_findings(trail_id,finding_id,severity,summary,file,line,status) VALUES('tr1','f1','high','Hard-coded key','f.txt',2,'open'),('tr1','f2','low','Odd name',NULL,0,'resolved')",
				} {
					if _, err := db.Exec(q); err != nil {
						t.Fatal(err)
					}
				}
			}
			md, err := SessionMarkdown(db, root, "s")
			if err != nil {
				t.Fatal(err)
			}
			pr, err := SessionPRMarkdown(db, root, "s")
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.want {
				if !strings.Contains(md, want) {
					t.Fatalf("session markdown lacks %q:\n%s", want, md)
				}
			}
			for _, bad := range tc.absent {
				if strings.Contains(md, bad) {
					t.Fatalf("session markdown contains %q:\n%s", bad, md)
				}
			}
			if tc.trail {
				for _, want := range []string{"### Trails", "#### Trail `tr1`: Rate limit", "| high | `f.txt:2` | Hard-coded key | open |"} {
					if !strings.Contains(pr, want) {
						t.Fatalf("PR markdown lacks %q:\n%s", want, pr)
					}
				}
			} else if strings.Contains(pr, "### Trails") {
				t.Fatalf("PR markdown has a trail section without trail data:\n%s", pr)
			}
		})
	}
}
