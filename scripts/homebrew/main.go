package main

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/release"
)

var versionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?$`)

func formula(version string, checksums []byte) ([]byte, error) {
	if !versionPattern.MatchString(version) {
		return nil, errors.New("invalid release version")
	}
	known := map[string]string{}
	scanner := bufio.NewScanner(bytes.NewReader(checksums))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) != 2 {
			continue
		}
		if len(fields[0]) != 64 {
			continue
		}
		if _, err := hex.DecodeString(fields[0]); err != nil {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		if _, exists := known[name]; exists {
			return nil, fmt.Errorf("duplicate checksum for %s", name)
		}
		known[name] = strings.ToLower(fields[0])
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("reading checksums: %w", err)
	}
	var b strings.Builder
	b.WriteString("class Trace < Formula\n")
	b.WriteString("  desc \"Local coding-agent history and rewind\"\n")
	b.WriteString("  homepage \"https://usetrace.si\"\n")
	fmt.Fprintf(&b, "  version %q\n", version)
	b.WriteString("  license \"Apache-2.0\"\n")
	// Homebrew compares version_scheme before the version, so the 0.0.1
	// line (epoch 1) upgrades installs of 1.1.0-solo.N (epoch 0) even
	// though its number is lower.
	if release.DefaultEpoch > 0 {
		fmt.Fprintf(&b, "  version_scheme %d\n", release.DefaultEpoch)
	}
	b.WriteString("\n  livecheck do\n    url \"https://usetrace.si/stack.json\"\n    strategy :json do |json|\n      json[\"version\"]\n    end\n  end\n\n")
	for _, osName := range []string{"darwin", "linux"} {
		platform := "macos"
		if osName == "linux" {
			platform = "linux"
		}
		fmt.Fprintf(&b, "  on_%s do\n", platform)
		for _, arch := range []struct{ goArch, homebrew string }{{"arm64", "arm"}, {"amd64", "intel"}} {
			archive := fmt.Sprintf("trace_%s_%s_%s.tar.gz", version, osName, arch.goArch)
			sha, ok := known[archive]
			if !ok {
				return nil, fmt.Errorf("missing checksum for %s", archive)
			}
			fmt.Fprintf(&b, "    on_%s do\n", arch.homebrew)
			fmt.Fprintf(&b, "      url %q\n", "https://usetrace.si/downloads/v"+version+"/"+archive)
			fmt.Fprintf(&b, "      sha256 %q\n", sha)
			b.WriteString("    end\n")
		}
		b.WriteString("  end\n\n")
	}
	b.WriteString("  def install\n    bin.install \"trace\", \"trace-brain\", \"trace-graph\"\n    bin.install_symlink bin/\"trace\" => \"trc\"\n    prefix.install \"THIRD_PARTY_NOTICES\"\n    generate_completions_from_executable(bin/\"trace\", \"completion\")\n    generate_completions_from_executable(bin/\"trace-brain\", \"completion\")\n    generate_completions_from_executable(bin/\"trace-graph\", \"completion\")\n  end\n\n")
	b.WriteString("  test do\n    assert_match version.to_s, shell_output(\"#{bin}/trace version\")\n    assert_match version.to_s, shell_output(\"#{bin}/trc version\")\n    assert_match version.to_s, shell_output(\"#{bin}/trace-brain version\")\n    assert_match version.to_s, shell_output(\"#{bin}/trace-graph version\")\n  end\n")
	b.WriteString("end\n")
	return []byte(b.String()), nil
}

func run(version, checksumsPath, outPath string) error {
	checksums, err := os.ReadFile(checksumsPath)
	if err != nil {
		return fmt.Errorf("reading checksums: %w", err)
	}
	data, err := formula(version, checksums)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(outPath), ".trace-formula-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0644); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), outPath)
}

func main() {
	version := flag.String("version", "", "release version without v")
	checksums := flag.String("checksums", "", "GoReleaser checksum file")
	out := flag.String("out", "", "formula output path")
	flag.Parse()
	if *version == "" || *checksums == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "version, checksums, and out are required")
		os.Exit(2)
	}
	if err := run(*version, *checksums, *out); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
