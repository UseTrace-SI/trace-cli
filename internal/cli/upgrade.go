package cli

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/release"
	"github.com/spf13/cobra"
)

const (
	traceModulePath      = "github.com/UseTrace-SI/trace-cli"
	homebrewFormula      = "UseTrace-SI/tap/trace"
	maxInstallerBytes    = 1 << 20
	installerDownloadMax = 60 * time.Second
)

// hostedInstallerURL serves scripts/install.sh with the coordinated bundle
// defaults. Tests point it at a local server.
var hostedInstallerURL = "https://usetrace.si/install.sh"
var hostedWindowsInstallerURL = "https://usetrace.si/install.ps1"

// Test seams.
var (
	upgradeExecutable = os.Executable
	readBuildInfo     = debug.ReadBuildInfo
	stdinIsTerminal   = func() bool { return isCharDevice(os.Stdin) }
	runInstaller      = func(ctx context.Context, script string, args []string, stdout, stderr io.Writer) error {
		cmd := exec.CommandContext(ctx, "sh", append([]string{script}, args...)...)
		cmd.Stdin = nil
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		return cmd.Run()
	}
)

// Install methods.
const (
	methodHomebrew  = "homebrew"
	methodInstaller = "installer"
	methodGo        = "go"
	methodNix       = "nix"
	methodUnknown   = "unknown"
)

type installMethod struct {
	Kind       string `json:"kind"`
	Executable string `json:"executable"`
	Dir        string `json:"dir"`
}

// detectInstallMethod infers how this executable was installed from where it
// lives (after resolving symlinks) and how it was built.
func detectInstallMethod(exe string, info *debug.BuildInfo, home string, getenv func(string) string) installMethod {
	return detectInstallMethodForOS(runtime.GOOS, exe, info, home, getenv)
}

func detectInstallMethodForOS(goos, exe string, info *debug.BuildInfo, home string, getenv func(string) string) installMethod {
	resolved := exe
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		resolved = r
	}
	m := installMethod{Kind: methodUnknown, Executable: resolved, Dir: filepath.Dir(resolved)}
	slash := filepath.ToSlash(resolved)
	switch {
	case strings.HasPrefix(slash, "/nix/store/"):
		m.Kind = methodNix
	case strings.Contains(slash, "/Cellar/trace/"):
		m.Kind = methodHomebrew
	case info != nil && info.Main.Path == traceModulePath && info.Main.Sum != "":
		// Only `go install module@version` records a module checksum.
		m.Kind = methodGo
	case sameDir(m.Dir, installerDefaultDirForOS(goos, home, getenv)) || (getenv("TRACE_INSTALL_DIR") != "" && sameDir(m.Dir, getenv("TRACE_INSTALL_DIR"))) || hasInstallerAliasForOS(goos, m.Dir):
		m.Kind = methodInstaller
	case sameDir(m.Dir, goBinDir(home, getenv)):
		m.Kind = methodGo
	}
	return m
}

// installerDefaultDirForOS matches install.sh's (~/.local/bin) and
// install.ps1's (%LOCALAPPDATA%\Programs\Trace\bin) default install directories.
func installerDefaultDirForOS(goos, home string, getenv func(string) string) string {
	if goos == "windows" {
		if localAppData := getenv("LOCALAPPDATA"); localAppData != "" {
			return filepath.Join(localAppData, "Programs", "Trace", "bin")
		}
		if home != "" {
			return filepath.Join(home, "AppData", "Local", "Programs", "Trace", "bin")
		}
		return ""
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".local", "bin")
}

