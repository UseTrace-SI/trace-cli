package notesig

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const note = `{"version":"0.1","id":"x","vcs":{"type":"git","revision":"abc"},"files":[{"path":"f.txt","conversations":[{"url":"trace://turn/t1","contributor":{"type":"ai","model_id":"anthropic/claude-opus-5-5"},"ranges":[{"start_line":2,"end_line":3}]}]}],"metadata":{"dev.usetrace":{"schema":"trace.notes/v1","turns":{"trace://turn/t1":{"agent":"claude-code","step":7}}}}}` + "\n"

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func trustOf(keys ...ed25519.PrivateKey) Trust {
	var t Trust
	for _, k := range keys {
		t.Add(k.Public().(ed25519.PublicKey))
	}
	return t
}

func TestSignAndVerify(t *testing.T) {
	author, attacker := newKey(t), newKey(t)
	signed, sig, err := Sign([]byte(note), author)
	if err != nil {
		t.Fatal(err)
	}
	if sig.KeyID != KeyID(author.Public().(ed25519.PublicKey)) || !bytes.HasSuffix(signed, []byte("\n")) || bytes.Count(signed, []byte("\n")) != 1 {
		t.Fatalf("signed note: %s %+v", signed, sig)
	}
	if r := Verify(signed, trustOf(author)); r.Status != Valid || r.KeyID != sig.KeyID {
		t.Fatalf("valid note: %+v", r)
	}
	if r := Verify(signed, trustOf(attacker)); r.Status != UnknownKey {
		t.Fatalf("untrusted key: %+v", r)
	}
	if r := Verify([]byte(note), trustOf(author)); r.Status != Unsigned {
		t.Fatalf("unsigned note: %+v", r)
	}

	// Formatting does not matter; content does.
	var v any
	if err := json.Unmarshal(signed, &v); err != nil {
		t.Fatal(err)
	}
	pretty, _ := json.MarshalIndent(v, "", "  ")
	if r := Verify(pretty, trustOf(author)); r.Status != Valid {
		t.Fatalf("a reformatted note failed: %+v", r)
	}
	for name, tampered := range map[string]string{
		"model":   strings.Replace(string(signed), "claude-opus-5-5", "gpt-5", 1),
		"range":   strings.Replace(string(signed), `"end_line":3`, `"end_line":30`, 1),
		"signer":  strings.Replace(string(signed), sig.PublicKey, base64.StdEncoding.EncodeToString(attacker.Public().(ed25519.PublicKey)), 1),
		"garbage": strings.Replace(string(signed), sig.Value, "AAAA", 1),
		"alg":     strings.Replace(string(signed), `"alg":"ed25519"`, `"alg":"none"`, 1),
	} {
		if r := Verify([]byte(tampered), trustOf(author, attacker)); r.Status != Invalid {
			t.Errorf("%s: tampered note verified: %+v", name, r)
		}
	}
	// Re-signing with another key yields that key, never the author's.
	resigned, _, err := Sign([]byte(strings.Replace(string(signed), "claude-opus-5-5", "gpt-5", 1)), attacker)
	if err != nil {
		t.Fatal(err)
	}
	if r := Verify(resigned, trustOf(author)); r.Status != UnknownKey || r.KeyID == sig.KeyID {
		t.Fatalf("a re-signed note: %+v", r)
	}
	for _, bad := range []string{"not json", "{}", `{"metadata":{}}`, note + "{}"} {
		if r := Verify([]byte(bad), trustOf(author)); r.Status != Invalid {
			t.Errorf("%q: %+v", bad, r)
		}
	}
}

func TestParseTrust(t *testing.T) {
	a, b := newKey(t), newKey(t)
	file := "# team keys\n\n" + TrustLine(a.Public().(ed25519.PublicKey)) + "\n" +
		"ed25519 " + base64.StdEncoding.EncodeToString(b.Public().(ed25519.PublicKey)) + "\n" +
		"rsa AAAA\nnot-a-key\ned25519 bm90IGEga2V5\n"
	trust, problems := ParseTrust([]byte(file))
	if !trust.Has(a.Public().(ed25519.PublicKey)) || !trust.Has(b.Public().(ed25519.PublicKey)) || len(problems) != 3 {
		t.Fatalf("trust: %v problems: %v", trust.Fingerprint(), problems)
	}
	if !strings.Contains(problems[2].Error(), "line 7") {
		t.Fatalf("problem lines: %v", problems)
	}
}

func TestSigningKeyFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TRACE_HOME", home)
	if _, ok, err := LoadKey(); ok || err != nil {
		t.Fatalf("a key existed before creation: %v %v", ok, err)
	}
	if _, err := os.Stat(filepath.Join(home, KeyFile)); !os.IsNotExist(err) {
		t.Fatal("LoadKey created a key")
	}
	first, err := LoadOrCreateKey()
	if err != nil {
		t.Fatal(err)
	}
	again, err := LoadOrCreateKey()
	if err != nil || !first.Equal(again) {
		t.Fatalf("the key changed: %v", err)
	}
	info, err := os.Stat(filepath.Join(home, KeyFile))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if info.Mode().Perm() != 0600 {
			t.Fatalf("key mode %04o", info.Mode().Perm())
		}
		if err := os.Chmod(filepath.Join(home, KeyFile), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadOrCreateKey(); err == nil {
			t.Fatal("a readable key was used")
		}
		if err := os.Chmod(filepath.Join(home, KeyFile), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, KeyFile), []byte("damaged\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateKey(); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Fatalf("a damaged key: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, KeyFile)); string(b) != "damaged\n" {
		t.Fatal("a damaged key was replaced")
	}
}

