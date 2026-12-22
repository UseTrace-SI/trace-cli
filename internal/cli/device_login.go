package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/UseTrace-SI/trace-cli/internal/syncclient"
	"github.com/UseTrace-SI/trace-cli/internal/userstate"
	"github.com/spf13/cobra"
)

func sanitizeDeviceName(raw string) string {
	var b strings.Builder
	count := 0
	for _, r := range strings.TrimSpace(raw) {
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
		count++
		if count >= 80 {
			break
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return "My computer"
	}
	return out
}

// beginDeviceLogin asks the platform for a one-time code that connects every
// traced project on this computer.
func beginDeviceLogin(ctx context.Context, endpoint, device string) (syncclient.Config, syncclient.Pairing, error) {
	if device == "" {
		device, _ = os.Hostname()
	}
	cfg := syncclient.Config{Endpoint: endpoint, Remote: "device/all-projects", Mode: "personal", Device: true, AutoSync: true}
	flow, err := syncclient.StartDeviceLogin(ctx, nil, cfg, sanitizeDeviceName(device))
	return cfg, flow, err
}

// finishDeviceLogin waits for approval and saves the connection.
func finishDeviceLogin(ctx context.Context, cfg syncclient.Config, flow syncclient.Pairing) error {
	path, err := userstate.Path("device.json")
	if err != nil {
		return err
	}
	_, statErr := os.Stat(path)
	if statErr != nil && !os.IsNotExist(statErr) {
		return statErr
	}
	credentials, err := syncclient.WaitPairing(ctx, nil, cfg.Endpoint, flow)
	if err != nil {
		return err
	}
	cfg.ConnectionID, cfg.ConnectionExpiresAt = credentials.ConnectionID, credentials.ExpiresAt
	if err := syncclient.SaveCredentials(cfg.CredentialKey(), credentials); err != nil {
		return err
	}
	// First login is separate from enabling recording/uploads. Failed login
	// attempts do not change an existing user's recording preferences.
	if os.IsNotExist(statErr) {
		if err := userstate.SetDisabled(true); err != nil {
			return err
		}
	}
	if err := writeSyncConfig(path, cfg); err != nil {
		return fmt.Errorf("saving computer connection: %w", err)
	}
	return nil
}

func runDeviceLogin(c *cobra.Command, endpoint, device string, noBrowser, jsonOutput bool) error {
	ctx, stop := signal.NotifyContext(c.Context(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cfg, flow, err := beginDeviceLogin(ctx, endpoint, device)
	if err != nil {
		return err
	}
	if jsonOutput {
		if err := json.NewEncoder(c.ErrOrStderr()).Encode(map[string]any{"status": "authorization_pending", "user_code": flow.UserCode, "verification_uri": flow.VerificationURI, "expires_at": flow.ExpiresAt, "scope": "account"}); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintf(c.ErrOrStderr(), "Your one-time code: %s\nOpen %s and enter this code to approve this computer.\nApproval connects all traced projects to your private dashboard. When enabled, existing history and future turns upload automatically. Source bytes may contain credentials and are server-encrypted.\n", flow.UserCode, flow.VerificationURI); err != nil {
			return err
		}
	}
	if !noBrowser {
		_ = openLoginBrowser(flow.VerificationURI)
	}
	if err := finishDeviceLogin(ctx, cfg, flow); err != nil {
		return err
	}
	if jsonOutput {
		return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"logged_in": true, "scope": "account", "dashboard": strings.TrimRight(endpoint, "/") + "/workspace", "enabled": !userstate.Disabled()})
	}
	_, err = fmt.Fprintf(c.OutOrStdout(), "Logged in. Run trace enable to record projects and sync automatically.\nDashboard: %s/workspace\n", strings.TrimRight(endpoint, "/"))
	return err
}

func deviceLoginStatus(c *cobra.Command, jsonOutput bool) error {
	path, err := userstate.Path("device.json")
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	var cfg syncclient.Config
	configured := err == nil
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if configured {
		if err := json.Unmarshal(data, &cfg); err != nil {
			return err
		}
		if !cfg.Device || cfg.ConnectionID == "" {
			return fmt.Errorf("invalid computer login; run trace login")
		}
	}
	expiresAt := savedConnectionExpiry(cfg)
	expired := configured && expiresAt > 0 && expiresAt <= time.Now().UnixMilli()
	if jsonOutput {
		return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"configured": configured, "expired": expired, "paused": userstate.Disabled(), "endpoint": cfg.Endpoint, "expires_at": expiresAt, "scope": "account"})
	}
	if !configured {
		_, err = fmt.Fprintln(c.OutOrStdout(), "No computer login saved. Run trace login.")
		return err
	}
	_, err = fmt.Fprintf(c.OutOrStdout(), "Computer login: %s\nExpired: %t\nTrace paused: %t\n", cfg.Endpoint, expired, userstate.Disabled())
	return err
}

