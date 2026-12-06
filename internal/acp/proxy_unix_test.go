//go:build unix

package acp

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// These tests check how the proxy stops an agent with Unix signals and
// what exit status a signal leaves behind.

func TestProxyStopsAgentWhenEditorDisconnects(t *testing.T) {
	h := startProxy(t, "echo")
	h.client.send(`{"jsonrpc":"2.0","method":"echo"}`)
	if _, err := h.client.out.ReadBytes('\n'); err != nil {
		t.Fatal(err)
	}
	// The editor stops reading and closes its end of the agent's output; the
	// next agent message fails to write and the proxy stops the agent. Stdin
	// stays open, as when an editor crashes without closing it.
	_ = h.stdout.Close()
	h.client.send(`{"jsonrpc":"2.0","method":"echo"}`)
	select {
	case err := <-h.result:
		if exit, ok := err.(ExitError); !ok || exit.Code != 128+15 || exit.Signal != syscall.SIGTERM {
			t.Fatalf("Run = %v, want SIGTERM exit", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("proxy kept running after the editor disconnected")
	}
}

func TestProxyDoesNotWaitForGrandchildOutput(t *testing.T) {
	h := startProxy(t, "grandchild")
	t.Cleanup(func() {
		if b, err := os.ReadFile(filepath.Join(filepath.Dir(h.dir), "agent-out.pid")); err == nil {
			var pid int
			if _, err := fmt.Sscan(string(b), &pid); err == nil && pid > 0 {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	start := time.Now()
	if err := h.wait(); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("proxy waited %v for a grandchild holding stdout", elapsed)
	}
	if !strings.Contains(h.client.read.String(), `"hello"`) {
		t.Fatalf("output before exit lost: %q", h.client.read.String())
	}
}

func TestProxyStopsAgentThatIgnoresStdinEOF(t *testing.T) {
	h := startProxy(t, "ignore-eof", func(h *harness) { h.stopGrace = 100 * time.Millisecond })
	_ = h.client.in.Close()
	err := h.wait()
	if exit, ok := err.(ExitError); !ok || exit.Signal != syscall.SIGTERM || exit.Code != 128+15 {
		t.Fatalf("Run = %#v, want SIGTERM", err)
	}
}

func TestProxyForwardsSignals(t *testing.T) {
	signals := make(chan os.Signal, 1)
	h := startProxy(t, "tree", func(h *harness) { h.signals = signals })
	pidFile := filepath.Join(filepath.Dir(h.dir), "agent-out.pid")
	var pid int
	t.Cleanup(func() {
		if pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	h.client.send(`{"jsonrpc":"2.0","method":"echo"}`)
	if _, err := h.client.out.ReadBytes('\n'); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Sscan(string(b), &pid); err != nil {
		t.Fatal(err)
	}
	signals <- syscall.SIGINT
	if exit, ok := h.wait().(ExitError); !ok || exit.Signal != syscall.SIGINT {
		t.Fatalf("want agent killed by forwarded SIGINT")
	}
	// The agent's own child is in its process group and gets the signal too.
	deadline := time.Now().Add(5 * time.Second)
	for !processGone(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("grandchild %d survived the forwarded SIGINT", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// processGone reports whether pid has exited (or is a zombie awaiting reaping).
func processGone(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return true
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	return err == nil && strings.Contains(string(b), ") Z ")
}
