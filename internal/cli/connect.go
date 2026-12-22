package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/daemon"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/syncclient"
	"github.com/spf13/cobra"
)

// beginProjectConnect asks the platform for approval to connect one repository.
func beginProjectConnect(ctx context.Context, root, remote, endpoint, device string) (syncclient.Config, syncclient.Pairing, error) {
	if remote == "" {
		var err error
		remote, err = discoverRemote(ctx, root)
		if err != nil {
			remote = localProjectName(root)
		}
	}
	if !validRemoteName(remote) {
		return syncclient.Config{}, syncclient.Pairing{}, fmt.Errorf("--remote must be a project name in owner/repo form (at most 200 characters)")
	}
	if device == "" {
		device, _ = os.Hostname()
	}
	cfg := syncclient.Config{Endpoint: endpoint, Remote: strings.ToLower(remote), Mode: "personal", AutoSync: true}
	flow, err := syncclient.StartPairing(ctx, nil, cfg, sanitizeDeviceName(device))
	return cfg, flow, err
}

// finishProjectConnect waits for approval, saves the connection and starts
// background sync.
func finishProjectConnect(ctx context.Context, root string, cfg syncclient.Config, flow syncclient.Pairing) error {
	credentials, err := syncclient.WaitPairing(ctx, nil, cfg.Endpoint, flow)
	if err != nil {
		return err
	}
	cfg.ConnectionID = credentials.ConnectionID
	cfg.ConnectionExpiresAt = credentials.ExpiresAt
	if err := syncclient.SaveCredentials(cfg.CredentialKey(), credentials); err != nil {
		return err
	}
	if err := writeSyncConfig(loginPath(root), cfg); err != nil {
		return fmt.Errorf("saving dashboard connection: %w", err)
	}
	report := companions.Refresh(ctx, root)
	if err := companions.SaveStatus(root, report); err != nil {
		return err
	}
	e, err := engine.Open(root)
	if err != nil {
		return err
	}
	err = saveCompanionSnapshot(ctx, e)
	if err := errors.Join(err, e.Close()); err != nil {
		return err
	}
	if err := daemon.EnsureRunning(root); err != nil {
		return fmt.Errorf("starting background sync: %w", err)
	}
	if !daemon.PersonalSyncReady(filepath.Join(root, ".trace")) {
		return fmt.Errorf("connection saved, but the running daemon predates personal sync; run trace daemon stop, trace daemon start, then trace sync")
	}
	return nil
}

func connectCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var remote, endpoint, device string
	var noBrowser, preview bool
	cmd := &cobra.Command{Use: "connect", Short: "Connect this repository to your private hosted dashboard", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		if preview {
			return printUploadPreview(c.Context(), root, c.OutOrStdout(), *jsonOutput)
		}
		if _, err := fmt.Fprintln(c.ErrOrStderr(), "Approval uploads existing and future history. Source files stay byte-exact and may contain credentials. Personal sync is server-encrypted. Review with trace connect --preview before approving."); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(c.Context(), 10*time.Minute)
		defer cancel()
		cfg, flow, err := beginProjectConnect(ctx, root, remote, endpoint, device)
		if err != nil {
			return err
		}
		if flow.UserCode != "" {
			if _, err := fmt.Fprintf(c.ErrOrStderr(), "Approve this repository in your Trace dashboard:\n%s\nConfirmation code: %s\n", flow.VerificationURI, flow.UserCode); err != nil {
				return err
			}
		} else if _, err := fmt.Fprintf(c.ErrOrStderr(), "Approve this repository in your Trace dashboard:\n%s\n", flow.VerificationURI); err != nil {
			return err
		}
		if !noBrowser {
			_ = openLoginBrowser(flow.VerificationURI)
		}
		if err := finishProjectConnect(ctx, root, cfg, flow); err != nil {
			return err
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"connected": true, "remote": cfg.Remote, "mode": "personal", "dashboard": strings.TrimRight(endpoint, "/") + "/workspace"})
		}
		_, err = fmt.Fprintf(c.OutOrStdout(), "Connected %s to %s/workspace. Existing history and new turns sync in the background.\n", cfg.Remote, strings.TrimRight(endpoint, "/"))
		return err
	}}
	cmd.Flags().BoolVar(&preview, "preview", false, "inspect upload scope and potential source secrets without connecting")
	cmd.Flags().StringVar(&remote, "remote", "", "project name, such as owner/repo (defaults to GitHub remote)")
	cmd.Flags().StringVar(&endpoint, "endpoint", defaultSyncEndpoint, "Trace dashboard HTTPS URL")
	cmd.Flags().StringVar(&device, "device", "", "device name shown when approving the connection")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "print the approval URL without opening a browser")
	return cmd
}
