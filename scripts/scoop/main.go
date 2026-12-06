// Command scoop writes the Scoop manifest of a published Trace release.
//
// It is the Windows counterpart of scripts/homebrew: the manifest is generated
// from a release version and the published checksums.txt, never written by
// hand, so its hashes always come from real archives.
//
//	go run ./scripts/scoop --version 0.0.1 --checksums checksums.txt --out bucket/trace.json
//
// The release must contain trace_<version>_windows_amd64.zip and
// trace_<version>_windows_arm64.zip, each holding trace.exe, trace-brain.exe
// and trace-graph.exe.
package main

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// versionPattern is the grammar of the coordinated release build: a semantic
// version with an optional prerelease. Nothing else may reach a URL.
var versionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?$`)

// targets maps Scoop architecture names to the archive architecture.
var targets = []struct{ scoop, goArch string }{{"64bit", "amd64"}, {"arm64", "arm64"}}

type download struct {
	URL  string `json:"url"`
	Hash string `json:"hash"`
}

type scoopManifest struct {
	Version      string              `json:"version"`
	Description  string              `json:"description"`
	Homepage     string              `json:"homepage"`
	License      string              `json:"license"`
	Architecture map[string]download `json:"architecture"`
	Bin          []any               `json:"bin"`
}

func manifest(version string, checksums []byte) ([]byte, error) {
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
	m := scoopManifest{
		Version:      version,
		Description:  "Local coding-agent history and rewind",
		Homepage:     "https://usetrace.si",
		License:      "Apache-2.0",
		Architecture: map[string]download{},
		// A two-element entry is a Scoop alias: trc runs trace.exe.
		Bin: []any{"trace.exe", []string{"trace.exe", "trc"}, "trace-brain.exe", "trace-graph.exe"},
	}
	for _, target := range targets {
		archive := fmt.Sprintf("trace_%s_windows_%s.zip", version, target.goArch)
		sha, ok := known[archive]
		if !ok {
			return nil, fmt.Errorf("missing checksum for %s", archive)
		}
		m.Architecture[target.scoop] = download{
			URL:  "https://usetrace.si/downloads/v" + version + "/" + archive,
			Hash: sha,
		}
	}
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "    ")
	if err := encoder.Encode(m); err != nil {
		return nil, fmt.Errorf("encoding manifest: %w", err)
	}
	return b.Bytes(), nil
}

func run(version, checksumsPath, outPath string) error {
	checksums, err := os.ReadFile(checksumsPath)
	if err != nil {
		return fmt.Errorf("reading checksums: %w", err)
	}
	data, err := manifest(version, checksums)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(outPath), ".trace-scoop-*")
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
	checksums := flag.String("checksums", "", "published checksums.txt of the release")
	out := flag.String("out", "", "manifest output path")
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
