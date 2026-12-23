package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/repo"
	"github.com/spf13/cobra"
)

func doctorBundleCommand() *cobra.Command {
	return &cobra.Command{Use: "bundle [file]", Short: "Save the check results to a file for a bug report, without log contents", Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			file := "trace-doctor.json"
			if len(args) == 1 {
				file = args[0]
			}
			doctor := c.Parent()
			if err := doctor.Flags().Set("bundle", file); err != nil {
				return fmt.Errorf("choosing the bundle file: %w", err)
			}
			doctor.SetContext(c.Context())
			doctor.SetOut(c.OutOrStdout())
			return doctor.RunE(doctor, nil)
		}}
}

const logFollowInterval = 500 * time.Millisecond

func doctorLogsCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var tail int
	var follow bool
	cmd := &cobra.Command{Use: "logs", Short: "Show the recorder's recent log lines", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		if tail < 0 {
			return errors.New("tail must not be negative")
		}
		if follow && *jsonOutput {
			return errors.New("--follow cannot be combined with --json")
		}
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		path := filepath.Join(repo.TraceDir(root), "daemon.log")
		data, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("reading the recorder log: %w", err)
		}
		lines := []string{}
		if text := strings.TrimRight(string(data), "\n"); text != "" {
			lines = strings.Split(text, "\n")
		}
		if tail > 0 && len(lines) > tail {
			lines = lines[len(lines)-tail:]
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"path": path, "lines": lines})
		}
		if len(lines) == 0 && !follow {
			_, err := fmt.Fprintln(c.OutOrStdout(), "The recorder has not logged anything here.")
			return err
		}
		for _, line := range lines {
			if _, err := fmt.Fprintln(c.OutOrStdout(), line); err != nil {
				return err
			}
		}
		if !follow {
			return nil
		}
		offset := int64(len(data))
		ticker := time.NewTicker(logFollowInterval)
		defer ticker.Stop()
		for {
			select {
			case <-c.Context().Done():
				return nil
			case <-ticker.C:
				if offset, err = copyNewLog(c.OutOrStdout(), path, offset); err != nil {
					return err
				}
			}
		}
	}}
	cmd.Flags().IntVar(&tail, "tail", 100, "show the last N lines (0 for all)")
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "keep printing new lines")
	return cmd
}

// copyNewLog prints what was added after offset. A log that got shorter was
// rotated, so it is read from its start.
func copyNewLog(w io.Writer, path string, offset int64) (int64, error) {
	file, err := os.Open(path)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return offset, fmt.Errorf("reading the recorder log: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return offset, fmt.Errorf("reading the recorder log: %w", err)
	}
	if info.Size() < offset {
		offset = 0
	}
	var added bytes.Buffer
	n, err := io.Copy(&added, io.NewSectionReader(file, offset, info.Size()-offset))
	if err != nil {
		return offset, fmt.Errorf("reading the recorder log: %w", err)
	}
	_, err = w.Write(added.Bytes())
	return offset + n, err
}