// hasInstallerAliasForOS reports the `trc -> trace` symlink (Unix) or
// `trc.exe` hardlink/copy of `trace.exe` (Windows) created by the installer.
func hasInstallerAliasForOS(goos, dir string) bool {
	if goos == "windows" {
		tracePath := filepath.Join(dir, "trace.exe")
		trcPath := filepath.Join(dir, "trc.exe")
		tInfo, err := os.Stat(tracePath)
		if err != nil || !tInfo.Mode().IsRegular() {
			return false
		}
		aInfo, err := os.Stat(trcPath)
		if err != nil || !aInfo.Mode().IsRegular() {
			return false
		}
		if os.SameFile(tInfo, aInfo) {
			return true
		}
		if tInfo.Size() != aInfo.Size() || tInfo.Size() == 0 {
			return false
		}
		h1, err := fileSHA256(tracePath)
		if err != nil {
			return false
		}
		h2, err := fileSHA256(trcPath)
		return err == nil && h1 == h2
	}
	target, err := os.Readlink(filepath.Join(dir, "trc"))
	return err == nil && target == "trace"
}

func fileSHA256(path string) ([sha256.Size]byte, error) {
	var zero [sha256.Size]byte
	f, err := os.Open(path)
	if err != nil {
		return zero, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return zero, err
	}
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))
	return sum, nil
}

func goBinDir(home string, getenv func(string) string) string {
	if gobin := getenv("GOBIN"); gobin != "" {
		return gobin
	}
	if gopath := filepath.SplitList(getenv("GOPATH")); len(gopath) > 0 && gopath[0] != "" {
		return filepath.Join(gopath[0], "bin")
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, "go", "bin")
}

