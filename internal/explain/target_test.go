package explain

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func pathHash(file string) string {
	sum := sha256.Sum256([]byte(file))
	return hex.EncodeToString(sum[:])
}

func TestParseTarget(t *testing.T) {
	sha, other := strings.Repeat("a1", 20), strings.Repeat("b2", 20)
	hash := pathHash("src/a.go")
	link := func(l Link) *Link { l.Host, l.Repo = "github.com", "acme/shop"; return &l }
	for arg, want := range map[string]Target{
		"src/a.go:12":     {File: "src/a.go", Line: 12},
		"with:colon.go:3": {File: "with:colon.go", Line: 3},
		"https://github.com/acme/shop/blob/" + sha + "/src/a.go#L12":                               {File: "src/a.go", Line: 12, Link: link(Link{Commit: sha, EndLine: 12})},
		"https://GitHub.com/acme/shop/blame/" + sha + "/src/a.go?plain=1#L12-L20":                  {File: "src/a.go", Line: 12, Link: link(Link{Commit: sha, EndLine: 20})},
		"https://github.com/acme/shop/blob/" + sha + "/src/a%20b%23.go#L12C5-L20C1":                {File: "src/a b#.go", Line: 12, Link: link(Link{Commit: sha, EndLine: 20})},
		"https://github.com/acme/shop/blob/fix/retry/src/a.go#L1":                                  {Line: 1, Link: link(Link{refPath: "fix/retry/src/a.go", EndLine: 1})},
		"https://github.com/acme/shop/commit/" + sha + "#diff-" + hash + "R7":                      {Line: 7, Link: link(Link{Commit: sha, pathHash: hash, EndLine: 7})},
		"https://github.com/acme/shop/commit/" + sha + "#diff-" + hash + "L7":                      {Line: 7, Link: link(Link{Commit: sha, pathHash: hash, removed: true, EndLine: 7})},
		"https://github.com/acme/shop/pull/8/files#diff-" + hash + "R7-R9":                         {Line: 7, Link: link(Link{Pull: 8, pathHash: hash, EndLine: 9})},
		"https://github.com/acme/shop/pull/8/changes#diff-" + hash + "L7-R9":                       {Line: 7, Link: link(Link{Pull: 8, pathHash: hash, removed: true, EndLine: 7})},
		"https://github.com/acme/shop/pull/8/files/" + sha + "#diff-" + hash + "R7":                {Line: 7, Link: link(Link{Pull: 8, Commit: sha, pathHash: hash, EndLine: 7})},
		"https://github.com/acme/shop/pull/8/files/" + other + ".." + sha + "#diff-" + hash + "L7": {Line: 7, Link: link(Link{Pull: 8, Commit: sha, before: other, pathHash: hash, removed: true, EndLine: 7})},
	} {
		got, err := ParseTarget(arg)
		if err != nil {
			t.Errorf("%s: %v", arg, err)
			continue
		}
		if (got.Link == nil) != (want.Link == nil) || got.Link != nil && *got.Link != *want.Link {
			t.Errorf("%s:\ngot  %+v\nwant %+v", arg, got.Link, want.Link)
		}
		if got.File != want.File || got.Line != want.Line || got.Rev != "" {
			t.Errorf("%s: got %q:%d at %q", arg, got.File, got.Line, got.Rev)
		}
	}
	const page, line = "not the address of a line on GitHub", "names no line"
	for arg, want := range map[string]string{
		"src/a.go": "name a line as FILE:LINE", ":3": "name a line as FILE:LINE", "": "name a line as FILE:LINE",
		"src/a.go:0": "not a line number", "src/a.go:-4": "not a line number", "src/a.go:x": "not a line number", `C:\src\a.go`: "not a line number",
		"https://github.com/acme/shop":                                                 page,
		"https://github.com/acme/shop/blob/" + sha:                                     page,
		"https://github.com/acme/shop/issues/3#L4":                                     page,
		"https://github.com/acme/shop/pull/8#discussion_r123":                          page,
		"https://github.com/acme/shop/pull/x/files#diff-" + hash + "R7":                page,
		"https://github.com/acme/shop/pull/8/files/main#diff-" + hash + "R7":           page,
		"https://github.com/acme/shop/commit/" + sha[:8] + "#diff-" + hash + "R7":      page,
		"https://github.com/%zz/shop/blob/main/a.go#L1":                                page,
		"https://github.com/acme/shop/blob/" + sha + "/src/a.go":                       line,
		"https://github.com/acme/shop/blob/" + sha + "/src/a.go#L0":                    line,
		"https://github.com/acme/shop/blob/" + sha + "/src/a.go#L9-L3":                 line,
		"https://github.com/acme/shop/blob/" + sha + "/src/a.go#readme":                line,
		"https://github.com/acme/shop/commit/" + sha + "#diff-" + hash:                 line,
		"https://github.com/acme/shop/commit/" + sha + "#diff-" + hash[:40] + "R7":     line,
		"https://github.com/acme/shop/commit/" + sha + "#diff-" + hash[:63] + "zR7":    line,
		"https://github.com/acme/shop/commit/" + sha + "#diff-" + hash + "X7":          line,
		"https://github.com/acme/shop/pull/8/files#diff-" + hash + "Rx":                line,
		"https://github.com/acme/shop/pull/8/files/" + sha + "#issuecomment-123456789": line,
	} {
		if got, err := ParseTarget(arg); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %+v, %v; want %q", arg, got, err, want)
		}
	}
}

// Others choose the names of files. A command to copy must not run them.
func TestArgument(t *testing.T) {
	for file, want := range map[string]string{
		"src/a-b_c.test.ts": "src/a-b_c.test.ts:3", ".github/ci.yml": ".github/ci.yml:3", "c++/x.cc": "c++/x.cc:3",
		"a$(id).go": "FILE:LINE", "a`id`.go": "FILE:LINE", "a b.go": "FILE:LINE", "a;id.go": "FILE:LINE", "a'b.go": "FILE:LINE", "-rf": "FILE:LINE",
		"a\n```\n.go": "FILE:LINE", "a&b": "FILE:LINE", "~/a": "FILE:LINE", "%PATH%": "FILE:LINE", "é.go": "FILE:LINE", "": "FILE:LINE",
	} {
		if got := Argument(file, 3); got != want {
			t.Errorf("%q: %q, want %q", file, got, want)
		}
	}
}

func TestRemoteRepository(t *testing.T) {
	for raw, want := range map[string]string{
		"https://github.com/acme/shop.git":              "github.com acme/shop",
		"https://ann:secret@GitHub.com/acme/shop":       "github.com acme/shop",
		"ssh://git@github.com:22/acme/shop.git":         "github.com acme/shop",
		"git@github.com:acme/shop.git":                  "github.com acme/shop",
		"github.com:acme/shop":                          "github.com acme/shop",
		"https://gitlab.example.com/group/sub/shop.git": "gitlab.example.com group/sub/shop",
		"/srv/git/shop.git":                             "",
		`C:\git\shop`:                                   "",
		"file:///srv/git/shop.git":                      "",
		"../shop":                                       "",
		"https://github.com/shop":                       "",
		"":                                              "",
	} {
		host, name, ok := RemoteRepository(raw)
		if got := strings.TrimSpace(host + " " + name); got != want || ok != (want != "") {
			t.Errorf("%s: %q, %v; want %q", raw, got, ok, want)
		}
	}
}
