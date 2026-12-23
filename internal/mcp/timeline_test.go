package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestTimelinePagesThroughEditsOfOneMoment(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	for i := range 9 {
		path, at := fmt.Sprintf("f%d.go", i), 10
		if i >= 2 && i < 5 {
			path = fmt.Sprintf("%d/.env", i) // a whole page of excluded files
		}
		if i == 8 {
			at = 20
		}
		if _, err := e.DB.Exec("INSERT INTO ops(id,path,kind,source,at) VALUES(?,?,'modify','tool',?)", fmt.Sprintf("o%d", i), path, at); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := New(e).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	args, seen := map[string]any{"limit": 2}, 0
	for page := 0; ; page++ {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "get_timeline", Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%v %+v", err, res)
		}
		b, _ := json.Marshal(res.StructuredContent)
		var out TimelineOutput
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		seen += len(out.Steps)
		if out.CursorID == "" {
			break
		}
		if page > 9 {
			t.Fatal("paging does not end")
		}
		args["cursor"], args["cursor_id"] = out.Cursor, out.CursorID
	}
	if seen != 6 {
		t.Fatalf("%d of 6 edits were listed", seen)
	}
}
