package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/syncclient"
	"github.com/UseTrace-SI/trace-cli/internal/userstate"
)

func TestCredentialsFallbackAndDelete(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Windows credential store does not depend on PATH, so the file is not used")
	}
	t.Setenv("TRACE_HOME", t.TempDir())
	// Empty PATH forces OS keychain lookup/store to fail so fallback 0600 file is exercised.
	t.Setenv("PATH", "")

	key := "personal|https://trace.example|device/all-projects"
	want := syncclient.Credentials{
		Scope:        "account",
		ConnectionID: "conn-123",
		AccessToken:  "trace_" + strings.Repeat("a", 43),
		ExpiresAt:    time.Now().Add(time.Hour).UnixMilli(),
	}
	if err := syncclient.SaveCredentials(key, want); err != nil {
		t.Fatalf("SaveCredentials fallback failed: %v", err)
	}
	credPath, err := userstate.Path("credentials.json")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(credPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 fallback credentials file, got %o", info.Mode().Perm())
	}

	got, err := syncclient.LoadCredentials(key)
	if err != nil {
		t.Fatalf("LoadCredentials fallback failed: %v", err)
	}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	if err := syncclient.DeleteCredentials(key); err != nil {
		t.Fatalf("DeleteCredentials failed: %v", err)
	}
	if _, err := syncclient.LoadCredentials(key); err == nil {
		t.Fatal("expected error loading deleted credentials")
	}
}

func TestWhoamiAndLogoutEndpointsAndCLI(t *testing.T) {
	token := "trace_" + strings.Repeat("b", 43)
	revoked := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/cli/whoami":
			if revoked {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(syncclient.WhoamiResult{
				Authenticated: true,
				ConnectionID:  "conn-xyz",
				Device:        "Workstation",
				Scope:         "account",
				ExpiresAt:     time.Now().Add(24 * time.Hour).UnixMilli(),
			})
		case "/v1/cli/logout":
			revoked = true
			_ = json.NewEncoder(w).Encode(map[string]any{"revoked": true})
		case "/v1/cli/refresh":
			if revoked {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			nextTok := "trace_" + strings.Repeat("c", 43)
			token = nextTok
			_ = json.NewEncoder(w).Encode(syncclient.Credentials{
				Scope:        "account",
				ConnectionID: "conn-xyz",
				AccessToken:  nextTok,
				ExpiresAt:    time.Now().Add(90 * 24 * time.Hour).UnixMilli(),
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Verify syncclient.Whoami, RefreshPersonalConnection, and RevokeConnection directly.
	info, err := syncclient.Whoami(context.Background(), srv.Client(), srv.URL, token)
	if err != nil || !info.Authenticated || info.Device != "Workstation" {
		t.Fatalf("Whoami failed: %+v err=%v", info, err)
	}
	rotated, err := syncclient.RefreshPersonalConnection(context.Background(), srv.Client(), srv.URL, token)
	if err != nil || rotated.ConnectionID != "conn-xyz" || rotated.AccessToken == "trace_"+strings.Repeat("b", 43) {
		t.Fatalf("RefreshPersonalConnection failed: %+v err=%v", rotated, err)
	}
	token = rotated.AccessToken
	if err := syncclient.RevokeConnection(context.Background(), srv.Client(), srv.URL, token); err != nil {
		t.Fatalf("RevokeConnection failed: %v", err)
	}
	if !revoked {
		t.Fatal("expected server revoke handler to be called")
	}
	if _, err := syncclient.Whoami(context.Background(), srv.Client(), srv.URL, token); err == nil {
		t.Fatal("expected Whoami to fail after revocation")
	}

	// Verify CLI whoami --offline and logout --offline end-to-end.
	t.Setenv("TRACE_HOME", t.TempDir())
	t.Setenv("PATH", "")
	cfg := syncclient.Config{
		Endpoint:            "https://trace.example",
		Remote:              "device/all-projects",
		Mode:                "personal",
		Device:              true,
		ConnectionID:        "conn-xyz",
		ConnectionExpiresAt: time.Now().Add(24 * time.Hour).UnixMilli(),
		AutoSync:            true,
	}
	if err := syncclient.SaveCredentials(cfg.CredentialKey(), syncclient.Credentials{
		Scope:        "account",
		ConnectionID: "conn-xyz",
		AccessToken:  token,
		ExpiresAt:    cfg.ConnectionExpiresAt,
	}); err != nil {
		t.Fatal(err)
	}
	devPath, err := userstate.Path("device.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeSyncConfig(devPath, cfg); err != nil {
		t.Fatal(err)
	}

	emptyRepo := filepath.Join(t.TempDir(), "norepo")
	jsonOut := true
	var out bytes.Buffer
	wcmd := whoamiCommand(&emptyRepo, &jsonOut)
	wcmd.SetArgs([]string{"--offline"})
	wcmd.SetOut(&out)
	if err := wcmd.Execute(); err != nil {
		t.Fatalf("whoami failed: %v", err)
	}
	var who map[string]any
	if err := json.Unmarshal(out.Bytes(), &who); err != nil {
		t.Fatalf("invalid whoami json: %v", err)
	}
	if who["authenticated"] != true || who["endpoint"] != "https://trace.example" {
		t.Fatalf("unexpected whoami payload: %v", who)
	}

	out.Reset()
	lcmd := logoutCommand(&emptyRepo, &jsonOut)
	lcmd.SetArgs([]string{"--offline"})
	lcmd.SetOut(&out)
	if err := lcmd.Execute(); err != nil {
		t.Fatalf("logout failed: %v", err)
	}
	var lo map[string]any
	if err := json.Unmarshal(out.Bytes(), &lo); err != nil {
		t.Fatalf("invalid logout json: %v", err)
	}
	if lo["logged_out"] != true || lo["device_removed"] != true {
		t.Fatalf("unexpected logout payload: %v", lo)
	}
	if _, err := os.Stat(devPath); !os.IsNotExist(err) {
		t.Fatalf("expected device.json to be removed")
	}
}
