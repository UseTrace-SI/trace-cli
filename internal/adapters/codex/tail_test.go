package codex

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/event"
)

func TestRunRecoversFromTransientProcessErrorAndRotation(t *testing.T) {
	oldInterval := pollInterval
	pollInterval = 20 * time.Millisecond
	t.Cleanup(func() { pollInterval = oldInterval })

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".trace"), 0700); err != nil {
		t.Fatal(err)
	}
	sessionsDir := filepath.Join(t.TempDir(), "sessions")
	if err := os.MkdirAll(sessionsDir, 0700); err != nil {
		t.Fatal(err)
	}
	// Pre-seed empty offsets so fresh=false and new lines are processed immediately.
	if err := os.WriteFile(filepath.Join(root, ".trace", "codex-offsets.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}

	rollout := filepath.Join(sessionsDir, "rollout-1.jsonl")
	metaLine := fmt.Sprintf(`{"timestamp":"2026-01-01T00:00:00Z","type":"session_meta","payload":{"id":"s1","cwd":%q}}`+"\n", root)
	msgLine1 := `{"timestamp":"2026-01-01T00:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"first prompt"}]}}` + "\n"
	if err := os.WriteFile(rollout, []byte(metaLine+msgLine1), 0600); err != nil {
		t.Fatal(err)
	}

	// Also create a disappearing symlink / broken entry to verify ENOENT doesn't kill Run().
	dangling := filepath.Join(sessionsDir, "vanished.jsonl")
	if err := os.Symlink(filepath.Join(sessionsDir, "does-not-exist.jsonl"), dangling); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var failOnce atomic.Int32
	failOnce.Store(1)
	var mu sync.Mutex
	var prompts []string
	gotFirst := make(chan struct{}, 1)
	gotRotated := make(chan struct{}, 1)

	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(ctx, root, sessionsDir, func(ev event.Event) error {
			if failOnce.CompareAndSwap(1, 0) {
				return errors.New("database is locked (SQLITE_BUSY)")
			}
			if ev.Kind == event.TurnStart && ev.Prompt != "" {
				mu.Lock()
				prompts = append(prompts, ev.Prompt)
				mu.Unlock()
				if ev.Prompt == "first prompt" {
					select {
					case gotFirst <- struct{}{}:
					default:
					}
				}
				if ev.Prompt == "rotated prompt" {
					select {
					case gotRotated <- struct{}{}:
					default:
					}
				}
			}
			return nil
		})
	}()

	// Wait for recovery after transient SQLITE_BUSY error.
	select {
	case <-gotFirst:
	case err := <-errCh:
		t.Fatalf("Run terminated on transient error: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Codex tailer to recover after transient error")
	}

	// Simulate file rotation/truncation with smaller content (shorter than previous offset).
	msgLine2 := `{"timestamp":"2026-01-01T00:00:02Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"rotated prompt"}]}}` + "\n"
	if err := os.WriteFile(rollout, []byte(metaLine+msgLine2), 0600); err != nil {
		t.Fatal(err)
	}
	// Actually make rotated file strictly smaller than previous offset by using shorter line!
	shortMeta := fmt.Sprintf(`{"type":"session_meta","payload":{"id":"s1","cwd":%q}}`+"\n", root)
	shortMsg := `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"rotated prompt"}]}}` + "\n"
	if err := os.WriteFile(rollout, []byte(shortMeta+shortMsg), 0600); err != nil {
		t.Fatal(err)
	}

	select {
	case <-gotRotated:
	case err := <-errCh:
		t.Fatalf("Run terminated after rotation: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for rotated rollout to be tailed")
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("Run returned error on cancel: %v", err)
	}
}

func TestRunFlushesCursorsOnContextCancelMidScan(t *testing.T) {
	oldInterval := pollInterval
	pollInterval = 20 * time.Millisecond
	t.Cleanup(func() { pollInterval = oldInterval })

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".trace"), 0700); err != nil {
		t.Fatal(err)
	}
	sessionsDir := filepath.Join(t.TempDir(), "sessions")
	if err := os.MkdirAll(sessionsDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".trace", "codex-offsets.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}

	rollout := filepath.Join(sessionsDir, "rollout-cancel.jsonl")
	metaLine := fmt.Sprintf(`{"timestamp":"2026-01-01T00:00:00Z","type":"session_meta","payload":{"id":"s-cancel","cwd":%q}}`+"\n", root)
	msg1 := `{"timestamp":"2026-01-01T00:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"prompt one"}]}}` + "\n"
	msg2 := `{"timestamp":"2026-01-01T00:00:02Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"prompt two"}]}}` + "\n"
	if err := os.WriteFile(rollout, []byte(metaLine+msg1+msg2), 0600); err != nil {
		t.Fatal(err)
	}

	// Cancel context right after processing prompt one (mid-file!).
	ctx1, cancel1 := context.WithCancel(context.Background())
	var seen1 []string
	err := Run(ctx1, root, sessionsDir, func(ev event.Event) error {
		if ev.Kind == event.TurnStart && ev.Prompt != "" {
			seen1 = append(seen1, ev.Prompt)
			if ev.Prompt == "prompt one" {
				cancel1()
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("first Run returned error: %v", err)
	}
	if len(seen1) != 1 || seen1[0] != "prompt one" {
		t.Fatalf("first Run saw %v, want [prompt one]", seen1)
	}

	// Second Run must resume from flushed cursor and NOT replay "prompt one".
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	var seen2 []string
	err = Run(ctx2, root, sessionsDir, func(ev event.Event) error {
		if ev.Kind == event.TurnStart && ev.Prompt != "" {
			seen2 = append(seen2, ev.Prompt)
			if ev.Prompt == "prompt two" {
				cancel2()
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("second Run returned error: %v", err)
	}
	if len(seen2) != 1 || seen2[0] != "prompt two" {
		t.Fatalf("second Run saw %v, want [prompt two] (prompt one must not replay)", seen2)
	}
}
