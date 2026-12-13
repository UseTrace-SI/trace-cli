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
	"strings"
	"time"
)

var (
	ErrPersonalConnectionInactive = errors.New("connection revoked or expired on server")
	errPersonalRenewalUnsupported = errors.New("server does not support retry-safe renewal")
)

func PersonalRenewalDue(credentials Credentials) bool {
	return credentials.PendingAccessToken != "" ||
		(credentials.ExpiresAt > 0 && credentials.ExpiresAt < time.Now().Add(14*24*time.Hour).UnixMilli())
}

// RenewPersonalCredentials reloads under the connection lock. Two sync
// processes must share the same staged replacement, even after an interruption.
func RenewPersonalCredentials(ctx context.Context, cfg Config) (Credentials, error) {
	if err := cfg.Validate(); err != nil {
		return Credentials{}, err
	}
	unlock, err := lockPersonalConnection(ctx, cfg)
	if err != nil {
		return Credentials{}, err
	}
	defer unlock()
	current, err := loadConfigCredentials(cfg, LoadCredentials, SaveCredentials)
	if err != nil || !PersonalRenewalDue(current) {
		return current, err
	}
	key := cfg.CredentialKey()
	save := func(next Credentials) error {
		if err := SaveCredentials(key, next); err != nil {
			return err
		}
		// A fallback write can succeed while an older OS-store entry still
		// takes precedence. Confirm which credential a restart would load.
		saved, err := LoadCredentials(key)
		if err != nil {
			return err
		}
		if saved != next {
			return errors.New("the saved renewal credential could not be read back")
		}
		return nil
	}
	return renewPersonalCredentials(ctx, nil, cfg.Endpoint, current, save)
}

func renewPersonalCredentials(ctx context.Context, client *http.Client, endpoint string, current Credentials, save func(Credentials) error) (Credentials, error) {
	if current.PendingAccessToken != "" {
		info, err := Whoami(ctx, client, endpoint, current.PendingAccessToken)
		if err == nil {
			return confirmPersonalRenewal(current, info, save)
		}
		if !errors.Is(err, ErrPersonalConnectionInactive) {
			return Credentials{}, err
		}
	}
	if current.ExpiresAt > 0 && current.ExpiresAt <= time.Now().UnixMilli() {
		return Credentials{}, ErrPersonalConnectionInactive
	}
	if current.PendingAccessToken == "" {
		var random [32]byte
		if _, err := rand.Read(random[:]); err != nil {
			return Credentials{}, fmt.Errorf("generating renewal credential: %w", err)
		}
		staged := current
		staged.PendingAccessToken = "trace_" + base64.RawURLEncoding.EncodeToString(random[:])
		if err := save(staged); err != nil {
			// The server has never seen this replacement. Sync can keep
			// using the current token while local storage is unavailable.
			return current, nil
		}
		current = staged
	}
	info, err := requestPersonalRenewal(ctx, client, endpoint, current)
	if errors.Is(err, errPersonalRenewalUnsupported) {
		return current, nil
	}
	if err != nil {
		// A lost response may follow a successful database update. The old
		// token is unsafe to return until the server confirms its state.
		if ctx.Err() != nil {
			return Credentials{}, err
		}
		info, probeErr := Whoami(ctx, client, endpoint, current.PendingAccessToken)
		if probeErr == nil {
			return confirmPersonalRenewal(current, info, save)
		}
		return Credentials{}, err
	}
	return confirmPersonalRenewal(current, info, save)
}

func confirmPersonalRenewal(current Credentials, info WhoamiResult, save func(Credentials) error) (Credentials, error) {
	expectedScope := current.Scope
	if expectedScope == "" {
		expectedScope = "project"
	}
	if !info.Authenticated || info.ConnectionID != current.ConnectionID ||
		info.Scope != expectedScope || info.ExpiresAt <= time.Now().UnixMilli() {
		return Credentials{}, errors.New("trace server returned an invalid renewal confirmation")
	}
	next := current
	next.AccessToken, next.PendingAccessToken = current.PendingAccessToken, ""
	next.Scope, next.ExpiresAt = info.Scope, info.ExpiresAt
	// If final promotion fails, the already-saved pending token is still
	// enough for the next process to confirm the server's active credential.
	_ = save(next)
	return next, nil
}

func requestPersonalRenewal(ctx context.Context, client *http.Client, endpoint string, current Credentials) (WhoamiResult, error) {
	digest := sha256.Sum256([]byte(current.PendingAccessToken))
	body, err := json.Marshal(map[string]string{"next_token_hash": hex.EncodeToString(digest[:])})
	if err != nil {
		return WhoamiResult{}, fmt.Errorf("encoding renewal digest: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(endpoint, "/")+"/v1/cli/renew", bytes.NewReader(body))
	if err != nil {
		return WhoamiResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+current.AccessToken)
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	resp, err := client.Do(req)
	if err != nil {
		return WhoamiResult{}, fmt.Errorf("contacting Trace for renewal: %w", err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return WhoamiResult{}, errPersonalRenewalUnsupported
	case http.StatusUnauthorized, http.StatusForbidden:
		return WhoamiResult{}, ErrPersonalConnectionInactive
	case http.StatusOK:
		var out WhoamiResult
		if err := json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&out); err != nil {
			return WhoamiResult{}, fmt.Errorf("reading renewal response: %w", err)
		}
		out.Authenticated = true
		return out, nil
	default:
		if detail := serverErrorCode(resp.Body); detail != "" {
			return WhoamiResult{}, fmt.Errorf("renewal failed: HTTP %d (%s)", resp.StatusCode, detail)
		}
		return WhoamiResult{}, fmt.Errorf("renewal failed: HTTP %d", resp.StatusCode)
	}
}

// WhoamiWithCredentials checks the possible replacement first after an
// interrupted renewal. It does not initiate a rotation.
func WhoamiWithCredentials(ctx context.Context, client *http.Client, endpoint string, current Credentials) (WhoamiResult, error) {
	if current.PendingAccessToken != "" {
		info, err := Whoami(ctx, client, endpoint, current.PendingAccessToken)
		if !errors.Is(err, ErrPersonalConnectionInactive) {
			return info, err
		}
	}
	return Whoami(ctx, client, endpoint, current.AccessToken)
}

// ForgetPersonalConnection serializes logout with renewal. Remote logout
// attempts both saved tokens so a lost renewal response cannot strand a grant.
func ForgetPersonalConnection(ctx context.Context, cfg Config, offline bool) (bool, error) {
	unlock, err := lockPersonalConnection(ctx, cfg)
	if err != nil {
		return false, err
	}
	defer unlock()
	revoked := false
	if !offline {
		current, err := loadConfigCredentials(cfg, LoadCredentials, SaveCredentials)
		if err == nil {
			err = RevokeConnection(ctx, nil, cfg.Endpoint, current.PendingAccessToken)
			err = errors.Join(err, RevokeConnection(ctx, nil, cfg.Endpoint, current.AccessToken))
			revoked = err == nil
		}
	}
	delErr := DeleteCredentials(cfg.CredentialKey())
	if !cfg.Device && cfg.ConnectionID != "" {
		if legacy, loadErr := LoadCredentials(cfg.legacyCredentialKey()); loadErr == nil && legacy.ConnectionID == cfg.ConnectionID {
			delErr = errors.Join(delErr, DeleteCredentials(cfg.legacyCredentialKey()))
		}
	}
	return revoked, delErr
}
