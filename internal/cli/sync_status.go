package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
	"github.com/UseTrace-SI/trace-cli/internal/store"
	"github.com/UseTrace-SI/trace-cli/internal/syncclient"
	"github.com/UseTrace-SI/trace-cli/internal/userstate"
	"github.com/spf13/cobra"
)

func syncStatusCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	return &cobra.Command{Use: "status", Short: "Show local upload progress and connection health", RunE: func(c *cobra.Command, _ []string) error {
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		cfg, err := readSyncConfig(root)
		if err != nil {
			return fmt.Errorf("sync is off; run trace login: %w", err)
		}
		h, err := syncclient.ReadHealth(repo.TraceDir(root))
		if err != nil {
			return err
		}
		if h.ConnectionID != cfg.ConnectionID {
			h = syncclient.Health{ConnectionID: cfg.ConnectionID}
		}
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		pending, err := pendingRows(c.Context(), e, cfg)
		if err != nil {
			return err
		}
		storeReady := true
		if runtime.GOOS == "linux" {
			_, lookupErr := exec.LookPath("secret-tool")
			storeReady = lookupErr == nil && os.Getenv("DBUS_SESSION_BUS_ADDRESS") != ""
		}
		expiresAt := savedConnectionExpiry(cfg)
		expired := expiresAt > 0 && expiresAt <= time.Now().UnixMilli()
		paused := userstate.Disabled()
		automatic := cfg.AutoSync && !paused
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"remote": cfg.Remote, "mode": cfg.Mode, "automatic": automatic, "paused": paused, "device": cfg.Device, "pending_rows": pending, "health": h, "expired": expired, "credential_store_available": storeReady})
		}
		_, err = fmt.Fprintf(c.OutOrStdout(), "Project: %s (%s)\nAutomatic sync: %t\nTrace paused: %t\nPending rows: %d\nLast success: %s\nLast error: %s\n", cfg.Remote, cfg.Mode, automatic, paused, pending, formatUnixMillis(h.LastSuccess), h.LastError)
		if expired {
			if cfg.Device {
				fmt.Fprintln(c.OutOrStdout(), "Computer connection expired: run trace login again.")
			} else {
				fmt.Fprintln(c.OutOrStdout(), "Connection expired: run trace connect again.")
			}
		}
		if !storeReady {
			fmt.Fprintln(c.OutOrStdout(), "Linux Secret Service (secret-tool) is unavailable; sync credentials use ~/.trace/credentials.json (mode 0600).")
		}
		if h.Action != "" {
			fmt.Fprintln(c.OutOrStdout(), h.Action)
		}
		return err
	}}
}

// pendingRows counts the rows that were not uploaded to cfg's server yet.
func pendingRows(ctx context.Context, e *engine.Engine, cfg syncclient.Config) (pending int64, err error) {
	state, err := syncclient.ReadState(ctx, e.DB.DB, repo.TraceDir(e.Root), cfg)
	if err != nil {
		return 0, err
	}
	for _, stream := range []string{"sessions", "sessions" + store.ImportedStream, "turns", "turns" + store.ImportedStream, "keyframes", "ops", "commits",
		"messages", "messages" + store.ImportedStream, "comments", "trails", "sync_updates", "context_snapshots"} {
		table, part := store.StreamRange(stream)
		if table == "context_snapshots" && cfg.Mode != "personal" {
			continue
		}
		query := "SELECT count(*) FROM " + table + " WHERE id>? AND " + part
		args := []any{state.Cursors[stream]}
		if table == "commits" {
			query, args = "SELECT count(*) FROM commits", nil
			if cursor := state.Cursors[table]; cursor != "" {
				at, sha, ok := strings.Cut(cursor, ":")
				if !ok {
					return 0, fmt.Errorf("invalid commit cursor")
				}
				millis, err := strconv.ParseInt(at, 10, 64)
				if err != nil {
					return 0, err
				}
				query += " WHERE (at,sha)>(?,?)"
				args = []any{millis, sha}
			}
		}
		var count int64
		if err := e.DB.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
			return 0, err
		}
		pending += count
	}
	return pending, nil
}
