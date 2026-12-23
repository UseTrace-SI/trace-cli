// Package notesig signs and verifies Trace notes with a per-install Ed25519
// key, and reads the keys a repository trusts. See docs/notes-design.md.
package notesig

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
)

// Algorithm is the only signature algorithm Trace writes or accepts.
const Algorithm = "ed25519"

// TrustFile lists the public keys a repository trusts, one per line, at the
// repository root.
const TrustFile = ".trace-keys"

// maxTrustBytes bounds the trust file.
const maxTrustBytes = 256 << 10

// Status is the outcome of verifying one note.
type Status string

const (
	// Valid: the signature matches and the key is trusted.
	Valid Status = "valid"
	// UnknownKey: the signature matches a key nobody listed as trusted.
	UnknownKey Status = "unknown-key"
	// Unsigned: the note carries no signature.
	Unsigned Status = "unsigned"
	// Invalid: the signature does not match the note, or is malformed.
	Invalid Status = "invalid"
)

// Signature is stored in metadata["dev.usetrace"].signature.
type Signature struct {
	Algorithm string `json:"alg"`
	KeyID     string `json:"key_id"`
	PublicKey string `json:"public_key"`
	Value     string `json:"value"`
}

// KeyID names a public key: "ed25519:" and the first 16 hex digits of the
// key's SHA-256.
func KeyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return Algorithm + ":" + hex.EncodeToString(sum[:8])
}

// TrustLine is the line that lists pub in a TrustFile.
func TrustLine(pub ed25519.PublicKey) string {
	return Algorithm + " " + base64.StdEncoding.EncodeToString(pub) + " " + KeyID(pub)
}

// decode reads one JSON object, keeping numbers as written.
func decode(note []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(note))
	dec.UseNumber()
	var rec map[string]any
	if err := dec.Decode(&rec); err != nil {
		return nil, fmt.Errorf("parsing note: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("note has data after the record")
	}
	if rec == nil {
		return nil, errors.New("note is not a JSON object")
	}
	if err := uniqueNames(json.NewDecoder(bytes.NewReader(note))); err != nil {
		return nil, err
	}
	return rec, nil
}

// uniqueNames rejects an object that has a name twice. The signature covers
// the last of the two, while another reader can merge them or take the first,
// and would then trust what was never signed.
func uniqueNames(dec *json.Decoder) error {
	token, err := dec.Token()
	if err != nil {
		return fmt.Errorf("parsing note: %w", err)
	}
	switch token {
	case json.Delim('{'):
		seen := map[string]bool{}
		for dec.More() {
			name, err := dec.Token()
			if err != nil {
				return fmt.Errorf("parsing note: %w", err)
			}
			key := fmt.Sprint(name)
			if seen[key] {
				return fmt.Errorf("note has the name %q twice", name)
			}
			seen[key] = true
			if err := uniqueNames(dec); err != nil {
				return err
			}
		}
	case json.Delim('['):
		for dec.More() {
			if err := uniqueNames(dec); err != nil {
				return err
			}
		}
	default:
		return nil
	}
	_, err = dec.Token() // the end of the object or list
	return err
}

