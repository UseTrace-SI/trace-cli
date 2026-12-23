package codex

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/event"
)

func TestAnOversizedLineCostsOnlyItself(t *testing.T) {
	root, sessions := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(root, ".trace"), 0700)
	r, err := NewReader(root, sessions, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	process := func(ev event.Event) error { got = append(got, string(ev.Kind)+":"+ev.Prompt); return nil }
	r.Scan(context.Background(), process)
	path := filepath.Join(sessions, "rollout-1.jsonl")
	f, _ := os.Create(path)
	defer f.Close()
	msg := func(text, extra string) {
		fmt.Fprintf(f, `{"timestamp":"2026-05-01T12:00:00Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":%q}%s]}}`+"\n", text, extra)
	}
	fmt.Fprintf(f, `{"timestamp":"2026-05-01T12:00:00Z","type":"session_meta","payload":{"id":"s1","cwd":%q}}`+"\n", root)
	msg("first", "")
	msg("with image", `,{"type":"input_image","image_url":"data:image/png;base64,`+strings.Repeat("A", 5<<20)+`"}`)
	msg("third", "")
	for range 5 {
		r.Scan(context.Background(), process)
	}
	t.Log(got)
	if !strings.Contains(strings.Join(got, " "), "third") {
		t.Errorf("nothing after the 5 MiB line is ever read; cursor %d", r.cursors[path].Offset)
	}
}
