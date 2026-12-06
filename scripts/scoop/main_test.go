package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// releaseChecksums mimics a published checksums.txt: every archive of the
// release, including the macOS and Linux ones the manifest must ignore.
func releaseChecksums(version string) string {
	var checksums strings.Builder
	for _, name := range []string{"darwin_amd64.tar.gz", "darwin_arm64.tar.gz", "linux_amd64.tar.gz", "linux_arm64.tar.gz", "windows_amd64.zip", "windows_arm64.zip"} {
		fmt.Fprintf(&checksums, "%064x  trace_%s_%s\n", checksums.Len()+1, version, name)
	}
	return checksums.String()
}

func checksumOf(t *testing.T, checksums, archive string) string {
	t.Helper()
	for _, line := range strings.Split(checksums, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == archive {
			return fields[0]
		}
	}
	t.Fatalf("fixture has no %s", archive)
	return ""
}

func TestManifest(t *testing.T) {
	checksums := releaseChecksums("0.0.1")
	got, err := manifest("0.0.1", []byte(checksums))
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Version      string
		Description  string
		Homepage     string
		License      string
		Architecture map[string]struct{ URL, Hash string }
		Bin          []any
	}
	if err := json.Unmarshal(got, &decoded); err != nil {
		t.Fatalf("manifest is not JSON: %v\n%s", err, got)
	}
	if decoded.Version != "0.0.1" || decoded.Homepage != "https://usetrace.si" || decoded.License != "Apache-2.0" || decoded.Description == "" {
		t.Fatalf("unexpected metadata: %+v", decoded)
	}
	if len(decoded.Architecture) != 2 {
		t.Fatalf("want exactly 64bit and arm64, got %v", decoded.Architecture)
	}
	for scoop, goArch := range map[string]string{"64bit": "amd64", "arm64": "arm64"} {
		archive := "trace_0.0.1_windows_" + goArch + ".zip"
		target := decoded.Architecture[scoop]
		if target.URL != "https://usetrace.si/downloads/v0.0.1/"+archive {
			t.Fatalf("%s url = %q", scoop, target.URL)
		}
		if target.Hash != checksumOf(t, checksums, archive) {
			t.Fatalf("%s hash = %q, want the checksum of %s", scoop, target.Hash, archive)
		}
	}
	wantBin := []any{"trace.exe", []any{"trace.exe", "trc"}, "trace-brain.exe", "trace-graph.exe"}
	if !reflect.DeepEqual(decoded.Bin, wantBin) {
		t.Fatalf("bin = %v, want %v", decoded.Bin, wantBin)
	}
	if strings.Contains(string(got), "github.com/UseTrace-SI/trace-cli/releases") {
		t.Fatal("manifest points to legacy standalone archives")
	}
	if strings.Contains(string(got), "tar.gz") || strings.Contains(string(got), "darwin") || strings.Contains(string(got), "linux") {
		t.Fatalf("manifest mentions archives of other systems:\n%s", got)
	}
	if !strings.HasSuffix(string(got), "}\n") || !strings.Contains(string(got), "\n    \"version\": \"0.0.1\",\n") {
		t.Fatalf("manifest is not indented with four spaces and ended by a newline:\n%s", got)
	}
	again, err := manifest("0.0.1", []byte(checksums))
	if err != nil || string(again) != string(got) {
		t.Fatal("manifest generation is not deterministic")
	}
}

// The fields the generator fills must satisfy the patterns of Scoop's
// manifest schema (schema.json in ScoopInstaller/Scoop).
func TestManifestSatisfiesScoopSchemaPatterns(t *testing.T) {
	versionPattern := regexp.MustCompile(`^[\w.\-+_]+$`)
	hashPattern := regexp.MustCompile(`^[a-fA-F0-9]{64}$`)
	for _, version := range []string{"0.0.1", "1.2.3-rc.1", "10.20.30"} {
		got, err := manifest(version, []byte(releaseChecksums(version)))
		if err != nil {
			t.Fatal(err)
		}
		var decoded map[string]json.RawMessage
		if err := json.Unmarshal(got, &decoded); err != nil {
			t.Fatal(err)
		}
		for _, required := range []string{"version", "homepage", "license"} {
			if _, ok := decoded[required]; !ok {
				t.Fatalf("manifest lacks the required %s", required)
			}
		}
		for key := range decoded {
			switch key {
			case "version", "description", "homepage", "license", "architecture", "bin":
			default:
				t.Fatalf("unexpected manifest property %q", key)
			}
		}
		var typed scoopManifest
		if err := json.Unmarshal(got, &typed); err != nil {
			t.Fatal(err)
		}
		if !versionPattern.MatchString(typed.Version) {
			t.Fatalf("version %q does not match the schema", typed.Version)
		}
		for name, target := range typed.Architecture {
			if name != "64bit" && name != "arm64" {
				t.Fatalf("architecture %q is not a Scoop architecture", name)
			}
			if !hashPattern.MatchString(target.Hash) || !strings.HasPrefix(target.URL, "https://") {
				t.Fatalf("invalid %s download: %+v", name, target)
			}
		}
	}
}