// canonical encodes v with object keys sorted, no insignificant whitespace,
// numbers as written and no HTML escaping.
func canonical(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

func traceMetadata(rec map[string]any) (map[string]any, error) {
	md, _ := rec["metadata"].(map[string]any)
	meta, _ := md["dev.usetrace"].(map[string]any)
	if meta == nil {
		return nil, errors.New(`note has no metadata["dev.usetrace"]`)
	}
	return meta, nil
}

// signedBytes is the message a signature covers: the canonical record
// without its signature, which is in holder, a part of the record.
func signedBytes(rec, holder map[string]any) ([]byte, any, error) {
	sig, had := holder["signature"]
	delete(holder, "signature")
	msg, err := canonical(rec)
	if had {
		holder["signature"] = sig
	}
	return msg, sig, err
}

// Sign returns note signed with key, as one line of canonical JSON, and the
// signature it added. A signature already in the note is replaced.
func Sign(note []byte, key ed25519.PrivateKey) ([]byte, Signature, error) {
	rec, err := decode(note)
	if err != nil {
		return nil, Signature{}, err
	}
	meta, err := traceMetadata(rec)
	if err != nil {
		return nil, Signature{}, err
	}
	return sign(rec, meta, key)
}

// SignRecord is Sign for a JSON object that is no note. The signature is the
// object's "signature" field.
func SignRecord(record []byte, key ed25519.PrivateKey) ([]byte, error) {
	rec, err := decode(record)
	if err != nil {
		return nil, err
	}
	out, _, err := sign(rec, rec, key)
	return out, err
}

func sign(rec, holder map[string]any, key ed25519.PrivateKey) ([]byte, Signature, error) {
	delete(holder, "signature")
	msg, _, err := signedBytes(rec, holder)
	if err != nil {
		return nil, Signature{}, err
	}
	pub := key.Public().(ed25519.PublicKey)
	sig := Signature{Algorithm: Algorithm, KeyID: KeyID(pub), PublicKey: base64.StdEncoding.EncodeToString(pub),
		Value: base64.StdEncoding.EncodeToString(ed25519.Sign(key, msg))}
	holder["signature"] = map[string]any{"alg": sig.Algorithm, "key_id": sig.KeyID, "public_key": sig.PublicKey, "value": sig.Value}
	out, err := canonical(rec)
	if err != nil {
		return nil, Signature{}, err
	}
	return append(out, '\n'), sig, nil
}

// Result is the outcome of Verify. KeyID is set when the note names a
// well-formed key.
type Result struct {
	Status Status `json:"status"`
	KeyID  string `json:"key_id,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Key made a signature that matches. It is nil otherwise.
	Key ed25519.PublicKey `json:"-"`
}

// Verify checks note's signature against the trusted keys.
func Verify(note []byte, trusted Trust) Result {
	rec, err := decode(note)
	if err != nil {
		return Result{Status: Invalid, Reason: err.Error()}
	}
	meta, err := traceMetadata(rec)
	if err != nil {
		return Result{Status: Invalid, Reason: err.Error()}
	}
	return verify(rec, meta, trusted)
}

// VerifyRecord checks an object that SignRecord signed.
func VerifyRecord(record []byte, trusted Trust) Result {
	rec, err := decode(record)
	if err != nil {
		return Result{Status: Invalid, Reason: err.Error()}
	}
	return verify(rec, rec, trusted)
}

func verify(rec, holder map[string]any, trusted Trust) Result {
	msg, raw, err := signedBytes(rec, holder)
	if err != nil {
		return Result{Status: Invalid, Reason: err.Error()}
	}
	if raw == nil {
		return Result{Status: Unsigned}
	}
	fields, _ := raw.(map[string]any)
	str := func(k string) string { s, _ := fields[k].(string); return s }
	if fields == nil || str("alg") != Algorithm {
		return Result{Status: Invalid, Reason: "unsupported signature algorithm"}
	}
	pub, err := base64.StdEncoding.DecodeString(str("public_key"))
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return Result{Status: Invalid, Reason: "malformed public key"}
	}
	id := KeyID(pub)
	if str("key_id") != id {
		return Result{Status: Invalid, KeyID: id, Reason: "key ID does not match the public key"}
	}
	value, err := base64.StdEncoding.DecodeString(str("value"))
	if err != nil || len(value) != ed25519.SignatureSize || !ed25519.Verify(pub, msg, value) {
		return Result{Status: Invalid, KeyID: id, Reason: "signature does not match the note"}
	}
	if !trusted.Has(pub) {
		return Result{Status: UnknownKey, KeyID: id, Key: pub}
	}
	return Result{Status: Valid, KeyID: id, Key: pub}
}

// Trust is a set of trusted public keys.
type Trust struct {
	keys map[string]bool
	// names holds what the list says about a key besides its ID.
	names map[string]string
}

// Has reports whether pub is trusted.
func (t Trust) Has(pub ed25519.PublicKey) bool { return t.keys[string(pub)] }

// Add trusts pub.
func (t *Trust) Add(pub ed25519.PublicKey) {
	if t.keys == nil {
		t.keys = map[string]bool{}
	}
	t.keys[string(pub)] = true
}

// Name is the comment that the list gives pub, such as its owner's name, or
// else its key ID.
func (t Trust) Name(pub ed25519.PublicKey) string {
	if name := t.names[string(pub)]; name != "" {
		return name
	}
	return KeyID(pub)
}

// Fingerprint changes whenever the set of trusted keys changes.
func (t Trust) Fingerprint() string {
	ids := make([]string, 0, len(t.keys))
	for k := range t.keys {
		ids = append(ids, KeyID(ed25519.PublicKey(k)))
	}
	sort.Strings(ids)
	return strings.Join(ids, ",")
}

// ParseTrust reads a trust file: lines "ed25519 BASE64-KEY [comment]";
// blank lines and lines starting with # are ignored. It returns the keys it
// could read and one error per line it could not.
func ParseTrust(data []byte) (Trust, []error) {
	var t Trust
	var problems []error
	sc := bufio.NewScanner(bytes.NewReader(data))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != Algorithm {
			problems = append(problems, fmt.Errorf("%s line %d: expected %q followed by a base64 public key", TrustFile, n, Algorithm))
			continue
		}
		pub, err := base64.StdEncoding.DecodeString(fields[1])
		if err != nil || len(pub) != ed25519.PublicKeySize {
			problems = append(problems, fmt.Errorf("%s line %d: malformed public key", TrustFile, n))
			continue
		}
		t.Add(pub)
		if name := strings.Join(fields[2:], " "); name != "" && name != KeyID(pub) {
			if t.names == nil {
				t.names = map[string]string{}
			}
			t.names[string(pub)] = strings.TrimSpace(strings.TrimPrefix(name, KeyID(pub)))
		}
	}
	if err := sc.Err(); err != nil {
		problems = append(problems, err)
	}
	return t, problems
}

// RepositoryTrust returns the keys root's TrustFile lists, plus this
// install's own key when it exists. A missing trust file is not an error.
func RepositoryTrust(root string) (Trust, []error) {
	var t Trust
	var problems []error
	f, err := os.Open(filepath.Join(root, TrustFile))
	if err == nil {
		data, readErr := io.ReadAll(io.LimitReader(f, maxTrustBytes+1))
		f.Close()
		switch {
		case readErr != nil:
			problems = append(problems, readErr)
		case len(data) > maxTrustBytes:
			problems = append(problems, fmt.Errorf("%s is larger than %d bytes", TrustFile, maxTrustBytes))
		default:
			t, problems = ParseTrust(data)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		problems = append(problems, err)
	}
	t.addOwnKey()
	return t, problems
}

// TeamTrust returns the keys whose word about a change counts: those that the
// trusted branch lists, as far as it was fetched, plus this install's own. A
// change that is checked out cannot add one, and a key that was taken off the
// list does not count on older branches either.
func TeamTrust(root string) (Trust, []error) {
	tip, err := gitx.TrustedTip(root)
	if err != nil { // there is no commit yet
		return RepositoryTrust(root)
	}
	t, problems := CommittedTrust(root, tip)
	t.addOwnKey()
	return t, problems
}

func (t *Trust) addOwnKey() {
	if key, ok, err := LoadKey(); err == nil && ok {
		t.Add(key.Public().(ed25519.PublicKey))
	}
}

// CommittedTrust returns only the keys TrustFile lists as committed at rev.
// A gate reads keys this way so that neither the change it checks nor the
// machine running the gate can trust a key absent from rev's TrustFile.
func CommittedTrust(root, rev string) (Trust, []error) {
	var t Trust
	var problems []error
	blob, ok, err := gitx.BlobAt(root, rev, TrustFile)
	switch {
	case err != nil:
		problems = append(problems, err)
	case ok:
		size, err := gitx.Output(root, "cat-file", "-s", blob)
		if err != nil {
			problems = append(problems, err)
			break
		}
		if n, err := strconv.Atoi(strings.TrimSpace(size)); err != nil || n > maxTrustBytes {
			problems = append(problems, fmt.Errorf("%s is larger than %d bytes", TrustFile, maxTrustBytes))
			break
		}
		data, err := gitx.Output(root, "cat-file", "blob", blob)
		if err != nil {
			problems = append(problems, err)
			break
		}
		t, problems = ParseTrust([]byte(data))
	}
	return t, problems
}
