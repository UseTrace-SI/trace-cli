package syncclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type Pairing struct {
	UserCode        string `json:"user_code,omitempty"`
	ID              string `json:"id"`
	VerificationURI string `json:"verification_uri"`
	ExpiresAt       int64  `json:"expires_at"`
	Interval        int    `json:"interval"`
	verifier        string
	account         bool
}

func serverErrorCode(body io.Reader) string {
	var payload struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if err := json.NewDecoder(io.LimitReader(body, 4096)).Decode(&payload); err != nil {
		return ""
	}
	code := strings.TrimSpace(payload.Error)
	if code == "" {
		code = strings.TrimSpace(payload.Message)
	}
	if len(code) > 120 {
		code = code[:120]
	}
	for _, r := range code {
		if r < 0x20 || r == 0x7f {
			return ""
		}
	}
	return code
}

func pairingRequest(ctx context.Context, client *http.Client, endpoint, path string, body any, out any) (int, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(endpoint, "/")+path, bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	response, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("contacting Trace: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		if detail := serverErrorCode(response.Body); detail != "" {
			return response.StatusCode, fmt.Errorf("trace server rejected connection request: %s (%s)", response.Status, detail)
		}
		return response.StatusCode, fmt.Errorf("trace server rejected connection request: %s", response.Status)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 8192)).Decode(out); err != nil {
		return 0, fmt.Errorf("reading Trace connection: %w", err)
	}
	return response.StatusCode, nil
}

func StartPairing(ctx context.Context, client *http.Client, cfg Config, device string) (Pairing, error) {
	return startPairing(ctx, client, cfg, device, false)
}

func StartDeviceLogin(ctx context.Context, client *http.Client, cfg Config, device string) (Pairing, error) {
	return startPairing(ctx, client, cfg, device, true)
}

func startPairing(ctx context.Context, client *http.Client, cfg Config, device string, account bool) (Pairing, error) {
	if err := cfg.Validate(); err != nil {
		return Pairing{}, err
	}
	if cfg.Mode != "personal" {
		return Pairing{}, errors.New("browser pairing requires personal sync")
	}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return Pairing{}, fmt.Errorf("creating connection verifier: %w", err)
	}
	verifier := base64.RawURLEncoding.EncodeToString(random)
	sum := sha256.Sum256([]byte(verifier))
	var out Pairing
	path := "/v1/cli/pair"
	if account {
		path = "/v1/cli/login"
	}
	_, err := pairingRequest(ctx, client, cfg.Endpoint, path, map[string]string{"challenge": hex.EncodeToString(sum[:]), "repo": cfg.Remote, "device": device, "verification_path": "/connect"}, &out)
	if err != nil {
		return Pairing{}, err
	}
	verification, err := url.Parse(out.VerificationURI)
	expected, _ := url.Parse(cfg.Endpoint)
	validTarget := err == nil && (verification.Path == "/connect" || verification.Path == "/app/connect.html")
	if account {
		validTarget = err == nil && verification.Path == "/connect" && verification.RawQuery == "" && validUserCode(out.UserCode)
	} else {
		validTarget = validTarget && verification.Query().Get("request") == out.ID && (out.UserCode == "" || validUserCode(out.UserCode))
	}
	allowLocalHTTP := os.Getenv("TRACE_ALLOW_INSECURE_LOCALHOST") == "1" && err == nil && verification.Scheme == "http" &&
		(strings.EqualFold(verification.Hostname(), "127.0.0.1") || strings.EqualFold(verification.Hostname(), "localhost"))
	if err != nil || (verification.Scheme != "https" && !allowLocalHTTP) || verification.Host != expected.Host || verification.User != nil || verification.Fragment != "" || !validTarget || len(out.ID) != 43 || out.ExpiresAt <= time.Now().UnixMilli() || out.ExpiresAt > time.Now().Add(15*time.Minute).UnixMilli() || out.Interval < 1 || out.Interval > 30 {
		return Pairing{}, errors.New("trace server returned an invalid connection request")
	}
	out.verifier = verifier
	out.account = account
	return out, nil
}

func validUserCode(code string) bool {
	if len(code) != 9 || code[4] != '-' {
		return false
	}
	for i, c := range code {
		if i != 4 && !strings.ContainsRune("ABCDEFGHJKLMNPQRSTUVWXYZ23456789", c) {
			return false
		}
	}
	return true
}