func TestSigningKeyFromEnvironment(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TRACE_HOME", home)
	seed := strings.Repeat("ab", ed25519.SeedSize)
	t.Setenv(KeyEnv, seed+"\n")
	key, ok, err := LoadKey()
	if err != nil || !ok {
		t.Fatalf("LoadKey: %v %v", ok, err)
	}
	created, err := LoadOrCreateKey()
	if err != nil || !created.Equal(key) {
		t.Fatalf("LoadOrCreateKey: %v", err)
	}
	raw, _ := hex.DecodeString(seed)
	if !key.Equal(ed25519.NewKeyFromSeed(raw)) {
		t.Fatal("the key does not come from the seed")
	}
	if _, err := os.Stat(filepath.Join(home, KeyFile)); !os.IsNotExist(err) {
		t.Fatal("a key file was written")
	}
	for _, bad := range []string{"", "zz", seed[:10]} {
		t.Setenv(KeyEnv, bad)
		if _, _, err := LoadKey(); err == nil || strings.Contains(err.Error(), seed) {
			t.Fatalf("%q: %v", bad, err)
		}
		if _, err := LoadOrCreateKey(); err == nil {
			t.Fatalf("%q: a bad seed was accepted", bad)
		}
	}
}

func TestCommittedTrust(t *testing.T) {
	t.Setenv("TRACE_HOME", t.TempDir())
	for _, kv := range [][2]string{{"GIT_AUTHOR_NAME", "t"}, {"GIT_AUTHOR_EMAIL", "t@example.invalid"},
		{"GIT_COMMITTER_NAME", "t"}, {"GIT_COMMITTER_EMAIL", "t@example.invalid"}, {"GIT_CONFIG_GLOBAL", os.DevNull}} {
		t.Setenv(kv[0], kv[1])
	}
	root := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "-b", "main")
	run("commit", "-q", "--allow-empty", "-m", "empty")
	empty := run("rev-parse", "HEAD")
	listed, other := newKey(t), newKey(t)
	if err := os.WriteFile(filepath.Join(root, TrustFile), []byte(TrustLine(listed.Public().(ed25519.PublicKey))+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run("add", TrustFile)
	run("commit", "-q", "-m", "keys")
	keys := run("rev-parse", "HEAD")
	// The working tree lists another key; only the committed file counts.
	if err := os.WriteFile(filepath.Join(root, TrustFile), []byte(TrustLine(other.Public().(ed25519.PublicKey))+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	tr, problems := CommittedTrust(root, keys)
	if len(problems) != 0 || !tr.Has(listed.Public().(ed25519.PublicKey)) || tr.Has(other.Public().(ed25519.PublicKey)) {
		t.Fatalf("committed keys: %v", problems)
	}
	if tr, problems := CommittedTrust(root, empty); len(problems) != 0 || tr.Has(listed.Public().(ed25519.PublicKey)) {
		t.Fatalf("no trust file: %v", problems)
	}
	own, err := LoadOrCreateKey()
	if err != nil {
		t.Fatal(err)
	}
	// CommittedTrust is used by gates (--trust-rev) and must NOT implicitly
	// trust the local install's key when it is absent from rev's .trace-keys.
	if tr, _ := CommittedTrust(root, empty); tr.Has(own.Public().(ed25519.PublicKey)) {
		t.Fatal("CommittedTrust implicitly trusted local key absent from .trace-keys")
	}
	if tr, _ := CommittedTrust(root, keys); tr.Has(own.Public().(ed25519.PublicKey)) {
		t.Fatal("CommittedTrust implicitly trusted local key not listed at rev")
	}
	// RepositoryTrust (local inspection) still trusts this install's own key.
	if tr, _ := RepositoryTrust(root); !tr.Has(own.Public().(ed25519.PublicKey)) {
		t.Fatal("RepositoryTrust did not trust this install's own key")
	}
	if _, problems := CommittedTrust(root, strings.Repeat("0", 40)); len(problems) == 0 {
		t.Fatal("a missing commit reported no problem")
	}
	// TeamTrust reads the main branch, not the change that is checked out, and
	// includes the install's own key.
	run("checkout", "-q", "-b", "change")
	run("commit", "-q", "-a", "-m", "the change trusts itself")
	team, problems := TeamTrust(root)
	if len(problems) != 0 || !team.Has(listed.Public().(ed25519.PublicKey)) || !team.Has(own.Public().(ed25519.PublicKey)) || team.Has(other.Public().(ed25519.PublicKey)) {
		t.Errorf("team trust: %v", problems)
	}
	run("branch", "-f", "main", "change")
	if team, _ := TeamTrust(root); team.Has(listed.Public().(ed25519.PublicKey)) || !team.Has(other.Public().(ed25519.PublicKey)) {
		t.Error("team trust does not follow the main branch")
	}
}
