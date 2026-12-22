package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/syncclient"
	"github.com/UseTrace-SI/trace-cli/internal/tui"
	"github.com/UseTrace-SI/trace-cli/internal/userstate"
	tea "github.com/charmbracelet/bubbletea"
)

// Signs in through the TUI against a local platform that approves the second
// poll, and checks what is saved.
func TestTUISignInSavesTheConnection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TRACE_HOME", home)
	t.Setenv("TRACE_ALLOW_INSECURE_LOCALHOST", "1")
	// No browser and no system keychain: neither may be touched by a test.
	t.Setenv("PATH", t.TempDir())
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent")

	var polls atomic.Int32
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()
	t.Setenv("TRACE_SYNC_URL", server.URL)
	mux.HandleFunc("POST /v1/cli/login", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(syncclient.Pairing{ID: strings.Repeat("a", 43), UserCode: "ABCD-2345", VerificationURI: server.URL + "/connect", ExpiresAt: time.Now().Add(time.Minute).UnixMilli(), Interval: 1})
	})
	mux.HandleFunc("POST /v1/cli/poll", func(w http.ResponseWriter, _ *http.Request) {
		if polls.Add(1) == 1 {
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte("{}"))
			return
		}
		_ = json.NewEncoder(w).Encode(syncclient.Credentials{AccessToken: "trace_" + strings.Repeat("x", 43), ExpiresAt: time.Now().Add(time.Hour).UnixMilli(), ConnectionID: "device-1", Scope: "account"})
	})

	app := tui.New(newCLITUIService(t.TempDir(), true, nil), tui.Options{Width: 110, Height: 32})
	_, start := app.ExecuteSlashCommand("/login")
	_, wait := app.Update(start())
	if view := app.View(); !strings.Contains(view, "ABCD-2345") || !strings.Contains(view, "No browser opened") {
		t.Fatalf("code or browser hint missing:\n%s", view)
	}
	app.Update(wait())
	if view := app.View(); !strings.Contains(view, "This computer is connected.") {
		t.Fatalf("sign-in did not finish:\n%s", view)
	}

	data, err := os.ReadFile(filepath.Join(home, "device.json"))
	if err != nil || !strings.Contains(string(data), "device-1") || strings.Contains(string(data), "trace_") {
		t.Fatalf("saved connection: %s, %v", data, err)
	}
	if !userstate.Disabled() {
		t.Fatal("a first sign-in must not start uploading by itself")
	}
	info := loadCLISyncInfo("", nil)
	if !info.Configured || !info.Device || !info.Paused || info.Expired {
		t.Fatalf("account state after sign-in: %+v", info)
	}
	app.SyncInfo = info
	if view := app.View(); !strings.Contains(view, "recording is paused") || !strings.Contains(view, "Turn on recording") {
		t.Fatalf("the paused state is not explained:\n%s", view)
	}
	app.Update(tea.KeyMsg{Type: tea.KeyEsc})
}
