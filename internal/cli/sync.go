package cli

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/daemon"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/oplog"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
	"github.com/UseTrace-SI/trace-cli/internal/syncclient"
	"github.com/UseTrace-SI/trace-cli/internal/userstate"
	"github.com/spf13/cobra"
)

var remoteName = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

func validRemoteName(s string) bool {
	return len(s) <= 200 && remoteName.MatchString(s)
}

const defaultSyncEndpoint = "https://usetrace.si"

func githubRemote(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	var path string
	if strings.HasPrefix(raw, "git@github.com:") {
		path = strings.TrimPrefix(raw, "git@github.com:")
	} else {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "https" && u.Scheme != "ssh") || !strings.EqualFold(u.Hostname(), "github.com") || u.Port() != "" || u.RawQuery != "" || u.Fragment != "" || (u.User != nil && (u.Scheme != "ssh" || u.User.String() != "git")) {
			return "", errors.New("origin is not a supported GitHub URL; use --remote owner/repo")
		}
		path = strings.TrimPrefix(u.Path, "/")
	}
	path = strings.TrimSuffix(path, ".git")
	if !remoteName.MatchString(path) {
		return "", errors.New("origin is not a GitHub repository; use --remote owner/repo")
	}
	return path, nil
}

func discoverRemote(ctx context.Context, root string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "remote", "get-url", "origin")
	cmd.Dir = root
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("finding GitHub origin; use --remote owner/repo: %w", err)
	}
	return githubRemote(string(output))
}

