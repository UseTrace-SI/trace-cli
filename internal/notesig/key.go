package notesig

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/platform"
	"github.com/UseTrace-SI/trace-cli/internal/userstate"
)

// KeyFile holds this install's note signing key: the hex Ed25519 seed, mode
// 0600, in TRACE_HOME next to the redaction key.
const KeyFile = "notes-signing.key"

// KeyEnv, when set, holds a hex Ed25519 seed that replaces the key file. CI
// sets it from a secret so notes it writes carry a key the repository lists
// in its trust file, instead of a new key per run.
const KeyEnv = "TRACE_NOTES_SIGNING_KEY"

func envKey() (ed25519.PrivateKey, bool, error) {
	v, set := os.LookupEnv(KeyEnv)
	if !set {
		return nil, false, nil
	}
	seed, err := hex.DecodeString(strings.TrimSpace(v))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, false, fmt.Errorf("%s must be 64 hex digits (an Ed25519 seed)", KeyEnv)
	}
	return ed25519.NewKeyFromSeed(seed), true, nil
}

// A test binary without its own TRACE_HOME signs with a per-process key and
// never touches the real home directory.
var testKey struct {
	once sync.Once
	key  ed25519.PrivateKey
}

func isolatedTest() bool { return testing.Testing() && os.Getenv("TRACE_HOME") == "" }

func keyPath() (string, error) { return userstate.Path(KeyFile) }

// LoadKey returns this install's signing key, from KeyEnv when it is set.
// ok is false when there is none yet. It never creates or repairs a key.
func LoadKey() (ed25519.PrivateKey, bool, error) {
	if key, ok, err := envKey(); ok || err != nil {
		return key, ok, err
	}
	if isolatedTest() {
		return nil, false, nil
	}
	path, err := keyPath()
	if err != nil {
		return nil, false, err
	}
	key, err := readKey(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	return key, err == nil, err
}

// LoadOrCreateKey returns this install's signing key, creating it if it is
// missing. Concurrent first runs agree on one key: a new key is published
// with a hard link, which never replaces a key published first. A damaged
// key is an error and is never replaced, because a new key would change
// this install's identity.
func LoadOrCreateKey() (ed25519.PrivateKey, error) {
	if key, ok, err := envKey(); ok || err != nil {
		return key, err
	}
	if isolatedTest() {
		testKey.once.Do(func() { _, testKey.key, _ = ed25519.GenerateKey(rand.Reader) })
		return testKey.key, nil
	}
	path, err := keyPath()
	if err != nil {
		return nil, err
	}
	key, err := readKey(path)
	if !errors.Is(err, os.ErrNotExist) {
		return key, err
	}
	return publishKey(path)
}

func readKey(path string) (ed25519.PrivateKey, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("signing key %s is not a regular file", path)
	}
	if !platform.PrivateFile(info) {
		return nil, fmt.Errorf("signing key %s has mode %04o; want 0600", path, info.Mode().Perm())
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 256))
	if err != nil {
		return nil, err
	}
	seed, err := hex.DecodeString(strings.TrimSpace(string(data)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("signing key %s is damaged; move it aside to create a new key, which changes this install's key ID", path)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func publishKey(path string) (ed25519.PrivateKey, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("creating state directory: %w", err)
	}
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(dir, KeyFile+".*.tmp")
	if err != nil {
		return nil, fmt.Errorf("creating signing key: %w", err)
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return nil, fmt.Errorf("restricting signing key: %w", err)
	}
	if _, err := tmp.WriteString(hex.EncodeToString(seed) + "\n"); err != nil {
		tmp.Close()
		return nil, fmt.Errorf("writing signing key: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return nil, fmt.Errorf("syncing signing key: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, fmt.Errorf("closing signing key: %w", err)
	}
	if err := os.Link(name, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return readKey(path)
		}
		return nil, fmt.Errorf("publishing signing key: %w", err)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}
