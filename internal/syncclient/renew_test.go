package syncclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestPersonalRenewalSavesBeforeRotatingAndRecoversAfterInterruption(t *testing.T) {
	for _, fault := range []string{"stage save fails", "commit response lost", "promotion save fails", "older server"} {
		t.Run(fault, func(t *testing.T) {
			ctx := context.Background()
			initial := Credentials{
				ConnectionID: "device", Scope: "account",
				AccessToken: "trace_" + strings.Repeat("b", 43), ExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
			}
			saved, active := initial, initial.AccessToken
			expiresAt := time.Now().Add(90 * 24 * time.Hour).UnixMilli()
			response := func(status int, value any) *http.Response {
				body, _ := json.Marshal(value)
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(string(body)))}
			}
			saves, rotations := 0, 0
			save := func(c Credentials) error {
				saves++
				if (fault == "stage save fails" && saves == 1) || (fault == "promotion save fails" && saves == 2) {
					return errors.New("storage temporarily unavailable")
				}
				saved = c
				return nil
			}
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
				if token != active {
					return response(http.StatusUnauthorized, nil), nil
				}
				switch r.URL.Path {
				case "/v1/cli/whoami":
					return response(http.StatusOK, WhoamiResult{
						Authenticated: true, ConnectionID: initial.ConnectionID, Scope: initial.Scope, ExpiresAt: expiresAt,
					}), nil
				case "/v1/cli/renew":
					if saved.PendingAccessToken == "" || saved.AccessToken != active {
						t.Fatal("rotation request preceded durable staging")
					}
					var request map[string]string
					digest := sha256.Sum256([]byte(saved.PendingAccessToken))
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request) != 1 ||
						request["next_token_hash"] != hex.EncodeToString(digest[:]) {
						t.Fatal("renewal must send the replacement digest")
					}
					if fault == "older server" {
						return response(http.StatusNotFound, nil), nil
					}
					rotations++
					active = saved.PendingAccessToken
					if fault == "commit response lost" {
						return nil, io.ErrUnexpectedEOF
					}
					return response(http.StatusOK, WhoamiResult{ConnectionID: initial.ConnectionID, Scope: initial.Scope, ExpiresAt: expiresAt}), nil
				default:
					t.Fatalf("unexpected request to %s", r.URL.Path)
					return nil, nil
				}
			})}

			got, err := renewPersonalCredentials(ctx, client, "https://trace.example", saved, save)
			if err != nil {
				t.Fatal(err)
			}
			switch fault {
			case "stage save fails", "older server":
				if rotations != 0 || got.AccessToken != initial.AccessToken {
					t.Fatal("renewal interrupted a still-active connection")
				}
			case "commit response lost", "promotion save fails":
				if rotations != 1 || got.AccessToken != active || got.ExpiresAt != expiresAt {
					t.Fatal("the committed credential was not recovered")
				}
				if fault == "promotion save fails" {
					if saved.PendingAccessToken != active || saved.AccessToken != initial.AccessToken {
						t.Fatal("a failed promotion lost the staged credential")
					}
					// Start a new client operation using only the durable snapshot.
					recovered, err := renewPersonalCredentials(ctx, client, "https://trace.example", saved, save)
					if err != nil || recovered.AccessToken != active || saved.PendingAccessToken != "" || rotations != 1 {
						t.Fatalf("could not finish an interrupted promotion: %v", err)
					}
				}
			}
		})
	}
}

func TestPersonalConnectionLockSerializesAccountProjects(t *testing.T) {
	t.Setenv("TRACE_HOME", t.TempDir())
	cfg := Config{Mode: "personal", Device: true, Endpoint: "https://trace.example", ConnectionID: "computer", Remote: "demo/first"}
	unlock, err := lockPersonalConnection(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	cfg.Remote = "demo/second"
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer cancel()
	second, err := lockPersonalConnection(ctx, cfg)
	if err == nil {
		second()
		t.Fatal("another project entered the same renewal lock")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
