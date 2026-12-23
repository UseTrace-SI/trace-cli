package plugins

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func testManager(t *testing.T) (Manager, ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("managed plugins are not supported on Windows")
	}
	temporary, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(temporary, "state with spaces")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	manager := Manager{Root: filepath.Join(parent, "plugins")}
	if _, err := manager.Trust("publisher", public, false); err != nil {
		t.Fatal(err)
	}
	return manager, public, private
}
func signedBundle(t *testing.T, key ed25519.PrivateKey, publisher, version, body string) string {
	t.Helper()
	path := t.TempDir()
	manifest := Manifest{Format: 1, Name: "example", Publisher: publisher, Version: version, OS: runtime.GOOS, Arch: runtime.GOARCH, SHA256: digest([]byte(body)), Bytes: len(body)}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"manifest.json": raw, "manifest.sig": []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(key, raw))), "plugin": []byte(body)} {
		if err := os.WriteFile(filepath.Join(path, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}
func TestSignedOfflineInstallUpdatesDowngradesAndPrunesOnlyOwnedReleases(t *testing.T) {
	manager, _, key := testManager(t)
	one := signedBundle(t, key, "publisher", "1.0.0", "#!/bin/sh\nprintf '%s\\n' \"$@\"\n")
	receipt, err := manager.Install(one, false)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Manifest.Version != "1.0.0" {
		t.Fatal(receipt)
	}
	executable, err := manager.Executable("example")
	if err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command(executable, "literal $(no-command)", "--argument").CombinedOutput()
	if err != nil || string(output) != "literal $(no-command)\n--argument\n" {
		t.Fatalf("literal plugin arguments failed: %s %v", output, err)
	}
	two := signedBundle(t, key, "publisher", "2.0.0", "#!/bin/sh\necho two\n")
	if _, err := manager.Install(two, false); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Install(one, false); err == nil {
		t.Fatal("silent downgrade accepted")
	}
	if _, err := manager.Install(one, true); err != nil {
		t.Fatal(err)
	}
	altered := signedBundle(t, key, "publisher", "1.0.0", "#!/bin/sh\necho mutable\n")
	if _, err := manager.Install(altered, true); err == nil {
		t.Fatal("same version changed signed bytes")
	}
	three := signedBundle(t, key, "publisher", "3.0.0", "#!/bin/sh\necho three\n")
	if _, err := manager.Install(three, false); err != nil {
		t.Fatal(err)
	}
	count, err := manager.Prune("example")
	if err != nil || count != 1 {
		t.Fatalf("active/previous retention: %d %v", count, err)
	}
	items, err := manager.List()
	if err != nil || len(items) != 1 || !items[0].Verified || items[0].Receipt.Manifest.Version != "3.0.0" {
		t.Fatalf("verification list: %+v %v", items, err)
	}
	if err := manager.Remove("example"); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Executable("example"); err == nil {
		t.Fatal("deactivated plugin ran")
	}
	if count, err := manager.Prune("example"); err != nil || count != 2 {
		t.Fatalf("inactive cleanup: %d %v", count, err)
	}
}
func TestReinstallingTheActiveVersionKeepsThePreviousRelease(t *testing.T) {
	for _, test := range []struct {
		name     string
		versions []string // installed in order; the last reinstalls the active version
		rotate   bool     // pin a replacement publisher key and re-sign before the last install
		retained []string // versions pruning must keep: the active and the previous one
	}{
		{name: "only release", versions: []string{"1.0.0", "1.0.0"}, retained: []string{"1.0.0"}},
		{name: "after update", versions: []string{"1.0.0", "2.0.0", "2.0.0"}, retained: []string{"1.0.0", "2.0.0"}},
		{name: "after downgrade", versions: []string{"1.0.0", "2.0.0", "1.0.0", "1.0.0"}, retained: []string{"1.0.0", "2.0.0"}},
		{name: "after key rotation", versions: []string{"1.0.0", "2.0.0", "2.0.0"}, rotate: true, retained: []string{"1.0.0", "2.0.0"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			manager, _, key := testManager(t)
			for index, version := range test.versions {
				if test.rotate && index == len(test.versions)-1 {
					public, private, err := ed25519.GenerateKey(rand.Reader)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := manager.Trust("publisher", public, true); err != nil {
						t.Fatal(err)
					}
					key = private
				}
				if _, err := manager.Install(signedBundle(t, key, "publisher", version, "#!/bin/sh\necho "+version+"\n"), true); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := manager.Prune("example"); err != nil {
				t.Fatal(err)
			}
			entries, err := os.ReadDir(filepath.Join(manager.Root, "releases", "example"))
			if err != nil {
				t.Fatal(err)
			}
			retained := []string{}
			for _, entry := range entries {
				version, _, _ := strings.Cut(entry.Name(), "-")
				retained = append(retained, version)
			}
			if !slices.Equal(retained, test.retained) {
				t.Fatalf("prune retained %v, want the active and previous versions %v", retained, test.retained)
			}
		})
	}
}
func TestRetainedVersionsCannotBeRepublishedWithDifferentBytes(t *testing.T) {
	original := func(version string) string { return "#!/bin/sh\necho " + version + "\n" }
	for _, test := range []struct {
		name     string
		setup    []string // versions installed with their original bytes, or remove, prune, rotate
		version  string   // version installed last
		differs  string   // "executable" or "manifest" bytes differ from the original; "" is identical
		accepted bool
	}{
		{name: "different executable after removal", setup: []string{"1.0.0", "remove"}, version: "1.0.0", differs: "executable"},
		{name: "different executable on downgrade", setup: []string{"1.0.0", "2.0.0"}, version: "1.0.0", differs: "executable"},
		{name: "different executable on update", setup: []string{"1.0.0", "2.0.0", "1.0.0"}, version: "2.0.0", differs: "executable"},
		{name: "different manifest under a replacement key", setup: []string{"1.0.0", "2.0.0", "rotate"}, version: "1.0.0", differs: "manifest"},
		{name: "identical bytes after removal", setup: []string{"1.0.0", "remove"}, version: "1.0.0", accepted: true},
		{name: "identical bytes under a replacement key", setup: []string{"1.0.0", "2.0.0", "rotate"}, version: "1.0.0", accepted: true},
		{name: "different executable after pruning", setup: []string{"1.0.0", "remove", "prune"}, version: "1.0.0", differs: "executable", accepted: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			manager, _, key := testManager(t)
			for _, operation := range test.setup {
				var err error
				switch operation {
				case "remove":
					err = manager.Remove("example")
				case "prune":
					_, err = manager.Prune("example")
				case "rotate":
					var public ed25519.PublicKey
					if public, key, err = ed25519.GenerateKey(rand.Reader); err == nil {
						_, err = manager.Trust("publisher", public, true)
					}
				default:
					_, err = manager.Install(signedBundle(t, key, "publisher", operation, original(operation)), true)
				}
				if err != nil {
					t.Fatal(operation, err)
				}
			}
			body := original(test.version)
			if test.differs == "executable" {
				body += "echo changed\n"
			}
			bundle := signedBundle(t, key, "publisher", test.version, body)
			if test.differs == "manifest" {
				raw, err := os.ReadFile(filepath.Join(bundle, "manifest.json"))
				if err != nil {
					t.Fatal(err)
				}
				raw = append(raw, '\n') // same fields and executable, different signed bytes
				for name, data := range map[string][]byte{"manifest.json": raw, "manifest.sig": []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(key, raw)))} {
					if err := os.WriteFile(filepath.Join(bundle, name), data, 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			_, err := manager.Install(bundle, true)
			if test.accepted && err != nil {
				t.Fatal(err)
			}
			if !test.accepted && (err == nil || !strings.Contains(err.Error(), "different signed bytes")) {
				t.Fatalf("version %s republished with different %s bytes: %v", test.version, test.differs, err)
			}
		})
	}
}
func TestTamperingWrongPublishersAndKeyRevocationFailClosed(t *testing.T) {
	manager, _, key := testManager(t)
	bundle := signedBundle(t, key, "publisher", "1.0.0", "#!/bin/sh\necho verified\n")
	if _, err := manager.Install(bundle, false); err != nil {
		t.Fatal(err)
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	wrong := signedBundle(t, private, "publisher", "2.0.0", "not executed")
	if _, err := manager.Install(wrong, false); err == nil {
		t.Fatal("untrusted signature installed")
	}
	if _, err := manager.Trust("other", public, false); err != nil {
		t.Fatal(err)
	}
	other := signedBundle(t, private, "other", "2.0.0", "not executed")
	if _, err := manager.Install(other, false); err == nil {
		t.Fatal("publisher changed during update")
	}
	if _, err := manager.Trust("publisher", public, false); err == nil {
		t.Fatal("key replaced without explicit revocation")
	}
	if _, err := manager.Trust("publisher", public, true); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Executable("example"); err == nil {
		t.Fatal("old publisher key remained valid")
	}
	rotated := signedBundle(t, private, "publisher", "1.0.0", "#!/bin/sh\necho verified\n")
	if _, err := manager.Install(rotated, false); err != nil {
		t.Fatal("could not reinstall identical bytes under newly pinned key:", err)
	}
	path, err := manager.Executable("example")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("tampered"), 0500); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Executable("example"); err == nil {
		t.Fatal("changed installed binary ran")
	}
	if err := manager.Untrust("publisher"); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Executable("example"); err == nil {
		t.Fatal("untrusted plugin ran")
	}
}
func TestManifestAmbiguitySymlinksAndUnexpectedFilesAreRejected(t *testing.T) {
	manager, _, key := testManager(t)
	bundle := signedBundle(t, key, "publisher", "1.0.0", "plugin bytes")
	raw, err := os.ReadFile(filepath.Join(bundle, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	duplicate := []byte(strings.Replace(string(raw), `"format":1`, `"format":1,"format":1`, 1))
	if _, err := parseManifest(duplicate); err == nil {
		t.Fatal("duplicate manifest keys accepted")
	}
	if err := os.Rename(filepath.Join(bundle, "plugin"), filepath.Join(bundle, "actual")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("actual", filepath.Join(bundle, "plugin")); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Install(bundle, false); err == nil {
		t.Fatal("bundle symlink accepted")
	}
	valid := signedBundle(t, key, "publisher", "1.0.0", "one")
	if _, err := manager.Install(valid, false); err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"2.0.0", "3.0.0"} {
		if _, err := manager.Install(signedBundle(t, key, "publisher", version, version), false); err != nil {
			t.Fatal(err)
		}
	}
	first, err := parseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	first.SHA256 = digest([]byte("one"))
	first.Bytes = 3
	trustedKey, err := manager.readKey("publisher")
	if err != nil {
		t.Fatal(err)
	}
	unexpected := filepath.Join(releasePath(manager.Root, Receipt{Manifest: first, PublisherFingerprint: digest(trustedKey)}), "user-file")
	if err := os.WriteFile(unexpected, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Prune("example"); err == nil {
		t.Fatal("pruned unexpected content")
	}
	if data, err := os.ReadFile(unexpected); err != nil || string(data) != "preserve" {
		t.Fatal("unrelated file was removed")
	}
}
func TestManifestCaseVariantDuplicateFieldsAreRejected(t *testing.T) {
	_, _, key := testManager(t)
	raw, err := os.ReadFile(filepath.Join(signedBundle(t, key, "publisher", "1.0.0", "plugin bytes"), "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	// encoding/json matches field names case-insensitively, so each variant
	// below would silently replace the signed version or format.
	for _, test := range []struct {
		name, old, new string
		accepted       bool
	}{
		{name: "capitalized after", old: `"version":"1.0.0"`, new: `"version":"1.0.0","Version":"9.9.9"`},
		{name: "capitalized before", old: `"version":"1.0.0"`, new: `"Version":"9.9.9","version":"1.0.0"`},
		{name: "upper case", old: `"format":1`, new: `"format":1,"FORMAT":1`},
		{name: "escaped", old: `"version":"1.0.0"`, new: `"version":"1.0.0","Version":"9.9.9"`},
		{name: "unicode folding", old: `"version":"1.0.0"`, new: `"version":"1.0.0","verſion":"9.9.9"`},
		{name: "single case variant", old: `"version":"1.0.0"`, new: `"Version":"1.0.0"`, accepted: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			manifest, err := parseManifest([]byte(strings.Replace(string(raw), test.old, test.new, 1)))
			if test.accepted && (err != nil || manifest.Version != "1.0.0") {
				t.Fatalf("case variant field rejected: %+v %v", manifest, err)
			}
			if !test.accepted && err == nil {
				t.Fatalf("case variant duplicate field accepted; decoded version %q", manifest.Version)
			}
		})
	}
}
func TestTrustInputAcceptsPublicPEMAndRejectsPrivateKeyMaterial(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	key, err := DecodePublicKey(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	if err != nil || !public.Equal(key) {
		t.Fatal("public key not decoded")
	}
	secret, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodePublicKey(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: secret})); err == nil {
		t.Fatal("private key material accepted")
	}
}
