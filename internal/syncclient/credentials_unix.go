//go:build !windows

package syncclient

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
)

func saveOSCredentials(remote, value string) error {
	ctx, cancel := context.WithTimeout(context.Background(), osCredentialTimeout)
	defer cancel()
	cmd, err := credentialSaveCommandContext(ctx, runtime.GOOS, remote, value)
	if err != nil {
		return err
	}
	return cmd.Run()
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
