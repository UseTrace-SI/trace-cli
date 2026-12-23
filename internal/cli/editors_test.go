package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// People paste the tasks of docs/editors.md into their editors. Each must ask
// about the line under the cursor, also when the file's path has a space.
func TestEditorTasks(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "editors.md"))
	if err != nil {
		t.Fatal(err)
	}
	blocks := regexp.MustCompile("(?s)```json\n(.*?)\n```").FindAllSubmatch(doc, -1)
	if len(blocks) != 4 {
		t.Fatalf("%d settings in the page, want the task and the key of VS Code and of Zed", len(blocks))
	}
	type task struct {
		Label, Type, Command, Cwd string
		Args                      []string
		Options                   struct{ Cwd string }
	}
	var code struct{ Tasks []task }
	var codeKey struct{ Command, Args string }
	var zed []task
	var zedKeys []struct{ Bindings map[string][]json.RawMessage }
	for i, into := range []any{&code, &codeKey, &zed, &zedKeys} {
		if err := json.Unmarshal(blocks[i][1], into); err != nil {
			t.Fatalf("settings %d: %v\n%s", i+1, err, blocks[i][1])
		}
	}
	if len(code.Tasks) != 1 || len(zed) != 1 || len(zedKeys) != 1 || len(zedKeys[0].Bindings) != 1 {
		t.Fatalf("settings: %+v %+v %+v", code, zed, zedKeys)
	}
	if code.Tasks[0].Type != "process" {
		t.Errorf("a %q task lets a shell read the file's name", code.Tasks[0].Type)
	}
	if codeKey.Command != "workbench.action.tasks.runTask" || codeKey.Args != code.Tasks[0].Label {
		t.Errorf("the key of VS Code runs %+v", codeKey)
	}
	for _, binding := range zedKeys[0].Bindings {
		var named struct {
			TaskName string `json:"task_name"`
		}
		if len(binding) != 2 || string(binding[0]) != `"task::Spawn"` || json.Unmarshal(binding[1], &named) != nil || named.TaskName != zed[0].Label {
			t.Errorf("the key of Zed runs %s", binding)
		}
	}

	r := newRewriteRepo(t, map[string]string{"pkg/my file.go": baseGo})
	file := filepath.Join(r.root, "pkg", "my file.go")
	filled := strings.NewReplacer("${file}", file, "${lineNumber}", "4", "${fileDirname}", filepath.Dir(file),
		"$ZED_FILE", file, "$ZED_ROW", "4", "$ZED_DIRNAME", filepath.Dir(file)).Replace
	for _, task := range slices.Concat(code.Tasks, zed) {
		if task.Command != "trace" {
			t.Errorf("%s runs %q", task.Label, task.Command)
		}
		for i := range task.Args {
			task.Args[i] = filled(task.Args[i])
		}
		cwd := filled(task.Cwd + task.Options.Cwd)
		if strings.Contains(strings.Join(append(task.Args, cwd), " "), "$") {
			t.Errorf("unknown variable in %q, %q", task.Args, cwd)
		}
		t.Chdir(cwd)
		var repo string
		var asJSON bool
		var out bytes.Buffer
		cmd := newRootCommand(&repo, &asJSON, "0.0.0", "", "")
		cmd.SetArgs(task.Args)
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		if err := cmd.Execute(); err != nil || !strings.HasPrefix(out.String(), "pkg/my file.go:4 as it is now\n    return 1\n") {
			t.Errorf("trace %q in %s: %v\n%s", task.Args, cwd, err, out.String())
		}
	}
}
