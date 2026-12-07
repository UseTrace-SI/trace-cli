package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
)

// trailRepo returns an initialized repository with n recorded keyframes.
func trailRepo(t *testing.T, n int) string {
	t.Helper()
	root := competitiveRepo(t)
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	hash, err := (manifest.Manifest{}).Save(e.Blobs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.DB.Exec("INSERT INTO sessions(id,agent,worktree,started_at) VALUES('s1','test',?,1)", root); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= n; i++ {
		if _, err := e.DB.Exec("INSERT INTO turns(id,session_id,seq,started_at) VALUES(?, 's1', ?, 1)", fmt.Sprintf("t%d", i), i); err != nil {
			t.Fatal(err)
		}
		if _, err := e.DB.Exec("INSERT INTO keyframes(id,turn_id,seq,manifest_hash,created_at) VALUES(?, ?, ?, ?, 1)", fmt.Sprintf("k%d", i), fmt.Sprintf("t%d", i), i, hash); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func runTrail(t *testing.T, root string, jsonOutput bool, args ...string) (string, error) {
	t.Helper()
	j := jsonOutput
	cmd := trailCommand(&root, &j)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestTrailCreateRequiresTitle(t *testing.T) {
	root := trailRepo(t, 1)
	if _, err := runTrail(t, root, false, "create"); err == nil || !strings.Contains(err.Error(), "title is required") {
		t.Fatalf("expected title error, got %v", err)
	}
}

func TestTrailCreateRequiresHistory(t *testing.T) {
	root := competitiveRepo(t)
	if _, err := runTrail(t, root, false, "create", "--title", "empty"); err == nil || !strings.Contains(err.Error(), "no recorded history") {
		t.Fatalf("expected history error, got %v", err)
	}
}

func TestTrailLifecycle(t *testing.T) {
	root := trailRepo(t, 2)

	out, err := runTrail(t, root, true, "create", "--title", "Rate limit", "--goal", "Protect the public API", "--type", "feature")
	if err != nil {
		t.Fatal(err)
	}
	var created trailRecord
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		t.Fatalf("invalid JSON: %s: %v", out, err)
	}
	if created.ID == "" || created.Title != "Rate limit" || created.Goal != "Protect the public API" ||
		created.Status != "open" || created.Kind != "feature" || created.BaseStep != 1 || created.HeadStep != 2 {
		t.Fatalf("unexpected created trail: %+v", created)
	}

	out, err = runTrail(t, root, false, "list")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Rate limit") || !strings.Contains(out, "open") {
		t.Fatalf("list output missing trail: %s", out)
	}

	out, err = runTrail(t, root, false, "show", created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Goal Protect the public API") || !strings.Contains(out, "Steps 1..2") {
		t.Fatalf("show output missing fields: %s", out)
	}

	if _, err := runTrail(t, root, false, "update", created.ID, "--status", "review", "--goal", "Revised goal"); err != nil {
		t.Fatal(err)
	}
	out, err = runTrail(t, root, true, "show", created.ID)
	if err != nil {
		t.Fatal(err)
	}
	var updated trailRecord
	if err := json.Unmarshal([]byte(out), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Status != "review" || updated.Goal != "Revised goal" {
		t.Fatalf("update not applied: %+v", updated)
	}

	out, err = runTrail(t, root, true, "list", "--status", "review")
	if err != nil {
		t.Fatal(err)
	}
	var filtered []trailRecord
	if err := json.Unmarshal([]byte(out), &filtered); err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 1 || filtered[0].ID != created.ID {
		t.Fatalf("status filter wrong: %+v", filtered)
	}

	if err := insertTrailKeyframe(t, root, 3); err != nil {
		t.Fatal(err)
	}
	out, err = runTrail(t, root, true, "extend", created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"head_step":3`) {
		t.Fatalf("extend output: %s", out)
	}

	out, err = runTrail(t, root, true, "close", created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"status":"done"`) {
		t.Fatalf("close output: %s", out)
	}
}

func TestTrailRejectsInvalidInput(t *testing.T) {
	root := trailRepo(t, 1)
	created, err := runTrail(t, root, true, "create", "--title", "x")
	if err != nil {
		t.Fatal(err)
	}
	var tr trailRecord
	if err := json.Unmarshal([]byte(created), &tr); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		args []string
		want string
	}{
		{"list bad status", []string{"list", "--status", "bogus"}, "invalid status"},
		{"update bad status", []string{"update", tr.ID, "--status", "bogus"}, "invalid status"},
		{"update nothing", []string{"update", tr.ID}, "nothing to update"},
		{"update missing", []string{"update", "missing", "--status", "done"}, "trail not found"},
		{"close missing", []string{"close", "missing"}, "trail not found"},
		{"extend missing", []string{"extend", "missing"}, "trail not found"},
		{"show missing", []string{"show", "missing"}, "trail not found"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := runTrail(t, root, false, tt.args...)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("expected %q error, got %v", tt.want, err)
			}
		})
	}
}

func insertTrailKeyframe(t *testing.T, root string, seq int) error {
	t.Helper()
	e, err := engine.Open(root)
	if err != nil {
		return err
	}
	defer e.Close()
	hash, err := (manifest.Manifest{}).Save(e.Blobs)
	if err != nil {
		return err
	}
	if _, err := e.DB.Exec("INSERT INTO turns(id,session_id,seq,started_at) VALUES(?, 's1', ?, 1)", fmt.Sprintf("t%d", seq), seq); err != nil {
		return err
	}
	_, err = e.DB.Exec("INSERT INTO keyframes(id,turn_id,seq,manifest_hash,created_at) VALUES(?, ?, ?, ?, 1)", fmt.Sprintf("k%d", seq), fmt.Sprintf("t%d", seq), seq, hash)
	return err
}
