// Package release orders Trace versions across release lines and reads the
// hosted stack manifest (stack.json) that announces the current release.
//
// Trace's version numbers were reset: the 0.0.1 line follows 1.1.0-solo.N and
// v1.0.0. A release epoch keeps upgrades monotonic. Versions are ordered by
// (epoch, semantic version), so every release of epoch 1 is newer than every
// release of epoch 0, whatever their numbers.
package release

import (
	"strconv"
	"strings"
)

// DefaultEpoch is the release epoch of the 0.0.1 line. Releases before it
// (v1.0.0 and 1.1.0-solo.N) belong to epoch 0.
const DefaultEpoch = 1

// MaxEpoch bounds epochs read from manifests and build flags.
const MaxEpoch = 999

// Epoch is the release epoch embedded in this binary. Release builds may set
// it with
//
//	-ldflags "-X github.com/UseTrace-SI/trace-cli/internal/release.Epoch=1"
//
// An empty or malformed value falls back to DefaultEpoch. It must stay a
// string constant: -X cannot override a computed initializer.
var Epoch = "1"

// BinaryEpoch returns the release epoch this binary was built with.
func BinaryEpoch() int {
	if n, ok := parseEpoch(Epoch); ok {
		return n
	}
	return DefaultEpoch
}

const maxVersionLength = 128

// Version is a semantic version (https://semver.org/spec/v2.0.0.html) within a
// release epoch. Build metadata is accepted and ignored for ordering.
type Version struct {
	Epoch               int
	Major, Minor, Patch uint64
	Pre                 []string
	raw                 string
}

// String returns the version as written, without its epoch.
func (v Version) String() string { return v.raw }

// Ref returns the version with an explicit epoch prefix, such as "1:0.0.1".
func (v Version) Ref() string { return strconv.Itoa(v.Epoch) + ":" + v.raw }

// ParseSemver parses a strict semantic version with an optional leading "v"
// and assigns it the given epoch.
func ParseSemver(s string, epoch int) (Version, bool) {
	if epoch < 0 || epoch > MaxEpoch || len(s) == 0 || len(s) > maxVersionLength {
		return Version{}, false
	}
	body := strings.TrimPrefix(s, "v")
	if i := strings.IndexByte(body, '+'); i >= 0 {
		if !validIdentifiers(body[i+1:], false) {
			return Version{}, false
		}
		body = body[:i]
	}
	core, pre, hasPre := strings.Cut(body, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return Version{}, false
	}
	var nums [3]uint64
	for i, part := range parts {
		n, ok := numericIdentifier(part)
		if !ok {
			return Version{}, false
		}
		nums[i] = n
	}
	v := Version{Epoch: epoch, Major: nums[0], Minor: nums[1], Patch: nums[2], raw: s}
	if hasPre {
		if !validIdentifiers(pre, true) {
			return Version{}, false
		}
		v.Pre = strings.Split(pre, ".")
	}
	return v, true
}

// ParseRef parses "[EPOCH:]VERSION". Without a prefix the version belongs to
// defaultEpoch.
func ParseRef(s string, defaultEpoch int) (Version, bool) {
	if prefix, rest, ok := strings.Cut(s, ":"); ok {
		epoch, valid := parseEpoch(prefix)
		if !valid {
			return Version{}, false
		}
		return ParseSemver(rest, epoch)
	}
	return ParseSemver(s, defaultEpoch)
}

// Compare orders versions by epoch, then by semantic version precedence. It
// returns -1, 0 or 1.
func Compare(a, b Version) int {
	if c := cmpInt(int64(a.Epoch), int64(b.Epoch)); c != 0 {
		return c
	}
	for _, pair := range [][2]uint64{{a.Major, b.Major}, {a.Minor, b.Minor}, {a.Patch, b.Patch}} {
		if pair[0] != pair[1] {
			if pair[0] > pair[1] {
				return 1
			}
			return -1
		}
	}
	// A version without prerelease identifiers has higher precedence.
	switch {
	case len(a.Pre) == 0 && len(b.Pre) == 0:
		return 0
	case len(a.Pre) == 0:
		return 1
	case len(b.Pre) == 0:
		return -1
	}
	for i := 0; i < len(a.Pre) && i < len(b.Pre); i++ {
		if c := comparePrerelease(a.Pre[i], b.Pre[i]); c != 0 {
			return c
		}
	}
	return cmpInt(int64(len(a.Pre)), int64(len(b.Pre)))
}

// Newer reports whether latest has higher precedence than current.
func Newer(latest, current Version) bool { return Compare(latest, current) > 0 }

func comparePrerelease(a, b string) int {
	x, xNumeric := numericIdentifier(a)
	y, yNumeric := numericIdentifier(b)
	switch {
	case xNumeric && yNumeric:
		if x == y {
			return 0
		}
		if x > y {
			return 1
		}
		return -1
	case xNumeric:
		return -1 // numeric identifiers have lower precedence
	case yNumeric:
		return 1
	}
	return strings.Compare(a, b)
}

func cmpInt(a, b int64) int {
	switch {
	case a > b:
		return 1
	case a < b:
		return -1
	}
	return 0
}

func parseEpoch(s string) (int, bool) {
	n, ok := numericIdentifier(s)
	if !ok || n > MaxEpoch {
		return 0, false
	}
	return int(n), true
}

// numericIdentifier accepts a decimal number without leading zeros.
func numericIdentifier(s string) (uint64, bool) {
	if s == "" || len(s) > 18 || (len(s) > 1 && s[0] == '0') {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseUint(s, 10, 64)
	return n, err == nil
}

// validIdentifiers checks dot-separated [0-9A-Za-z-] identifiers. Prerelease
// identifiers that are numeric must not have leading zeros.
func validIdentifiers(s string, prerelease bool) bool {
	if s == "" {
		return false
	}
	for _, id := range strings.Split(s, ".") {
		if id == "" {
			return false
		}
		numeric := true
		for i := 0; i < len(id); i++ {
			c := id[i]
			switch {
			case c >= '0' && c <= '9':
			case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == '-':
				numeric = false
			default:
				return false
			}
		}
		if prerelease && numeric && len(id) > 1 && id[0] == '0' {
			return false
		}
	}
	return true
}