func discoverLoginConfig(ctx context.Context, endpoint string, client *http.Client) (string, bool, error) {
	cfg := syncclient.Config{Endpoint: endpoint, Remote: "a/b", Mode: "pro"}
	if err := cfg.Validate(); err != nil {
		return "", false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(endpoint, "/")+"/api/config", nil)
	if err != nil {
		return "", false, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", false, fmt.Errorf("loading Trace login settings: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false, fmt.Errorf("loading Trace login settings: server returned %s", resp.Status)
	}
	var settings struct {
		ClientID string `json:"clientId"`
		AuthMode string `json:"authMode"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&settings); err != nil {
		return "", false, fmt.Errorf("reading Trace login settings: %w", err)
	}
	if settings.ClientID == "" {
		return "", false, errors.New("GitHub sign-in is not configured on this Trace server yet")
	}
	if settings.AuthMode != "app" && settings.AuthMode != "oauth" {
		return "", false, errors.New("trace server returned an unsupported authentication mode")
	}
	return settings.ClientID, settings.AuthMode == "app", nil
}

func loginPath(root string) string { return filepath.Join(repo.TraceDir(root), "login.json") }

func syncTokenProvider(cfg syncclient.Config) (func(context.Context) (string, error), error) {
	credentials, err := syncclient.LoadConfigCredentials(cfg)
	if err != nil {
		return nil, err
	}
	if cfg.Mode == "personal" {
		var mu sync.Mutex
		var retryAfter time.Time
		return func(ctx context.Context) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			now := time.Now()
			expired := credentials.ExpiresAt != 0 && credentials.ExpiresAt <= now.UnixMilli()
			if !syncclient.PersonalRenewalDue(credentials) || (!expired && now.Before(retryAfter)) {
				return credentials.AccessToken, nil
			}
			renewCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			updated, err := syncclient.RenewPersonalCredentials(renewCtx, cfg)
			if errors.Is(err, syncclient.ErrPersonalConnectionInactive) {
				if cfg.Device {
					return "", fmt.Errorf("computer connection inactive; run trace login again: %w", err)
				}
				return "", fmt.Errorf("dashboard connection inactive; run trace connect again: %w", err)
			}
			if err != nil {
				return "", err
			}
			if updated.AccessToken == credentials.AccessToken {
				retryAfter = now.Add(time.Minute)
			}
			credentials = updated
			return credentials.AccessToken, nil
		}, nil
	}
	var mu sync.Mutex
	return func(ctx context.Context) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		now := time.Now()
		if credentials.ExpiresAt == 0 || credentials.ExpiresAt > now.Add(time.Minute).UnixMilli() {
			return credentials.AccessToken, nil
		}
		if !cfg.GitHubApp {
			return "", errors.New("GitHub login expired; run trace login again")
		}
		var updated syncclient.Credentials
		if cfg.BrokerRefresh {
			updated, err = (syncclient.OAuth{App: true}).RefreshWithPlatform(ctx, cfg.Endpoint, credentials)
		} else {
			updated, err = (syncclient.OAuth{App: true}).Refresh(ctx, cfg.ClientID, credentials)
		}
		if err != nil {
			return "", err
		}
		updated.ProSyncKey, updated.ProSyncSalt = credentials.ProSyncKey, credentials.ProSyncSalt
		if err := syncclient.SaveCredentials(cfg.CredentialKey(), updated); err != nil {
			return "", err
		}
		credentials = updated
		return credentials.AccessToken, nil
	}, nil
}

// saveGitHubLogin saves a legacy Pro/Team login for one Trace server and
// repository. Automatic Pro sync also saves the key derived from
// TRACE_SYNC_PASSPHRASE for background use, with the salt it was derived with.
func saveGitHubLogin(traceDir string, cfg syncclient.Config, credentials syncclient.Credentials) error {
	if cfg.AutoSync && cfg.Mode == "pro" {
		cipher, err := syncclient.LoadCipher(traceDir, os.Getenv("TRACE_SYNC_PASSPHRASE"))
		if err != nil {
			return err
		}
		credentials.ProSyncKey = cipher.KeyForCredentialStore()
		credentials.ProSyncSalt = base64.StdEncoding.EncodeToString(cipher.Salt)
	}
	return syncclient.SaveCredentials(cfg.CredentialKey(), credentials)
}

func configuredCipher(traceDir string, cfg syncclient.Config) (*syncclient.Cipher, error) {
	if passphrase := os.Getenv("TRACE_SYNC_PASSPHRASE"); passphrase != "" {
		return syncclient.LoadCipher(traceDir, passphrase)
	}
	credentials, err := syncclient.LoadConfigCredentials(cfg)
	if err != nil {
		return nil, err
	}
	salt, err := os.ReadFile(filepath.Join(traceDir, "sync-salt"))
	if err != nil {
		return nil, fmt.Errorf("reading Pro sync salt: %w", err)
	}
	// A login from another checkout replaces the saved key. Rows sealed with it
	// but labelled with this checkout's salt could never be recovered.
	if credentials.ProSyncKey != "" && credentials.ProSyncSalt != base64.StdEncoding.EncodeToString(salt) {
		return nil, errors.New("saved Pro sync key was not derived with this checkout's sync salt; run trace login again with TRACE_SYNC_PASSPHRASE set")
	}
	return syncclient.FromKey(credentials.ProSyncKey, salt)
}

func browserCommand(goos, target string) *exec.Cmd {
	switch goos {
	case "darwin":
		return exec.Command("open", target)
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		return exec.Command("xdg-open", target)
	}
}

func openLoginBrowser(target string) bool {
	cmd := browserCommand(runtime.GOOS, target)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return false
	}
	go func() { _ = cmd.Wait() }()
	return true
}

type browserCallback struct {
	code string
	err  error
}

func startBrowserCallback(clientID string) (syncclient.BrowserCode, net.Listener, *http.Server, <-chan browserCallback, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return syncclient.BrowserCode{}, nil, nil, nil, fmt.Errorf("starting local GitHub callback: %w", err)
	}
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d/oauth/callback", listener.Addr().(*net.TCPAddr).Port)
	flow, err := (syncclient.OAuth{}).BrowserAuthorization(clientID, redirectURI)
	if err != nil {
		_ = listener.Close()
		return syncclient.BrowserCode{}, nil, nil, nil, err
	}
	result := make(chan browserCallback, 1)
	server := &http.Server{Handler: browserCallbackHandler(flow, result), ReadHeaderTimeout: 5 * time.Second}
	return flow, listener, server, result, nil
}

func browserCallbackHandler(flow syncclient.BrowserCode, result chan<- browserCallback) http.Handler {
	var once sync.Once
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/oauth/callback" {
			http.NotFound(w, r)
			return
		}
		state := r.URL.Query().Get("state")
		code := r.URL.Query().Get("code")
		var callbackErr error
		if len(state) != len(flow.State) || subtle.ConstantTimeCompare([]byte(state), []byte(flow.State)) != 1 {
			callbackErr = errors.New("GitHub authorization state did not match")
		} else if r.URL.Query().Get("error") != "" {
			callbackErr = errors.New("GitHub authorization was denied")
		} else if code == "" || len(code) > 1024 {
			callbackErr = errors.New("GitHub returned an invalid authorization code")
		}
		status, message := http.StatusOK, "Trace sign-in complete. Return to your terminal."
		if callbackErr != nil {
			status, message = http.StatusBadRequest, "Trace sign-in did not complete. Return to your terminal and try again."
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, message)
		if callbackErr != nil {
			code = ""
		}
		once.Do(func() { result <- browserCallback{code: code, err: callbackErr} })
	})
}

// autoSyncLoop uploads acknowledged local history without holding up hook delivery.
func autoSyncLoop(ctx context.Context, root string, e *engine.Engine, logger *slog.Logger, wake <-chan struct{}) {
	const retryBase = 15 * time.Second
	const retryMax = 5 * time.Minute
	const idleDelay = 5 * time.Minute
	const configCheckDelay = 15 * time.Second
	retryDelay := retryBase
	timer := time.NewTimer(0)
	defer timer.Stop()
	reset := func(delay time.Duration) {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(delay)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
			reset(0)
			continue
		case <-timer.C:
		}
		if userstate.Disabled() {
			reset(configCheckDelay)
			continue
		}
		cfg, err := readSyncConfig(root)
		if err != nil {
			if !os.IsNotExist(err) {
				logger.Warn("automatic sync configuration unavailable", "error", err)
			}
			reset(configCheckDelay)
			continue
		}
		if !cfg.AutoSync {
			retryDelay = retryBase
			reset(configCheckDelay)
			continue
		}
		tokenProvider, err := syncTokenProvider(cfg)
		if err != nil {
			_ = syncclient.RecordAttempt(repo.TraceDir(root), cfg, err)
			logger.Warn("automatic sync unavailable", "error", err)
			reset(retryDelay)
			retryDelay = min(retryDelay*2, retryMax)
			continue
		}
		token, err := tokenProvider(ctx)
		if err != nil {
			_ = syncclient.RecordAttempt(repo.TraceDir(root), cfg, err)
			logger.Warn("automatic sync login unavailable", "error", err)
			reset(retryDelay)
			retryDelay = min(retryDelay*2, retryMax)
			continue
		}
		client := &syncclient.Client{Config: cfg, Token: token, TokenProvider: tokenProvider,
			TraceDir: repo.TraceDir(root), DB: e.DB.DB, Blobs: e.Blobs}
		if cfg.Mode == "pro" {
			client.Cipher, err = configuredCipher(client.TraceDir, cfg)
			if err != nil {
				_ = syncclient.RecordAttempt(client.TraceDir, cfg, err)
				logger.Warn("automatic Pro sync unavailable", "error", err)
				reset(retryDelay)
				retryDelay = min(retryDelay*2, retryMax)
				continue
			}
		}
		blobs, rows, err := syncAutomatically(ctx, client)
		if err != nil {
			logger.Warn("automatic sync failed; will retry", "error", err)
			reset(retryDelay)
			retryDelay = min(retryDelay*2, retryMax)
			continue
		}
		retryDelay = retryBase
		if blobs > 0 || rows > 0 {
			logger.Info("automatic sync complete", "blobs", blobs, "rows", rows)
			reset(retryBase)
		} else {
			reset(idleDelay)
		}
	}
}

// A pause also cancels an upload in progress. Requests already accepted by the
// server stay uploaded; cancellation prevents the remaining transfer work.
func syncAutomatically(ctx context.Context, client *syncclient.Client) (int, int, error) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			if userstate.Disabled() {
				cancel()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	defer func() { cancel(); <-done }()
	if userstate.Disabled() {
		return 0, 0, context.Canceled
	}
	return client.Sync(ctx)
}

func loginCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var remote, mode, endpoint, clientID string
	var githubApp bool
	var autoSync bool
	var deviceAuth bool
	var noBrowser bool
	var device string
	var status bool
	cmd := &cobra.Command{Use: "login", Short: "Sign in once to connect this computer to your Trace dashboard", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		if status {
			return deviceLoginStatus(c, *jsonOutput)
		}
		if mode == "personal" {
			if remote != "" {
				return errors.New("use trace connect --remote for a project-only connection")
			}
			return runDeviceLogin(c, endpoint, device, noBrowser, *jsonOutput)
		}
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		if remote == "" {
			remote, err = discoverRemote(c.Context(), root)
			if err != nil {
				return err
			}
		}
		if !remoteName.MatchString(remote) {
			return errors.New("--remote must be owner/repo")
		}
		if autoSync && mode == "pro" && os.Getenv("TRACE_SYNC_PASSPHRASE") == "" {
			return errors.New("automatic Pro sync requires TRACE_SYNC_PASSPHRASE during login so its key can be saved in the OS credential store")
		}
		if clientID == "" {
			httpClient := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			discoveredID, app, err := discoverLoginConfig(c.Context(), endpoint, httpClient)
			if err != nil {
				return err
			}
			clientID = discoveredID
			if !c.Flags().Changed("github-app") {
				githubApp = app
			}
		}
		cfg := syncclient.Config{Endpoint: endpoint, Remote: remote, Mode: mode, ClientID: clientID, GitHubApp: githubApp}
		if err := cfg.Validate(); err != nil {
			return err
		}
		if clientID == "" {
			return errors.New("--client-id or TRACE_GITHUB_CLIENT_ID is required")
		}
		ctx, stop := signal.NotifyContext(c.Context(), os.Interrupt)
		defer stop()
		oauth := syncclient.OAuth{App: githubApp}
		var credentials syncclient.Credentials
		if githubApp && !deviceAuth {
			flow, listener, server, callback, err := startBrowserCallback(clientID)
			if err != nil {
				return err
			}
			serveErr := make(chan error, 1)
			go func() { serveErr <- server.Serve(listener) }()
			if noBrowser || !openLoginBrowser(flow.AuthURL) {
				_, _ = fmt.Fprintf(c.ErrOrStderr(), "Open this URL to sign in: %s\n", flow.AuthURL)
			} else if _, err := fmt.Fprintln(c.ErrOrStderr(), "Opening GitHub sign-in in your browser..."); err != nil {
				_ = server.Close()
				return err
			}
			timeout, cancel := context.WithTimeout(ctx, 10*time.Minute)
			defer cancel()
			select {
			case result := <-callback:
				_ = server.Close()
				if result.err != nil {
					return result.err
				}
				credentials, err = oauth.ExchangeWithPlatform(timeout, endpoint, flow, result.code)
				if err != nil {
					return err
				}
				cfg.BrokerRefresh = true
			case err := <-serveErr:
				if !errors.Is(err, http.ErrServerClosed) {
					return fmt.Errorf("GitHub callback server failed: %w", err)
				}
				return errors.New("GitHub callback server stopped before sign-in completed")
			case <-timeout.Done():
				_ = server.Close()
				return errors.New("GitHub sign-in timed out; run trace login again")
			}
		} else {
			code, err := oauth.Start(ctx, clientID)
			if err != nil {
				return err
			}
			opened := !noBrowser && openLoginBrowser(code.VerifyURL)
			if opened {
				if _, err := fmt.Fprintf(c.ErrOrStderr(), "Opening GitHub device sign-in. If needed, visit %s and enter code %s.\n", code.VerifyURL, code.UserCode); err != nil {
					return err
				}
			} else if _, err := fmt.Fprintf(c.ErrOrStderr(), "Open %s and enter code %s\n", code.VerifyURL, code.UserCode); err != nil {
				return err
			}
			credentials, err = oauth.WaitCredentials(ctx, clientID, code)
			if err != nil {
				return err
			}
		}
		cfg.AutoSync = autoSync
		if err := saveGitHubLogin(repo.TraceDir(root), cfg, credentials); err != nil {
			return err
		}
		if err := writeSyncConfig(loginPath(root), cfg); err != nil {
			return fmt.Errorf("saving sync configuration: %w", err)
		}
		if autoSync {
			if err := daemon.EnsureRunning(root); err != nil {
				return fmt.Errorf("starting background sync: %w", err)
			}
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"logged_in": true, "remote": remote, "mode": mode})
		}
		if autoSync {
			_, err = fmt.Fprintf(c.OutOrStdout(), "Automatic sync enabled for %s. New history uploads in the background.\n", remote)
		} else {
			_, err = fmt.Fprintf(c.OutOrStdout(), "Sync login saved for %s. Run trace sync when ready.\n", remote)
		}
		return err
	}}
	cmd.Flags().StringVar(&remote, "remote", "", "GitHub owner/repo")
	cmd.Flags().StringVar(&mode, "mode", "personal", "personal computer login, or legacy pro/team GitHub sync")
	cmd.Flags().StringVar(&endpoint, "endpoint", defaultEndpointURL(), "Trace sync server HTTPS URL")
	cmd.Flags().StringVar(&clientID, "client-id", os.Getenv("TRACE_GITHUB_CLIENT_ID"), "GitHub client ID")
	cmd.Flags().BoolVar(&githubApp, "github-app", false, "use fine-grained GitHub App authorization")
	cmd.Flags().BoolVar(&autoSync, "auto-sync", false, "opt in to background upload after login")
	cmd.Flags().BoolVar(&deviceAuth, "device-auth", false, "use device-code sign-in for remote or headless environments")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "print the sign-in URL and code without opening a browser")
	cmd.Flags().StringVar(&device, "device", "", "computer name shown when approving login")
	cmd.Flags().BoolVar(&status, "status", false, "show saved computer login metadata without starting sign-in or checking remote revocation")
	return cmd
}

// uploadDestination binds a terminal confirmation to one repository, login
// and sync mode. The child process receives no connection details in argv.
func uploadDestination(cfg syncclient.Config) string {
	fields := []string{cfg.Endpoint, cfg.Remote, cfg.Mode, cfg.ConnectionID, cfg.CredentialKey(), cfg.ClientID}
	return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%q", fields)))
}

func addUploadGuard(cmd *cobra.Command) {
	cmd.Flags().String("expect-destination", "", "destination shown in the terminal UI")
	_ = cmd.Flags().MarkHidden("expect-destination")
}

func checkUploadDestination(c *cobra.Command, cfg syncclient.Config) error {
	if c.Flags().Changed("expect-destination") {
		expected, err := c.Flags().GetString("expect-destination")
		if err != nil || expected != uploadDestination(cfg) {
			return errors.New("sync destination changed. Check the connection and preview again")
		}
	}
	return nil
}

func syncCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var watch, dryRun bool
	cmd := &cobra.Command{Use: "sync", Short: "Upload local history after login", RunE: func(c *cobra.Command, _ []string) error {
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		if dryRun {
			return printUploadPreview(c.Context(), root, c.OutOrStdout(), *jsonOutput)
		}
		cfg, err := readSyncConfig(root)
		if err != nil {
			return syncLoginError(err)
		}
		if err := checkUploadDestination(c, cfg); err != nil {
			return err
		}
		tokenProvider, err := syncTokenProvider(cfg)
		if err != nil {
			return err
		}
		token, err := tokenProvider(c.Context())
		if err != nil {
			return err
		}
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		client := &syncclient.Client{Config: cfg, Token: token, TokenProvider: tokenProvider, TraceDir: repo.TraceDir(root), DB: e.DB.DB, Blobs: e.Blobs}
		if cfg.Mode == "pro" {
			client.Cipher, err = configuredCipher(client.TraceDir, cfg)
			if err != nil {
				return err
			}
		}
		ctx, stop := signal.NotifyContext(c.Context(), os.Interrupt)
		defer stop()
		for {
			client.Token, err = tokenProvider(ctx)
			if err != nil {
				return err
			}
			blobs, rows, err := client.Sync(ctx)
			if err != nil {
				return err
			}
			if *jsonOutput {
				if err := json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"blobs": blobs, "rows": rows}); err != nil {
					return err
				}
			} else if _, err := fmt.Fprintf(c.OutOrStdout(), "Synced %d blobs and %d rows.\n", blobs, rows); err != nil {
				return err
			}
			if !watch {
				if _, err := oplog.Record(ctx, e.DB.DB, oplog.Input{Command: "sync", Kind: "sync",
					Summary: fmt.Sprintf("synced %d blobs and %d rows", blobs, rows)}); err != nil {
					return err
				}
				return nil
			}
			timer := time.NewTimer(15 * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil
			case <-timer.C:
			}
		}
	}}
	addUploadGuard(cmd)
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "preview uploads without sending data")
	cmd.Flags().BoolVar(&watch, "watch", false, "sync every 15 seconds until interrupted")
	for _, name := range []string{"enable-auto", "disable-auto"} {
		toggle := &cobra.Command{Use: name, Short: "Control background uploads for this project", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
			root, err := initializedRoot(*repoPath)
			if err != nil {
				return err
			}
			cfg, err := readSyncConfig(root)
			if err != nil {
				return err
			}
			if err := checkUploadDestination(c, cfg); err != nil {
				return err
			}
			previous := cfg.AutoSync
			cfg.AutoSync = name == "enable-auto"
			if err := writeSyncConfig(loginPath(root), cfg); err != nil {
				return fmt.Errorf("saving sync configuration: %w", err)
			}
			if previous != cfg.AutoSync {
				e, err := engine.Open(root)
				if err != nil {
					return err
				}
				defer e.Close()
				before := previous
				if _, err := oplog.Record(c.Context(), e.DB.DB, oplog.Input{Command: "sync " + name, Kind: "sync-auto",
					Summary: "automatic sync " + onOff(previous) + " -> " + onOff(cfg.AutoSync), Reversible: true,
					Recipe: oplog.Recipe{Type: oplog.RecipeSyncAuto, AutoSync: &before}}); err != nil {
					return err
				}
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"auto_sync": cfg.AutoSync})
			}
			_, err = fmt.Fprintf(c.OutOrStdout(), "Automatic sync for this project: %t. Run trace sync to upload immediately.\n", cfg.AutoSync)
			return err
		}}
		if name == "enable-auto" {
			addUploadGuard(toggle)
		}
		cmd.AddCommand(toggle)
	}

	cmd.AddCommand(syncPushCommand(repoPath, jsonOutput))
	cmd.AddCommand(syncStatusCommand(repoPath, jsonOutput))
	cmd.AddCommand(pullCommand(repoPath, jsonOutput))
	return cmd
}

func syncPushCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "push",
		Short: "Refresh local context and upload history to your Trace dashboard",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			root, err := initializedRoot(*repoPath)
			if err != nil {
				return err
			}
			if dryRun {
				return printUploadPreview(c.Context(), root, c.OutOrStdout(), *jsonOutput)
			}
			cfg, err := readSyncConfig(root)
			if err != nil {
				return syncLoginError(err)
			}
			if err := checkUploadDestination(c, cfg); err != nil {
				return err
			}
			tokenProvider, err := syncTokenProvider(cfg)
			if err != nil {
				return err
			}
			token, err := tokenProvider(c.Context())
			if err != nil {
				return err
			}
			e, err := engine.Open(root)
			if err != nil {
				return err
			}
			defer e.Close()
			if cfg.Mode == "personal" {
				// Best-effort companion snapshot refresh before pushing so /workspace sees fresh context.
				snapCtx, cancel := context.WithTimeout(c.Context(), 5*time.Second)
				_ = saveCompanionSnapshot(snapCtx, e)
				cancel()
			}
			client := &syncclient.Client{Config: cfg, Token: token, TokenProvider: tokenProvider, TraceDir: repo.TraceDir(root), DB: e.DB.DB, Blobs: e.Blobs}
			if cfg.Mode == "pro" {
				client.Cipher, err = configuredCipher(client.TraceDir, cfg)
				if err != nil {
					return err
				}
			}
			ctx, stop := signal.NotifyContext(c.Context(), os.Interrupt)
			defer stop()
			blobs, rows, err := client.Sync(ctx)
			if err != nil {
				return err
			}
			if _, err := oplog.Record(ctx, e.DB.DB, oplog.Input{Command: "sync push", Kind: "sync",
				Summary: fmt.Sprintf("pushed %d blobs and %d rows", blobs, rows)}); err != nil {
				return err
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"pushed": true, "blobs": blobs, "rows": rows, "remote": cfg.Remote})
			}
			_, err = fmt.Fprintf(c.OutOrStdout(), "Pushed %d blobs and %d rows to %s.\n", blobs, rows, cfg.Remote)
			return err
		},
	}
	addUploadGuard(cmd)
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "preview uploads without sending data")
	return cmd
}

func pullCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var into string
	cmd := &cobra.Command{Use: "pull", Short: "Recover synced history into a fresh Git checkout", RunE: func(c *cobra.Command, _ []string) error {
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		if into == "" {
			return errors.New("--into must name an existing Git checkout")
		}
		cfg, err := readSyncConfig(root)
		if err != nil {
			return syncLoginError(err)
		}
		tokenProvider, err := syncTokenProvider(cfg)
		if err != nil {
			return err
		}
		token, err := tokenProvider(c.Context())
		if err != nil {
			return err
		}
		target, err := repo.FindRoot(into)
		if err != nil {
			return err
		}
		if _, err := os.Stat(repo.TraceDir(target)); err == nil {
			return errors.New("target already has .trace history; choose a fresh checkout")
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("checking target history: %w", err)
		}
		if err := addExclude(target); err != nil {
			return err
		}
		// Objects from an interrupted download stay inside the Git directory,
		// where they are neither committed nor recorded.
		resumeDir, err := gitx.GitPath(target, "trace-pull")
		if err != nil {
			return err
		}
		client := &syncclient.Client{Config: cfg, Token: token, TokenProvider: tokenProvider, ResumeDir: resumeDir}
		ctx, stop := signal.NotifyContext(c.Context(), os.Interrupt)
		defer stop()
		blobs, rows, err := client.Pull(ctx, repo.TraceDir(target), os.Getenv("TRACE_SYNC_PASSPHRASE"))
		if err != nil {
			return err
		}
		// Companion state is derived locally, never transferred as raw SQLite
		// files. A companion failure does not undo successfully recovered history.
		report := companions.Refresh(ctx, target)
		if err := companions.SaveStatus(target, report); err != nil {
			fmt.Fprintln(c.ErrOrStderr(), "History recovered; companion status could not be saved.")
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"blobs": blobs, "rows": rows, "repo": target, "companions": report})
		}
		_, err = fmt.Fprintf(c.OutOrStdout(), "Recovered %d blobs and %d rows into %s. Use trace --repo %s log to inspect history.\n", blobs, rows, target, target)
		if err == nil {
			_, err = fmt.Fprintf(c.OutOrStdout(), "Derived context: brain %s; graph %s.\n", report.Brain.Status, report.Graph.Status)
		}
		return err
	}}
	cmd.Flags().StringVar(&into, "into", "", "fresh Git checkout to receive downloaded history")
	return cmd
}

// syncLoginError explains why the login could not be read. Without one, the
// name of the missing file helps nobody.
func syncLoginError(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return errors.New("sync is off: this computer is not logged in; run `trace login` first")
	}
	return fmt.Errorf("reading sync login; run `trace login` again if it is damaged: %w", err)
}
