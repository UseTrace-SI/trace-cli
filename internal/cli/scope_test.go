package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/testpath"
	"github.com/UseTrace-SI/trace-cli/internal/userstate"
)

func writeGlobalScope(t *testing.T, orgs, excludes []string) error {
	t.Helper()
	return userstate.SetGlobalScope(userstate.GlobalScope{Orgs: orgs, ExcludedPrefixes: excludes})
}

func TestGlobalScopeExcludes(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TRACE_HOME", filepath.Join(home, ".trace"))
	testpath.SetHome(t, home)
	// Default scope: nothing excluded.
	if globalScopeExcludes(filepath.Join(home, "work", "repo")) {
		t.Fatal("default scope should exclude nothing")
	}
	// Excluded folder prefix.
	if err := writeGlobalScope(t, nil, []string{"personal/"}); err != nil {
		t.Fatal(err)
	}
	if !globalScopeExcludes(filepath.Join(home, "personal", "diary")) {
		t.Fatal("excluded folder should be excluded")
	}
	if globalScopeExcludes(filepath.Join(home, "work", "repo")) {
		t.Fatal("non-excluded folder should not be excluded")
	}
	if globalScopeExcludes(filepath.Join(home, "personalize", "x")) {
		t.Fatal("prefix must match on a path boundary")
	}
	// Org allowlist: a directory with no git origin is not recorded.
	if err := writeGlobalScope(t, []string{"github.com/UseTrace-SI"}, nil); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(home, "work", "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if !globalScopeExcludes(repo) {
		t.Fatal("repo with no origin should be excluded under an org allowlist")
	}
}

func TestOriginHostOrg(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"https://github.com/UseTrace-SI/trace-cli.git", "github.com/UseTrace-SI"},
		{"git@github.com:UseTrace-SI/trace-cli.git", "github.com/UseTrace-SI"},
		{"git@gitlab.com:group/sub/repo.git", "gitlab.com/group"},
		{"ssh://git@github.com/UseTrace-SI/trace-cli", "github.com/UseTrace-SI"},
	} {
		if got, err := parseOriginHostOrg(tc.in); err != nil || got != tc.want {
			t.Errorf("parseOriginHostOrg(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	if _, err := parseOriginHostOrg("not-a-url"); err == nil {
		t.Fatal("unparseable origin should error")
	}
}
