package release

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Limits keep manifest parsing bounded. The manifest is fetched over the
// network and its text is printed in terminals.
const (
	MaxManifestBytes    = 64 << 10
	MaxYanked           = 256
	MaxAdvisories       = 64
	MaxAffectedRanges   = 16
	maxComparators      = 4
	maxIDLength         = 64
	maxSummaryRunes     = 280
	maxURLLength        = 512
	maxRangeLength      = 128
	maxYankedEntryBytes = 160
)

var severities = map[string]bool{"low": true, "medium": true, "high": true, "critical": true}

// Manifest is the update-relevant part of the hosted stack.json.
type Manifest struct {
	Latest       Version
	ReleaseEpoch int
	Yanked       []Version
	Advisories   []Advisory
	// Ignored counts yanked and advisory entries that were malformed and
	// therefore skipped.
	Ignored int
}

// Advisory is a security or correctness notice for a set of versions.
type Advisory struct {
	ID       string   `json:"id"`
	Severity string   `json:"severity"`
	Summary  string   `json:"summary"`
	URL      string   `json:"url,omitempty"`
	Affected []string `json:"affected"`
	ranges   [][]comparator
}

type comparator struct {
	op      string
	version Version
}

type wireManifest struct {
	Version      string            `json:"version"`
	ReleaseEpoch json.RawMessage   `json:"release_epoch"`
	Yanked       []json.RawMessage `json:"yanked"`
	Advisories   []json.RawMessage `json:"advisories"`
}

// ReadManifest reads at most MaxManifestBytes and parses them.
func ReadManifest(r io.Reader) (Manifest, error) {
	b, err := io.ReadAll(io.LimitReader(r, MaxManifestBytes+1))
	if err != nil {
		return Manifest{}, err
	}
	if len(b) > MaxManifestBytes {
		return Manifest{}, fmt.Errorf("stack manifest exceeds %d bytes", MaxManifestBytes)
	}
	return ParseManifest(b)
}

// ParseManifest validates stack.json. A missing release_epoch means epoch 0.
// The version and release_epoch must be valid; malformed yanked or advisory
// entries are skipped and counted in Ignored, so a schema extension cannot
// stop update checks.
func ParseManifest(b []byte) (Manifest, error) {
	if len(b) > MaxManifestBytes {
		return Manifest{}, fmt.Errorf("stack manifest exceeds %d bytes", MaxManifestBytes)
	}
	var wire wireManifest
	decoder := json.NewDecoder(bytes.NewReader(b))
	if err := decoder.Decode(&wire); err != nil {
		return Manifest{}, fmt.Errorf("invalid stack manifest: %w", err)
	}
	if decoder.More() {
		return Manifest{}, errors.New("invalid stack manifest: trailing data")
	}
	m := Manifest{}
	if wire.ReleaseEpoch != nil {
		// A bare JSON integer only: no string, fraction or exponent.
		epoch, ok := parseEpoch(string(wire.ReleaseEpoch))
		if !ok {
			return Manifest{}, errors.New("invalid stack manifest release_epoch")
		}
		m.ReleaseEpoch = epoch
	}
	latest, ok := ParseSemver(wire.Version, m.ReleaseEpoch)
	if !ok {
		return Manifest{}, errors.New("invalid hosted stack version")
	}
	m.Latest = latest
	if len(wire.Yanked) > MaxYanked {
		return Manifest{}, fmt.Errorf("stack manifest lists more than %d yanked versions", MaxYanked)
	}
	if len(wire.Advisories) > MaxAdvisories {
		return Manifest{}, fmt.Errorf("stack manifest lists more than %d advisories", MaxAdvisories)
	}
	for _, raw := range wire.Yanked {
		var s string
		if len(raw) > maxYankedEntryBytes || json.Unmarshal(raw, &s) != nil {
			m.Ignored++
			continue
		}
		v, ok := ParseRef(s, m.ReleaseEpoch)
		if !ok {
			m.Ignored++
			continue
		}
		m.Yanked = append(m.Yanked, v)
	}
	for _, raw := range wire.Advisories {
		a, ok := parseAdvisory(raw, m.ReleaseEpoch)
		if !ok {
			m.Ignored++
			continue
		}
		m.Advisories = append(m.Advisories, a)
	}
	return m, nil
}

