package cli

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

const dashboardSearchPath = "/api/line-search"

type dashboardSearch struct {
	needle    string
	matchCase bool
}

// Keep the literal out of URLs and browser history. The header encoding
// carries Unicode and leading or trailing whitespace without normalization.
// A working search requires the version from the displayed page. The
// review dashboard already pins one commit for the lifetime of the view.
func parseDashboardSearch(r *http.Request, q url.Values, review bool) (dashboardSearch, bool) {
	var s dashboardSearch
	if len(q["path"]) != 1 || q.Get("path") == "" {
		return s, false
	}
	fields := 1
	if !review {
		if len(q["version"]) != 1 || len(q.Get("version")) != 2*sha256.Size {
			return s, false
		}
		if _, err := hex.DecodeString(q.Get("version")); err != nil {
			return s, false
		}
		fields++
	}
	if q.Has("case") {
		if len(q["case"]) != 1 || q.Get("case") != "1" {
			return s, false
		}
		s.matchCase = true
		fields++
	}
	h := r.Header.Values("X-Trace-Find")
	if len(q) != fields || len(h) != 1 || len(h[0]) > base64.RawURLEncoding.EncodedLen(2048) {
		return s, false
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(h[0])
	if err != nil || len(data) == 0 || !utf8.Valid(data) || strings.ContainsAny(string(data), "\x00\n\r") {
		return s, false
	}
	s.needle = string(data)
	return s, true
}

func dashboardContentVersion(token, path, data string) string {
	sum := sha256.Sum256([]byte(data))
	return dashboardVersion(token, path, hex.EncodeToString(sum[:]))
}

func dashboardDisplayLine(code string) string {
	return textutil.Printable(strings.TrimSuffix(code, "\r"))
}

// Use the same whole-file redaction and display rules as line history.
// Never search raw text, prompts or notes. Each non-empty match consumes
// at least one byte in a file bounded by attribution.MaxTextBytes.
func (s dashboardSearch) serve(w http.ResponseWriter, r *http.Request, e *engine.Engine, data string) {
	masked, err := dashboardMasked(e, data)
	if err != nil {
		http.Error(w, "unsupported text", http.StatusUnprocessableEntity)
		return
	}
	if !s.matchCase {
		s.needle = strings.ToLower(s.needle)
	}
	numbers := []int{}
	for n := 1; masked != ""; n++ {
		if n%1024 == 0 && r.Context().Err() != nil {
			return
		}
		var code string
		code, masked, _ = strings.Cut(masked, "\n")
		if code == "" {
			continue
		}
		code = dashboardDisplayLine(code)
		if !s.matchCase {
			code = strings.ToLower(code)
		}
		if strings.Contains(code, s.needle) {
			numbers = append(numbers, n)
		}
	}
	writeDashboardJSON(w, numbers)
}