func sameDir(a, b string) bool {
	if a == "" || b == "" || !filepath.IsAbs(b) {
		return false
	}
	if r, err := filepath.EvalSymlinks(b); err == nil {
		b = r
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// releaseTag is the v-prefixed tag the installer and module proxy use.
func releaseTag(v release.Version) string {
	tag := strings.TrimPrefix(v.String(), "v")
	tag, _, _ = strings.Cut(tag, "+")
	return "v" + tag
}

// shellQuote quotes s for POSIX shells when needed.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./:@=+,") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func installerArgs(m installMethod, target release.Version) []string {
	return []string{"--version", releaseTag(target), "--install-dir", m.Dir}
}

// upgradeInstructions returns the exact command for a method, or a note when
// no command can be given.
func upgradeInstructions(m installMethod, target release.Version) (command, note string) {
	return upgradeInstructionsForOS(runtime.GOOS, m, target)
}

func upgradeInstructionsForOS(goos string, m installMethod, target release.Version) (command, note string) {
	switch m.Kind {
	case methodHomebrew:
		return "brew upgrade " + homebrewFormula, ""
	case methodGo:
		return "go install " + traceModulePath + "/cmd/trace@" + releaseTag(target), "Pin the version: @latest may select an older release line."
	case methodNix:
		return "", "Trace runs from the Nix store; update the Nix profile, flake or configuration that provides it."
	case methodInstaller:
		if goos == "windows" {
			return fmt.Sprintf("powershell -NoProfile -ExecutionPolicy Bypass -Command \"$env:TRACE_VERSION='%s'; irm %s | iex\"", releaseTag(target), hostedWindowsInstallerURL),
				"Run in PowerShell to upgrade the Windows installation."
		}
		args := installerArgs(m, target)
		for i := range args {
			args[i] = shellQuote(args[i])
		}
		return "curl -fsSL " + hostedInstallerURL + " | sh -s -- " + strings.Join(args, " "), ""
	}
	if goos == "windows" {
		return fmt.Sprintf("powershell -NoProfile -ExecutionPolicy Bypass -Command \"$env:TRACE_VERSION='%s'; irm %s | iex\"", releaseTag(target), hostedWindowsInstallerURL),
			fmt.Sprintf("Could not tell how %s was installed. Run in PowerShell to install into your user bin directory.", m.Executable)
	}
	return "curl -fsSL " + hostedInstallerURL + " | sh -s -- --version " + releaseTag(target),
		fmt.Sprintf("Could not tell how %s was installed. The command installs into ~/.local/bin; with Homebrew run `brew upgrade %s` instead.", m.Executable, homebrewFormula)
}

type upgradePlan struct {
	Current         string             `json:"current"`
	CurrentEpoch    int                `json:"current_epoch"`
	Target          string             `json:"target"`
	TargetEpoch     int                `json:"target_epoch"`
	UpdateAvailable bool               `json:"update_available"`
	InstallMethod   installMethod      `json:"install_method"`
	Command         string             `json:"command,omitempty"`
	Note            string             `json:"note,omitempty"`
	Action          string             `json:"action"`
	Yanked          bool               `json:"yanked"`
	Advisories      []release.Advisory `json:"advisories"`
}

func upgradeCommand(jsonOutput *bool, current string) *cobra.Command {
	var targetFlag string
	var dryRun, yes bool
	cmd := &cobra.Command{
		Use:   "upgrade",
		Short: "Upgrade Trace using the method it was installed with",
		Long: `Upgrade Trace to the release announced in the hosted stack manifest, or to --version.

Installs from the hosted installer are upgraded by downloading
` + hostedInstallerURL + ` over HTTPS and running it for the target version in
the same directory. For Homebrew, go install and Nix, the exact command is
printed instead.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return runUpgrade(c, *jsonOutput, current, targetFlag, dryRun, yes)
		},
	}
	cmd.Flags().StringVar(&targetFlag, "version", "", "release to install, such as 0.0.2 (default: the hosted release)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show what would run without changing anything")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	return cmd
}

func runUpgrade(c *cobra.Command, jsonOutput bool, current, targetFlag string, dryRun, yes bool) error {
	out, errOut := c.OutOrStdout(), c.ErrOrStderr()
	exe, err := upgradeExecutable()
	if err != nil {
		return fmt.Errorf("finding the Trace executable: %w", err)
	}
	info, _ := readBuildInfo()
	home, _ := os.UserHomeDir()
	method := detectInstallMethod(exe, info, home, os.Getenv)

	var manifest release.Manifest
	haveManifest := false
	if !updateChecksDisabled(os.Getenv) {
		state, path, err := loadUpdateState()
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(c.Context(), explicitTimeout)
		manifest, err = refreshManifest(ctx, &state, path, time.Now(), true)
		cancel()
		if err != nil {
			return err
		}
		haveManifest = true
	} else if targetFlag == "" {
		return fmt.Errorf("update checks are disabled (TRACE_NO_UPDATE_CHECK=1); pass --version to choose a release")
	}

	plan := upgradePlan{Current: current, CurrentEpoch: release.BinaryEpoch(), InstallMethod: method, Advisories: []release.Advisory{}}
	var target release.Version
	if targetFlag != "" {
		epoch := release.BinaryEpoch()
		if haveManifest {
			epoch = manifest.ReleaseEpoch
		}
		v, ok := release.ParseRef(targetFlag, epoch)
		if !ok {
			return fmt.Errorf("invalid --version %q (expected a semantic version such as 0.0.2)", targetFlag)
		}
		target = v
	} else {
		target = manifest.Latest
	}
	plan.Target, plan.TargetEpoch = target.String(), target.Epoch
	if haveManifest {
		st := computeUpdateStatus(current, manifest)
		plan.Yanked, plan.Advisories = st.Yanked, st.Advisories
		if manifest.IsYanked(target) {
			return fmt.Errorf("release %s is yanked; choose another release with --version", target.String())
		}
	}
	cur, curValid := currentRelease(current)
	plan.UpdateAvailable = !curValid || release.Newer(target, cur)
	if !plan.UpdateAvailable && targetFlag == "" {
		plan.Action = "none"
		if jsonOutput {
			return json.NewEncoder(out).Encode(plan)
		}
		fmt.Fprintf(out, "Trace %s is up to date.\n", current)
		printSecurityLines(out, plan)
		return nil
	}
	plan.Command, plan.Note = upgradeInstructions(method, target)
	runnable := method.Kind == methodInstaller && (runtime.GOOS == "darwin" || runtime.GOOS == "linux")
	switch {
	case !runnable:
		plan.Action = "print"
	case dryRun:
		plan.Action = "dry-run"
	default:
		plan.Action = "run"
	}
	if jsonOutput && plan.Action != "run" {
		return json.NewEncoder(out).Encode(plan)
	}
	if !jsonOutput {
		describeUpgrade(out, plan, curValid && !plan.UpdateAvailable)
	}
	if plan.Action != "run" {
		return nil
	}
	if !yes {
		if jsonOutput || !stdinIsTerminal() {
			return fmt.Errorf("confirmation required: rerun with --yes to upgrade without a prompt")
		}
		fmt.Fprintf(out, "Upgrade Trace in %s to %s? [y/N] ", method.Dir, target.String())
		answer, _ := bufio.NewReader(c.InOrStdin()).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			return fmt.Errorf("upgrade cancelled")
		}
	}
	installerOut := out
	if jsonOutput {
		installerOut = errOut // keep stdout valid JSON
	}
	if err := upgradeWithInstaller(c.Context(), method, target, installerOut, errOut); err != nil {
		return err
	}
	if jsonOutput {
		plan.Action = "upgraded"
		return json.NewEncoder(out).Encode(plan)
	}
	fmt.Fprintln(out, "Restart running Trace daemons so they use the new binary: in each traced repository run `trace daemon stop` and then `trace daemon start`.")
	return nil
}

func describeUpgrade(out io.Writer, plan upgradePlan, notNewer bool) {
	fmt.Fprintf(out, "Current: %s\nTarget: %s\nInstalled with: %s (%s)\n", plan.Current, plan.Target, plan.InstallMethod.Kind, plan.InstallMethod.Executable)
	if notNewer {
		fmt.Fprintf(out, "Note: %s is not newer than the current version.\n", plan.Target)
	}
	printSecurityLines(out, plan)
	switch plan.Action {
	case "print":
		if plan.Command != "" {
			fmt.Fprintf(out, "Upgrade with:\n  %s\n", plan.Command)
		}
		if plan.Note != "" {
			fmt.Fprintln(out, plan.Note)
		}
	case "dry-run":
		fmt.Fprintf(out, "Would download %s over HTTPS and run the equivalent of:\n  %s\n", hostedInstallerURL, plan.Command)
	}
}

func printSecurityLines(out io.Writer, plan upgradePlan) {
	st := updateStatus{Current: plan.Current, Yanked: plan.Yanked, Advisories: plan.Advisories}
	for _, line := range st.securityLines() {
		fmt.Fprintln(out, "Warning: "+line)
	}
}

// upgradeWithInstaller downloads the hosted installer over HTTPS and runs it
// for the target version in the current install directory. The installer
// verifies the release archive's SHA-256 checksum and rolls back on failure.
func upgradeWithInstaller(ctx context.Context, m installMethod, target release.Version, stdout, stderr io.Writer) error {
	if !strings.HasPrefix(hostedInstallerURL, "https://") {
		return fmt.Errorf("installer URL must use HTTPS")
	}
	script, err := downloadInstaller(ctx)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp("", "trace-install-*.sh")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(script); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := runInstaller(ctx, f.Name(), installerArgs(m, target), stdout, stderr); err != nil {
		return fmt.Errorf("installer failed: %w", err)
	}
	return nil
}

func downloadInstaller(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, installerDownloadMax)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, hostedInstallerURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := newUpdateClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("downloading the installer: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("installer download returned %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxInstallerBytes+1))
	if err != nil {
		return nil, fmt.Errorf("downloading the installer: %w", err)
	}
	if len(b) > maxInstallerBytes {
		return nil, fmt.Errorf("installer exceeds %d bytes", maxInstallerBytes)
	}
	if !bytes.HasPrefix(b, []byte("#!/bin/sh\n")) {
		return nil, fmt.Errorf("downloaded installer is not a POSIX shell script")
	}
	return b, nil
}