func writeSyncConfig(path string, cfg syncclient.Config) error {
	data, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".connection-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

// Explicit project settings always take precedence, including a paused project.
// Account credentials remain in the OS credential store; neither config stores
// the token. Dynamic defaults let existing daemons discover a later login.
func readSyncConfig(root string) (syncclient.Config, error) {
	var cfg syncclient.Config
	var projectAuto *bool
	data, err := os.ReadFile(loginPath(root))
	if err == nil {
		err = json.Unmarshal(data, &cfg)
		if err != nil || !cfg.Device {
			return cfg, err
		}
		auto := cfg.AutoSync
		projectAuto = &auto
	}
	if err != nil && !os.IsNotExist(err) {
		return cfg, err
	}
	path, err := userstate.Path("device.json")
	if err != nil {
		return cfg, err
	}
	data, err = os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, err
	}
	if !cfg.Device || cfg.Mode != "personal" || cfg.ConnectionID == "" {
		return cfg, fmt.Errorf("invalid computer connection; run trace login again")
	}
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	if projectAuto != nil {
		cfg.AutoSync = *projectAuto
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	output, remoteErr := exec.CommandContext(ctx, "git", "-C", root, "remote", "get-url", "origin").Output()
	if remoteErr == nil {
		cfg.Remote = projectRemoteName(strings.TrimSpace(string(output)))
	}
	if remoteErr != nil || cfg.Remote == "" {
		cfg.Remote = localProjectName(root)
	}
	return cfg, nil
}

func localProjectName(root string) string {
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		canonical = filepath.Clean(root)
	}
	return projectName("local", filepath.Base(canonical), canonical)
}

func projectRemoteName(raw string) string {
	if name, err := githubRemote(raw); err == nil {
		return strings.ToLower(name)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		// SCP-style Git remotes use user@host:path. Credentials/user names are
		// deliberately omitted from the project identity.
		_, tail, ok := strings.Cut(raw, "@")
		if !ok {
			return ""
		}
		host, path, ok := strings.Cut(tail, ":")
		if !ok || host == "" || path == "" {
			return ""
		}
		u, err = url.Parse("ssh://" + host + "/" + path)
	}
	if err != nil || u.Host == "" || u.Path == "" {
		return ""
	}
	path := strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git")
	if path == "" {
		return ""
	}
	return projectName("project", filepath.Base(path), strings.ToLower(u.Host)+"/"+path)
}

func projectName(namespace, base, identity string) string {
	slug := strings.Map(func(r rune) rune {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_') {
			return unicode.ToLower(r)
		}
		return '-'
	}, base)
	if len(slug) > 60 {
		slug = slug[:60]
	}
	digest := sha256.Sum256([]byte(identity))
	return fmt.Sprintf("%s/%s-%x", namespace, slug, digest[:6])
}

func formatUnixMillis(ms int64) string {
	if ms <= 0 {
		return "never"
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}

func savedConnectionExpiry(cfg syncclient.Config) int64 {
	if cfg.Mode == "personal" && cfg.ConnectionID != "" {
		if credentials, err := syncclient.LoadCredentials(cfg.CredentialKey()); err == nil &&
			credentials.ConnectionID == cfg.ConnectionID && credentials.ExpiresAt > 0 {
			return credentials.ExpiresAt
		}
	}
	return cfg.ConnectionExpiresAt
}

func logoutCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var offline, project bool
	cmd := &cobra.Command{
		Use:   "logout",
		Short: "Revoke this computer's Trace login and clear saved sync credentials",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			remoteRevoked := false
			removedDevice := false
			removedProject := false

			revokeAndDelete := func(cfg syncclient.Config) error {
				if cfg.Endpoint == "" {
					return nil
				}
				if cfg.Mode == "personal" {
					ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
					defer cancel()
					revoked, err := syncclient.ForgetPersonalConnection(ctx, cfg, offline)
					remoteRevoked = remoteRevoked || revoked
					return err
				}
				return syncclient.DeleteCredentials(cfg.CredentialKey())
			}

			if path, err := userstate.Path("device.json"); err == nil {
				if data, err := os.ReadFile(path); err == nil {
					var cfg syncclient.Config
					if json.Unmarshal(data, &cfg) == nil {
						if err := revokeAndDelete(cfg); err != nil {
							return err
						}
					}
					if err := os.Remove(path); err == nil {
						removedDevice = true
					}
				}
			}

			if project {
				if root, err := initializedRoot(*repoPath); err == nil {
					lp := loginPath(root)
					if data, err := os.ReadFile(lp); err == nil {
						var cfg syncclient.Config
						if json.Unmarshal(data, &cfg) == nil {
							if err := revokeAndDelete(cfg); err != nil {
								return err
							}
						}
						if err := os.Remove(lp); err == nil {
							removedProject = true
						}
					}
				}
			}

			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{
					"logged_out":      true,
					"remote_revoked":  remoteRevoked,
					"device_removed":  removedDevice,
					"project_removed": removedProject,
				})
			}
			if !removedDevice && !removedProject {
				_, err := fmt.Fprintln(c.OutOrStdout(), "Already logged out (no saved login found).")
				return err
			}
			status := "local credentials cleared"
			if remoteRevoked {
				status = "server connection revoked and local credentials cleared"
			}
			_, err := fmt.Fprintf(c.OutOrStdout(), "Logged out (%s).\n", status)
			return err
		},
	}
	cmd.Flags().BoolVar(&offline, "offline", false, "clear local credentials without contacting the server")
	cmd.Flags().BoolVar(&project, "project", false, "also remove this repository's .trace/login.json connection")
	return cmd
}

func whoamiCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var offline bool
	cmd := &cobra.Command{
		Use:   "whoami",
		Short: "Verify and display the active Trace login and connection status",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			var cfg syncclient.Config
			source := ""
			if root, err := initializedRoot(*repoPath); err == nil {
				if loaded, err := readSyncConfig(root); err == nil {
					cfg = loaded
					source = "project"
					if loaded.Device {
						source = "account"
					}
				}
			}
			if source == "" {
				if path, err := userstate.Path("device.json"); err == nil {
					if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, &cfg) == nil && cfg.Endpoint != "" {
						source = "account"
					}
				}
			}
			if source == "" {
				if *jsonOutput {
					return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{
						"authenticated": false,
						"paused":        userstate.Disabled(),
					})
				}
				_, err := fmt.Fprintln(c.OutOrStdout(), "Not logged in. Run `trace login` to connect this computer.")
				return err
			}

			expiresAt := savedConnectionExpiry(cfg)
			liveChecked := false
			liveOK := false
			liveErr := ""
			var remoteInfo syncclient.WhoamiResult

			if !offline && cfg.Mode == "personal" {
				creds, err := syncclient.LoadConfigCredentials(cfg)
				if err != nil {
					liveErr = err.Error()
				} else {
					ctx, cancel := context.WithTimeout(c.Context(), 5*time.Second)
					info, err := syncclient.WhoamiWithCredentials(ctx, nil, cfg.Endpoint, creds)
					cancel()
					liveChecked = true
					if err != nil {
						liveErr = err.Error()
					} else {
						liveOK = info.Authenticated && info.ConnectionID == cfg.ConnectionID
						remoteInfo = info
						if liveOK {
							expiresAt = info.ExpiresAt
						} else {
							liveErr = "server returned a different connection identity"
						}
					}
				}
			} else if cfg.Mode != "personal" {
				if _, err := syncclient.LoadConfigCredentials(cfg); err != nil {
					liveChecked = true
					liveErr = err.Error()
				}
			}
			localExpired := expiresAt > 0 && expiresAt <= time.Now().UnixMilli()

			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{
					"authenticated": (!liveChecked && !localExpired) || liveOK,
					"live_checked":  liveChecked,
					"live_ok":       liveOK,
					"live_error":    liveErr,
					"endpoint":      cfg.Endpoint,
					"mode":          cfg.Mode,
					"scope":         source,
					"device":        remoteInfo.Device,
					"connection_id": cfg.ConnectionID,
					"expires_at":    expiresAt,
					"expired":       localExpired,
					"paused":        userstate.Disabled(),
				})
			}

			stateLabel := "saved locally"
			if liveChecked {
				if liveOK {
					stateLabel = "verified live"
				} else {
					stateLabel = "invalid (" + liveErr + ")"
				}
			} else if localExpired {
				stateLabel = "expired"
			}
			deviceName := remoteInfo.Device
			if deviceName == "" {
				deviceName = "this computer"
			}
			_, err := fmt.Fprintf(c.OutOrStdout(), "Status:     %s\nEndpoint:   %s\nScope:      %s (%s)\nDevice:     %s\nExpires:    %s\nTrace:      %s\n",
				stateLabel,
				cfg.Endpoint,
				source,
				cfg.Mode,
				deviceName,
				formatUnixMillis(expiresAt),
				map[bool]string{true: "paused", false: "enabled"}[userstate.Disabled()],
			)
			return err
		},
	}
	cmd.Flags().BoolVar(&offline, "offline", false, "inspect saved login metadata without contacting the server")
	return cmd
}
