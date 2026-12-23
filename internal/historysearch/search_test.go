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

func TestSearchForBlankTerms(t *testing.T) {
	db := seed(t, []string{"one"}, []string{""})
	if _, err := Search(db, Options{Query: " \t", Limit: 5}); err == nil {
		t.Error("blank terms alone were searched for")
	}
	if _, err := Search(db, Options{Query: "  ", EditedPath: "a.go", Limit: 5}); err != nil {
		t.Error(err)
	}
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

func TestFuzzyVariantsMorphology(t *testing.T) {
	for _, tc := range []struct {
		word string
		want []string // exact set, any order beyond the first
	}{
		{"restart", []string{"restart", "restarts", "restarting", "restarted"}},
		{"retry", []string{"retry", "retries"}},
		{"tokeniser", []string{"tokeniser", "tokenizer"}},
		{"tokenizer", []string{"tokenizer", "tokeniser"}},
		{"rank", []string{"rank", "ranks", "ranking", "ranked"}},
		{"503", []string{"503"}},
		{"sign-in", []string{"sign-in"}},
	} {
		got := fuzzyVariants(tc.word)
		if len(got) == 0 || got[0] != tc.word {
			t.Fatalf("fuzzyVariants(%q) = %v, first must be the word", tc.word, got)
		}
		for _, w := range tc.want {
			found := false
			for _, g := range got {
				if strings.EqualFold(g, w) {
					found = true
				}
			}
			if !found {
				t.Fatalf("fuzzyVariants(%q) = %v, missing %q", tc.word, got, w)
			}
		}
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
		{Query: "parser retry", Limit: 20, Imported: true},
		{Query: "parser retry", Limit: 20, Rank: "relevance", Imported: true},
	} {
		b.Run(fmt.Sprintf("%s-fuzzy=%t-imported=%t", opt.Rank, opt.Fuzzy, opt.Imported), func(b *testing.B) {
			for b.Loop() {
				if _, err := Search(db, opt); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// Imported turns (no keyframe, a session with a source) are searched only
// when asked, interleaved by time or score, and never when paging by step
// or filtering by edited path. An unfinished local turn stays out.
func TestSearchImportedTurns(t *testing.T) {
	db := seed(t, []string{"recorded parser work early", "recorded parser work late"}, nil)
	// Recorded keyframes are at times 1 and 2 (seed); imports at 0 and 5.
	for _, q := range []string{
		`INSERT INTO sessions(id,agent,worktree,started_at,source) VALUES('imp','aider','/r',0,'aider')`,
		`INSERT INTO turns(id,session_id,seq,prompt,started_at,ended_at) VALUES('i1','imp',101,'imported parser idea',0,0)`,
		`INSERT INTO turns(id,session_id,seq,prompt,started_at,ended_at) VALUES('i2','imp',102,'imported parser parser parser fix',5,5)`,
		`INSERT INTO turns(id,session_id,seq,prompt,started_at) VALUES('open','s',103,'unfinished parser turn',9)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	type row struct {
		step    int64
		session string
	}
	got := func(opt Options) []row {
		t.Helper()
		if opt.Limit == 0 {
			opt.Limit = 10
		}
		hits, err := Search(db, opt)
		if err != nil {
			t.Fatal(err)
		}
		out := []row{}
		for _, h := range hits {
			out = append(out, row{h.Step, h.Session})
			if h.Session != "" && (h.Source != "aider" || h.Agent != "aider" || h.Snippet == "") {
				t.Errorf("imported hit = %+v", h)
			}
		}
		return out
	}
	for _, tc := range []struct {
		name string
		opt  Options
		want []row
	}{
		{"not unless asked", Options{Query: "parser"}, []row{{2, ""}, {1, ""}}},
		{"newest first across both", Options{Query: "parser", Imported: true}, []row{{0, "imp"}, {2, ""}, {1, ""}, {0, "imp"}}},
		{"limit applies to the merged list", Options{Query: "parser", Imported: true, Limit: 2}, []row{{0, "imp"}, {2, ""}}},
		{"relevance across both", Options{Query: "parser", Imported: true, Rank: "relevance", Limit: 1}, []row{{0, "imp"}}},
		{"paging by step skips imports", Options{Query: "parser", Imported: true, Before: 2}, []row{{1, ""}}},
		{"edited path skips imports", Options{EditedPath: "*.go", Imported: true}, []row{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if g := got(tc.opt); !reflect.DeepEqual(g, tc.want) {
				t.Fatalf("hits = %v, want %v", g, tc.want)
			}
		})
	}
}

// BenchmarkSearchWithImports searches 20,000 recorded and 2,000 imported
// turns together.
func BenchmarkSearchWithImports(b *testing.B) {
	words := []string{"parser", "client", "retry", "tokens", "login", "cache", "schema", "deploy"}
	prompts := make([]string, 20000)
	for i := range prompts {
		prompts[i] = fmt.Sprintf("turn %d: change the %s and the %s", i, words[i%len(words)], words[(i/7)%len(words)])
	}
	db := seed(b, prompts, nil)
	tx, err := db.Begin()
	if err != nil {
		b.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO sessions(id,agent,worktree,started_at,source) VALUES('imp','aider','/r',0,'aider')`); err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 2000; i++ {
		if _, err := tx.Exec(`INSERT INTO turns(id,session_id,seq,prompt,started_at,ended_at) VALUES(?,?,?,?,?,?)`,
			fmt.Sprintf("imp%d", i), "imp", 100000+i, fmt.Sprintf("imported %d: the %s", i, words[i%len(words)]), i, i); err != nil {
			b.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	for _, rank := range []string{"recency", "relevance"} {
		b.Run(rank, func(b *testing.B) {
			for b.Loop() {
				if _, err := Search(db, Options{Query: "parser retry", Limit: 20, Rank: rank, Imported: true}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
