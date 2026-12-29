package checks

import (
	"path/filepath"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/store"
	"github.com/UseTrace-SI/trace-cli/internal/verify"
)

func TestReadOnlyEvalFields(t *testing.T) {
	for _, tc := range []struct {
		name string
		ddl  string
		want string
	}{
		{"released", `ALTER TABLE trail_evals DROP COLUMN results;
			ALTER TABLE trail_evals DROP COLUMN input_state;
			DELETE FROM schema_version WHERE version>31`, ""},
		{"inputs only", `ALTER TABLE trail_evals DROP COLUMN results;
			DELETE FROM schema_version WHERE version>32`, "clean"},
		{"current", "", "clean"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "trace.db")
			db, err := store.Open(file)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err := db.Exec(`INSERT INTO trails(id,title,kind,base_step,head_step,created_at)
				VALUES('tr','Build','review',1,1,1);
				INSERT INTO trail_evals(id,trail_id,name,status,exit_code,duration_ms,command,head,created_at,input_state)
				VALUES('a','tr','build','pass',0,4,'build','head',2,'clean'); ` + tc.ddl); err != nil {
				t.Fatal(err)
			}
			reader, err := store.OpenReadOnly(file)
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			rows, err := List(t.Context(), reader, "tr")
			if err != nil || len(rows) != 1 || rows[0].InputState != tc.want || rows[0].Results != "" {
				t.Fatalf("eval fields = %+v, %v", rows, err)
			}
		})
	}
}

func TestAnOptionalRunDoesNotReplaceARequiredOne(t *testing.T) {
	evals := []Eval{
		{ID: "1", Name: "test", Status: "fail", ExitCode: 1, Head: "h", Required: true, InputState: "clean"},
		{ID: "2", Name: "test", Status: "pass", Head: "h", InputState: "clean"},
		{ID: "3", Name: "lint", Status: "pass", Head: "h", InputState: "clean"},
	}
	runs := Runs(evals)
	if len(runs) != 2 || runs[0].ID != "1" || runs[1].ID != "3" {
		t.Fatalf("runs = %+v", runs)
	}
	if v := verify.Evaluate([]string{"test"}, runs, "h", verify.Options{CleanInput: true}); v.State != verify.Failed {
		t.Fatalf("the failed required run counts as %s", v.State)
	}
}