func WaitPairing(ctx context.Context, client *http.Client, endpoint string, pairing Pairing) (Credentials, error) {
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(pairing.ExpiresAt))
	defer cancel()
	if err := ctx.Err(); err != nil {
		return Credentials{}, fmt.Errorf("waiting for dashboard approval: %w", err)
	}
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return Credentials{}, fmt.Errorf("waiting for dashboard approval: %w", ctx.Err())
		case <-timer.C:
			var out Credentials
			status, err := pairingRequest(ctx, client, endpoint, "/v1/cli/poll", map[string]string{"id": pairing.ID, "verifier": pairing.verifier}, &out)
			if err != nil {
				return Credentials{}, err
			}
			if status == http.StatusOK {
				if pairing.account && out.Scope != "account" {
					return Credentials{}, errors.New("trace server did not approve a computer connection")
				}
				if out.ConnectionID == "" || len(out.ConnectionID) > 128 || !strings.HasPrefix(out.AccessToken, "trace_") || len(out.AccessToken) != 49 || out.ExpiresAt <= time.Now().UnixMilli() {
					return Credentials{}, errors.New("trace server returned an invalid connection credential")
				}
				return out, nil
			}
			if status != http.StatusAccepted {
				return Credentials{}, errors.New("unexpected Trace connection response")
			}
			timer.Reset(time.Duration(pairing.Interval) * time.Second)
		}
	}
}

// WhoamiResult describes a live personal CLI connection verified by the server.
type WhoamiResult struct {
	Authenticated bool   `json:"authenticated"`
	ConnectionID  string `json:"connection_id"`
	Repo          string `json:"repo"`
	Device        string `json:"device"`
	Scope         string `json:"scope"`
	CreatedAt     int64  `json:"created_at"`
	ExpiresAt     int64  `json:"expires_at"`
}

// Whoami verifies a personal CLI bearer token against GET /v1/cli/whoami.
func Whoami(ctx context.Context, client *http.Client, endpoint, token string) (WhoamiResult, error) {
	if token == "" {
		return WhoamiResult{}, errors.New("missing bearer token")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(endpoint, "/")+"/v1/cli/whoami", nil)
	if err != nil {
		return WhoamiResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	resp, err := client.Do(req)
	if err != nil {
		return WhoamiResult{}, fmt.Errorf("contacting Trace: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return WhoamiResult{}, ErrPersonalConnectionInactive
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if detail := serverErrorCode(resp.Body); detail != "" {
			return WhoamiResult{}, fmt.Errorf("whoami failed: %s (%s)", resp.Status, detail)
		}
		return WhoamiResult{}, fmt.Errorf("whoami failed: %s", resp.Status)
	}
	var out WhoamiResult
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&out); err != nil {
		return WhoamiResult{}, fmt.Errorf("reading whoami response: %w", err)
	}
	return out, nil
}

// RevokeConnection revokes the current CLI bearer token on the server via POST /v1/cli/logout.
func RevokeConnection(ctx context.Context, client *http.Client, endpoint, token string) error {
	if token == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(endpoint, "/")+"/v1/cli/logout", bytes.NewReader([]byte("{}")))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("contacting Trace: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if detail := serverErrorCode(resp.Body); detail != "" {
			return fmt.Errorf("logout failed: %s (%s)", resp.Status, detail)
		}
		return fmt.Errorf("logout failed: %s", resp.Status)
	}
	return nil
}

// RefreshPersonalConnection rotates a valid personal CLI bearer token for a
// fresh 90-day credential via POST /v1/cli/refresh.
func RefreshPersonalConnection(ctx context.Context, client *http.Client, endpoint, token string) (Credentials, error) {
	if token == "" {
		return Credentials{}, errors.New("missing bearer token")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(endpoint, "/")+"/v1/cli/refresh", bytes.NewReader([]byte("{}")))
	if err != nil {
		return Credentials{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	resp, err := client.Do(req)
	if err != nil {
		return Credentials{}, fmt.Errorf("contacting Trace: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return Credentials{}, errors.New("connection revoked or expired; run trace login again")
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if detail := serverErrorCode(resp.Body); detail != "" {
			return Credentials{}, fmt.Errorf("refresh failed: %s (%s)", resp.Status, detail)
		}
		return Credentials{}, fmt.Errorf("refresh failed: %s", resp.Status)
	}
	var out Credentials
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&out); err != nil {
		return Credentials{}, fmt.Errorf("reading refresh response: %w", err)
	}
	if out.ConnectionID == "" || !strings.HasPrefix(out.AccessToken, "trace_") || len(out.AccessToken) != 49 || out.ExpiresAt <= time.Now().UnixMilli() {
		return Credentials{}, errors.New("trace server returned an invalid refreshed credential")
	}
	return out, nil
}
