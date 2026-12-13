package syncclient

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/userstate"
)

const service = "usetrace-sync"

// LoadConfigCredentials migrates only a legacy entry whose identity matches the
// checkout. Never infer ownership from a project label shared by two accounts.
func LoadConfigCredentials(cfg Config) (Credentials, error) {
	if cfg.Mode == "personal" && !cfg.Device {
		// Reading a pre-migration project can write its old credential to
		// the current key. Serialize that write with renewal and logout.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		unlock, err := lockPersonalConnection(ctx, cfg)
		if err != nil {
			return Credentials{}, err
		}
		defer unlock()
	}
	return loadConfigCredentials(cfg, LoadCredentials, SaveCredentials)
}

func loadConfigCredentials(cfg Config, read func(string) (Credentials, error), save func(string, Credentials) error) (Credentials, error) {
	if cfg.Mode != "personal" {
		credentials, err := read(cfg.CredentialKey())
		if err == nil {
			return credentials, nil
		}
		// Older versions saved GitHub logins under the repository name alone.
		// That entry records no server and .trace/login.json may come from the
		// repository, so it is never sent to the configured endpoint.
		if _, legacyErr := read(cfg.Remote); legacyErr == nil {
			return Credentials{}, fmt.Errorf("GitHub login for %s was saved by an older Trace version without its server; run trace login again", cfg.Remote)
		}
		return Credentials{}, err
	}
	if cfg.ConnectionID == "" {
		return Credentials{}, errors.New("dashboard connection identity missing; run trace connect again")
	}
	credentials, err := read(cfg.CredentialKey())
	if err == nil {
		if credentials.ConnectionID != cfg.ConnectionID || (cfg.Device && credentials.Scope != "account") {
			return Credentials{}, errors.New("dashboard credential identity mismatch; run trace connect again")
		}
		return credentials, nil
	}
	if cfg.Device {
		return Credentials{}, errors.New("computer credentials unavailable; run trace login again")
	}
	credentials, err = read(cfg.legacyCredentialKey())
	if err != nil || credentials.ConnectionID != cfg.ConnectionID {
		return Credentials{}, errors.New("dashboard credentials unavailable for this connection; run trace connect again")
	}
	if err := save(cfg.CredentialKey(), credentials); err != nil {
		return Credentials{}, err
	}
	return credentials, nil
}

type Credentials struct {
	Scope              string `json:"scope,omitempty"`
	ConnectionID       string `json:"connection_id,omitempty"`
	AccessToken        string `json:"access_token"`
	PendingAccessToken string `json:"pending_access_token,omitempty"`
	RefreshToken       string `json:"refresh_token,omitempty"`
	ExpiresAt          int64  `json:"expires_at,omitempty"`
	RefreshExpiresAt   int64  `json:"refresh_expires_at,omitempty"`
	ProSyncKey         string `json:"pro_sync_key,omitempty"`
	ProSyncSalt        string `json:"pro_sync_salt,omitempty"` // base64 .trace/sync-salt the key was derived with
}

func (c Credentials) encode() (string, error) {
	if c.AccessToken == "" {
		return "", errors.New("missing sync credentials")
	}
	b, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("encoding sync credentials: %w", err)
	}
	return string(b), nil
}

func decodeCredentials(value string) (Credentials, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return Credentials{}, errors.New("no sync token in OS credential store")
	}
	if !strings.HasPrefix(value, "{") {
		return Credentials{AccessToken: value}, nil
	}
	var credentials Credentials
	if err := json.Unmarshal([]byte(value), &credentials); err != nil {
		return Credentials{}, fmt.Errorf("decoding sync credentials: %w", err)
	}
	if credentials.AccessToken == "" {
		return Credentials{}, errors.New("missing sync credentials")
	}
	return credentials, nil
}

func SaveToken(remote, token string) error {
	return SaveCredentials(remote, Credentials{AccessToken: token})
}

func fallbackCredentialsPath() (string, error) {
	return userstate.Path("credentials.json")
}

