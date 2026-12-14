package historysearch

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/UseTrace-SI/trace-cli/internal/store"
)

func TestMakeSnippetKeepsRuneBoundaries(t *testing.T) {
	// The match and both window edges deliberately land in the middle of
	// three-byte characters when measured in bytes.
	term := "needle"
	withMatch := strings.Repeat("a", 7) + strings.Repeat("界", 100) + term + strings.Repeat("界", 100)
	for _, tc := range []struct {
		name, text, term string
	}{
		{"match with multibyte surroundings", withMatch, term},
		{"truncation without a match", strings.Repeat("界", 100), "missing"},
		{"ascii unchanged", "plain ascii text", "ascii"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := makeSnippet(tc.text, tc.term)
			if !utf8.ValidString(got) || strings.ContainsRune(got, utf8.RuneError) {
				t.Fatalf("snippet contains a split rune: %q", got)
			}
		})
	}
}

func TestTerms(t *testing.T) {
	for _, tc := range []struct {
		query, want string
		invalid     bool
	}{
		{"sign-in", `("sign-in")`, false},
		{"deadlock|panic sqlite", `("deadlock" OR "panic") AND ("sqlite")`, false},
		{"  café  API  ", `("café") AND ("API")`, false},
		{"", "", false},
		{"|", "", true},
	} {
		t.Run(tc.query, func(t *testing.T) {
			got, err := terms(tc.query, false)
			if (err != nil) != tc.invalid || got != tc.want {
				t.Fatalf("terms(%q) = %q, %v; want %q, invalid=%t", tc.query, got, err, tc.want, tc.invalid)
			}
		})
	}
}

// seed records turns with keyframes 1..n: prompts[i] is step i+1's prompt,
// and messages[i], when given, its one message.
func seed(t testing.TB, prompts, messages []string) *sql.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO sessions(id,agent,worktree,started_at) VALUES('s','claude-code','/r',1)`); err != nil {
		t.Fatal(err)
	}
	for i, prompt := range prompts {
		id := fmt.Sprintf("t%d", i+1)
		if _, err := tx.Exec(`INSERT INTO turns(id,session_id,seq,prompt,started_at,ended_at) VALUES(?,?,?,?,?,?)`, id, "s", i+1, prompt, i+1, i+1); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO keyframes(id,turn_id,seq,manifest_hash,created_at) VALUES(?,?,?,?,?)`, "k"+id, id, i+1, "h", i+1); err != nil {
			t.Fatal(err)
		}
		if i < len(messages) && messages[i] != "" {
			if _, err := tx.Exec(`INSERT INTO messages(id,session_id,turn_id,role,content,at) VALUES(?,?,?,?,?,?)`, "m"+id, "s", id, "assistant", messages[i], i+1); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return db.DB
}

func steps(t *testing.T, db *sql.DB, opt Options) []int64 {
	t.Helper()
	if opt.Limit == 0 {
		opt.Limit = 10
	}
	hits, err := Search(db, opt)
	if err != nil {
		t.Fatal(err)
	}
	out := []int64{}
	for _, h := range hits {
		out = append(out, h.Step)
	}
	return out
}

func TestSearchRanking(t *testing.T) {
	db := seed(t, []string{
		"fix the parser so tabs in quoted strings are kept; parser tabs, parser tabs",
		"rename the parser helpers",
		"speed up the parser",
		"unrelated work on login",
	}, []string{"", "", "", "the parser and its tabs came up here"})
	for _, tc := range []struct {
		name string
		opt  Options
		want []int64
	}{
		{"recency is the default", Options{Query: "parser"}, []int64{4, 3, 2, 1}},
		{"relevance ranks the best match first in every scope", Options{Query: "parser tabs", Rank: "relevance"}, []int64{1, 4}},
		{"relevance in prompts and reasoning", Options{Query: "parser tabs", Rank: "relevance", Scope: "turns"}, []int64{1}},
		{"relevance in messages", Options{Query: "parser tabs", Rank: "relevance", Scope: "messages"}, []int64{4}},
		{"recency over both", Options{Query: "parser tabs"}, []int64{4, 1}},
		{"relevance with a limit keeps the best", Options{Query: "parser", Rank: "relevance", Limit: 1}, []int64{1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := steps(t, db, tc.opt); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("steps = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSearchFuzzyMatchesPrefixes(t *testing.T) {
	db := seed(t, []string{"handle expired tokens in the login flow", "tokenizer cleanup"}, nil)
	if got := steps(t, db, Options{Query: "token"}); len(got) != 0 {
		t.Fatalf("exact search matched a longer word: %v", got)
	}
	if got := steps(t, db, Options{Query: "token", Fuzzy: true}); !reflect.DeepEqual(got, []int64{2, 1}) {
		t.Fatalf("fuzzy steps = %v", got)
	}
	if got := steps(t, db, Options{Query: "logi expir", Fuzzy: true}); !reflect.DeepEqual(got, []int64{1}) {
		t.Fatalf("fuzzy AND steps = %v", got)
	}
	if got, err := terms(`to"k`, true); err != nil || got != `("to""k"*)` {
		t.Fatalf("fuzzy term = %q %v", got, err)
	}
}

func BenchmarkSearch(b *testing.B) {
	words := []string{"parser", "client", "retry", "tokens", "login", "cache", "schema", "deploy"}
	prompts := make([]string, 20000)
	messages := make([]string, len(prompts))
	for i := range prompts {
		prompts[i] = fmt.Sprintf("turn %d: change the %s and the %s", i, words[i%len(words)], words[(i/7)%len(words)])
		messages[i] = fmt.Sprintf("reply %d about the %s", i, words[(i/3)%len(words)])
	}
	db := seed(b, prompts, messages)
	for _, opt := range []Options{
		{Query: "parser retry", Limit: 20},
		{Query: "parser retry", Limit: 20, Rank: "relevance"},
		{Query: "pars", Limit: 20, Fuzzy: true},
	} {
		b.Run(opt.Rank+fmt.Sprint(opt.Fuzzy), func(b *testing.B) {
			for b.Loop() {
				if _, err := Search(db, opt); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