// Encode writes the manifest in stack.json form with explicit epochs, so it
// can be cached and parsed again with ParseManifest.
func (m Manifest) Encode() ([]byte, error) {
	yanked := make([]string, 0, len(m.Yanked))
	for _, v := range m.Yanked {
		yanked = append(yanked, v.Ref())
	}
	advisories := make([]Advisory, 0, len(m.Advisories))
	for _, a := range m.Advisories {
		out := a
		out.Affected = nil
		for _, r := range a.ranges {
			var parts []string
			for _, c := range r {
				parts = append(parts, c.op+c.version.Ref())
			}
			out.Affected = append(out.Affected, strings.Join(parts, " "))
		}
		advisories = append(advisories, out)
	}
	return json.Marshal(map[string]any{
		"version":       m.Latest.String(),
		"release_epoch": m.ReleaseEpoch,
		"yanked":        yanked,
		"advisories":    advisories,
	})
}

// IsYanked reports whether v is listed as yanked.
func (m Manifest) IsYanked(v Version) bool {
	for _, y := range m.Yanked {
		if Compare(y, v) == 0 {
			return true
		}
	}
	return false
}

// AdvisoriesFor returns the advisories whose affected ranges include v.
func (m Manifest) AdvisoriesFor(v Version) []Advisory {
	var out []Advisory
	for _, a := range m.Advisories {
		if a.Affects(v) {
			out = append(out, a)
		}
	}
	return out
}

// Affects reports whether any affected range includes v.
func (a Advisory) Affects(v Version) bool {
	for _, r := range a.ranges {
		match := true
		for _, c := range r {
			if !c.matches(v) {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func (c comparator) matches(v Version) bool {
	n := Compare(v, c.version)
	switch c.op {
	case ">=":
		return n >= 0
	case ">":
		return n > 0
	case "<=":
		return n <= 0
	case "<":
		return n < 0
	}
	return n == 0
}

func parseAdvisory(raw json.RawMessage, epoch int) (Advisory, bool) {
	var a Advisory
	if json.Unmarshal(raw, &a) != nil {
		return Advisory{}, false
	}
	if !validID(a.ID) || !severities[a.Severity] || !printable(a.Summary, maxSummaryRunes) || a.Summary == "" {
		return Advisory{}, false
	}
	if a.URL != "" && !validHTTPSURL(a.URL) {
		return Advisory{}, false
	}
	if len(a.Affected) == 0 || len(a.Affected) > MaxAffectedRanges {
		return Advisory{}, false
	}
	for _, text := range a.Affected {
		r, ok := parseRange(text, epoch)
		if !ok {
			return Advisory{}, false
		}
		a.ranges = append(a.ranges, r)
	}
	return a, true
}

// parseRange reads space-separated comparators that must all hold, such as
// ">=0.0.1 <0.0.3" or "0:1.0.0". A comparator without an operator means "=".
func parseRange(text string, epoch int) ([]comparator, bool) {
	if len(text) > maxRangeLength {
		return nil, false
	}
	fields := strings.Fields(text)
	if len(fields) == 0 || len(fields) > maxComparators {
		return nil, false
	}
	var out []comparator
	for _, field := range fields {
		op := "="
		for _, candidate := range []string{">=", "<=", ">", "<", "="} {
			if strings.HasPrefix(field, candidate) {
				op, field = candidate, strings.TrimPrefix(field, candidate)
				break
			}
		}
		v, ok := ParseRef(field, epoch)
		if !ok {
			return nil, false
		}
		out = append(out, comparator{op: op, version: v})
	}
	return out, true
}

func validID(id string) bool {
	if id == "" || len(id) > maxIDLength {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		alnum := c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		if !alnum && (i == 0 || !strings.ContainsRune("._:-", rune(c))) {
			return false
		}
	}
	return true
}

// printable rejects control and format characters, which could rewrite a
// terminal line, and bounds the length.
func printable(s string, maxRunes int) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxRunes {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return false
		}
	}
	return true
}

func validHTTPSURL(raw string) bool {
	if len(raw) > maxURLLength || !printable(raw, maxURLLength) || strings.ContainsAny(raw, " \\") {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil
}