func readFallbackCredentialsMap() (map[string]Credentials, error) {
	path, err := fallbackCredentialsPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return map[string]Credentials{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]Credentials{}
	if len(strings.TrimSpace(string(data))) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func writeFallbackCredentialsMap(entries map[string]Credentials) error {
	path, err := fallbackCredentialsPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".credentials-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

const osCredentialTimeout = 10 * time.Second

func deleteOSCredentials(remote string) {
	ctx, cancel := context.WithTimeout(context.Background(), osCredentialTimeout)
	defer cancel()
	switch runtime.GOOS {
	case "darwin":
		_ = exec.CommandContext(ctx, "security", "delete-generic-password", "-a", remote, "-s", service).Run()
	case "linux":
		_ = exec.CommandContext(ctx, "secret-tool", "clear", service, remote).Run()
	}
}

func pruneFallbackCredential(remote string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	unlock, err := credentialLock(ctx, "credentials-file.lock")
	if err != nil {
		return
	}
	defer unlock()
	entries, err := readFallbackCredentialsMap()
	if err != nil {
		return
	}
	if _, ok := entries[remote]; ok {
		delete(entries, remote)
		_ = writeFallbackCredentialsMap(entries)
	}
}

func SaveCredentials(remote string, credentials Credentials) error {
	value, err := credentials.encode()
	if remote == "" || err != nil {
		return errors.New("missing sync credentials")
	}
	saveCtx, saveCancel := context.WithTimeout(context.Background(), osCredentialTimeout)
	cmd, cmdErr := credentialSaveCommandContext(saveCtx, runtime.GOOS, remote, value)
	if cmdErr == nil {
		runErr := cmd.Run()
		saveCancel()
		if runErr == nil {
			if stored, loadErr := loadOSCredentials(remote); loadErr == nil && stored == credentials {
				pruneFallbackCredential(remote)
				return nil
			}
		}
	} else {
		saveCancel()
	}
	// Remove any older OS keychain entry so a stale token cannot shadow the
	// newer fallback credential once the keychain becomes accessible again.
	deleteOSCredentials(remote)
	// Headless Linux (SSH/WSL/Docker without D-Bus secret-tool) or Windows:
	// fall back safely to a private mode-0600 file in $TRACE_HOME.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	unlock, err := credentialLock(ctx, "credentials-file.lock")
	if err != nil {
		return err
	}
	defer unlock()
	entries, err := readFallbackCredentialsMap()
	if err != nil {
		return fmt.Errorf("reading fallback credentials: %w", err)
	}
	entries[remote] = credentials
	if err := writeFallbackCredentialsMap(entries); err != nil {
		return fmt.Errorf("saving fallback credentials: %w", err)
	}
	return nil
}

func DeleteCredentials(remote string) error {
	if remote == "" {
		return nil
	}
	deleteOSCredentials(remote)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	unlock, err := credentialLock(ctx, "credentials-file.lock")
	if err != nil {
		return err
	}
	defer unlock()
	entries, err := readFallbackCredentialsMap()
	if err != nil {
		return fmt.Errorf("reading fallback credentials: %w", err)
	}
	if _, ok := entries[remote]; ok {
		delete(entries, remote)
		return writeFallbackCredentialsMap(entries)
	}
	return nil
}

func credentialSaveCommand(goos, remote, value string) (*exec.Cmd, error) {
	return credentialSaveCommandContext(context.Background(), goos, remote, value)
}

func credentialSaveCommandContext(ctx context.Context, goos, remote, value string) (*exec.Cmd, error) {
	var cmd *exec.Cmd
	switch goos {
	case "darwin":
		// A trailing -w reads getpass() from the controlling terminal, not
		// stdin. Use security's command-input mode so credentials never enter
		// process arguments and no interactive password prompt can replace them.
		if strings.ContainsAny(remote, "\r\n\x00") {
			return nil, errors.New("invalid credential account")
		}
		account := `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(remote) + `"`
		input := "add-generic-password -U -a " + account + " -s " + service + " -X " + hex.EncodeToString([]byte(value)) + "\n"
		// Apple's interactive parser has a fixed 4096-byte line buffer.
		if len(input) >= 4096 {
			return nil, errors.New("credentials exceed the macOS credential transport limit")
		}
		cmd = exec.CommandContext(ctx, "security", "-i")
		cmd.Stdin = strings.NewReader(input)
	case "linux":
		cmd = exec.CommandContext(ctx, "secret-tool", "store", "--label=Trace sync", service, remote)
		cmd.Stdin = strings.NewReader(value)
	default:
		return nil, errors.New("OS credential store is not supported")
	}
	return cmd, nil
}

func LoadToken(remote string) (string, error) {
	credentials, err := LoadCredentials(remote)
	if err != nil {
		return "", err
	}
	return credentials.AccessToken, nil
}

func loadOSCredentials(remote string) (Credentials, error) {
	ctx, cancel := context.WithTimeout(context.Background(), osCredentialTimeout)
	defer cancel()
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(ctx, "security", "find-generic-password", "-a", remote, "-s", service, "-w")
	case "linux":
		cmd = exec.CommandContext(ctx, "secret-tool", "lookup", service, remote)
	default:
		return Credentials{}, errors.New("OS credential store is not supported")
	}
	b, err := cmd.Output()
	if err != nil {
		return Credentials{}, fmt.Errorf("loading token from OS credential store: %w", err)
	}
	return decodeCredentials(string(b))
}

func LoadCredentials(remote string) (Credentials, error) {
	if creds, err := loadOSCredentials(remote); err == nil {
		return creds, nil
	}
	entries, err := readFallbackCredentialsMap()
	if err == nil {
		if creds, ok := entries[remote]; ok && creds.AccessToken != "" {
			return creds, nil
		}
	}
	return Credentials{}, errors.New("no sync token found in OS credential store or fallback credentials file")
}