func TestManifestNormalizesChecksumLines(t *testing.T) {
	upper := strings.Repeat("AB", 32)
	lower := strings.Repeat("cd", 32)
	checksums := "# comment\n\nnot-a-checksum  trace_0.0.1_windows_amd64.zip\n" +
		strings.Repeat("f", 63) + "  trace_0.0.1_windows_amd64.zip\n" +
		upper + " *trace_0.0.1_windows_amd64.zip\n" +
		lower + "\ttrace_0.0.1_windows_arm64.zip\r\n" +
		strings.Repeat("e", 64) + "  trace_0.0.1_windows_arm64.zip extra\n"
	got, err := manifest("0.0.1", []byte(checksums))
	if err != nil {
		t.Fatal(err)
	}
	var decoded scoopManifest
	if err := json.Unmarshal(got, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Architecture["64bit"].Hash != strings.ToLower(upper) {
		t.Fatalf("64bit hash = %q, want the lower-case binary-mode checksum", decoded.Architecture["64bit"].Hash)
	}
	if decoded.Architecture["arm64"].Hash != lower {
		t.Fatalf("arm64 hash = %q", decoded.Architecture["arm64"].Hash)
	}
}

func TestManifestRejectsDuplicateChecksums(t *testing.T) {
	line := strings.Repeat("a", 64) + "  trace_0.0.1_windows_amd64.zip\n"
	other := strings.Repeat("b", 64) + "  trace_0.0.1_windows_arm64.zip\n"
	for _, checksums := range []string{line + line + other, line + other + strings.Repeat("c", 64) + " *trace_0.0.1_windows_arm64.zip\n"} {
		if _, err := manifest("0.0.1", []byte(checksums)); err == nil || !strings.Contains(err.Error(), "duplicate checksum") {
			t.Fatalf("duplicate checksum accepted: %v", err)
		}
	}
}

func TestManifestRejectsMissingArchiveAndBadVersion(t *testing.T) {
	amd64 := strings.Repeat("a", 64) + "  trace_0.0.1_windows_amd64.zip\n"
	arm64 := strings.Repeat("b", 64) + "  trace_0.0.1_windows_arm64.zip\n"
	unix := strings.Repeat("c", 64) + "  trace_0.0.1_linux_amd64.tar.gz\n"
	for _, tc := range []struct{ version, checksums, want string }{
		{"0.0.1", "", "missing checksum for trace_0.0.1_windows_amd64.zip"},
		{"0.0.1", unix, "missing checksum for trace_0.0.1_windows_amd64.zip"},
		{"0.0.1", amd64, "missing checksum for trace_0.0.1_windows_arm64.zip"},
		{"0.0.1", arm64, "missing checksum for trace_0.0.1_windows_amd64.zip"},
		{"0.0.2", amd64 + arm64, "missing checksum for trace_0.0.2_windows_amd64.zip"},
		{"0.0.1", strings.Repeat("g", 64) + "  trace_0.0.1_windows_amd64.zip\n" + arm64, "missing checksum for trace_0.0.1_windows_amd64.zip"},
		{"", amd64 + arm64, "invalid release version"},
		{"v0.0.1", amd64 + arm64, "invalid release version"},
		{"0.0", amd64 + arm64, "invalid release version"},
		{"0.0.1.2", amd64 + arm64, "invalid release version"},
		{"0.0.1+build", amd64 + arm64, "invalid release version"},
		{"0.0.1-", amd64 + arm64, "invalid release version"},
		{"0.0.1\n", amd64 + arm64, "invalid release version"},
		{"0.0.1 ", amd64 + arm64, "invalid release version"},
		{"../0.0.1", amd64 + arm64, "invalid release version"},
		{"0.0.1/../x", amd64 + arm64, "invalid release version"},
		{"0.0.1\", \"post_install\": \"calc", amd64 + arm64, "invalid release version"},
	} {
		got, err := manifest(tc.version, []byte(tc.checksums))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("manifest(%q) = %q, %v; want error containing %q", tc.version, got, err, tc.want)
		}
	}
}

func TestRunWritesManifestAndReportsErrors(t *testing.T) {
	dir := t.TempDir()
	checksums := filepath.Join(dir, "checksums.txt")
	if err := os.WriteFile(checksums, []byte(releaseChecksums("0.0.1")), 0600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "bucket", "trace.json")
	if err := run("0.0.1", checksums, out); err != nil {
		t.Fatal(err)
	}
	want, err := manifest("0.0.1", []byte(releaseChecksums("0.0.1")))
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out)
	if err != nil || string(got) != string(want) {
		t.Fatalf("written manifest differs: %v\n%s", err, got)
	}
	// A failed run must leave the previous manifest and no temporary file.
	if err := run("0.0.2", checksums, out); err == nil {
		t.Fatal("a release without Windows archives was accepted")
	}
	if err := run("0.0.1", filepath.Join(dir, "missing.txt"), out); err == nil || !strings.Contains(err.Error(), "reading checksums") {
		t.Fatalf("missing checksums file: %v", err)
	}
	after, err := os.ReadFile(out)
	if err != nil || string(after) != string(want) {
		t.Fatal("a failed run changed the existing manifest")
	}
	entries, err := os.ReadDir(filepath.Dir(out))
	if err != nil || len(entries) != 1 {
		t.Fatalf("temporary files left behind: %v %v", entries, err)
	}
}
