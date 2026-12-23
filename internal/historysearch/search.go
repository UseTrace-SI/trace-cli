package historysearch

import (
	"database/sql"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

type Options struct {
	Query        string
	Scope        string
	EditedPath   string
	Limit        int
	Before       int64
	Fuzzy        bool
	Rank         string
	PromptLimit  int
	OmitSnippets bool
	// Imported also searches turns imported from other agents' chat
	// histories (trace import --from aider|continue). They have no step:
	// such a hit has Step 0 and names its Session. Ignored with Before
	// (paging is by step) and EditedPath (imports record no edits).
	Imported bool
}

type Hit struct {
	Step    int64  `json:"step"`
	Agent   string `json:"agent"`
	Prompt  string `json:"prompt"`
	Intent  string `json:"intent"`
	Snippet string `json:"snippet,omitempty"`
	Repo    string `json:"repo,omitempty"`
	// Session and Source are set for an imported turn: its session ID
	// (for trace messages --session) and the tool it came from.
	Session string `json:"session,omitempty"`
	Source  string `json:"source,omitempty"`

	turnID string
	at     int64
	score  float64
}

// Search finds completed turns by text or edited path. Text terms use AND,
// with | for alternatives within one term.
func Search(db *sql.DB, opt Options) ([]Hit, error) {
	if opt.Limit < 1 {
		return nil, fmt.Errorf("limit must be positive")
	}
	if opt.Scope == "" {
		opt.Scope = "all"
	}
	if opt.Scope != "all" && opt.Scope != "turns" && opt.Scope != "messages" {
		return nil, fmt.Errorf("scope must be all, turns, or messages")
	}
	query, err := terms(opt.Query, opt.Fuzzy)
	if err != nil {
		return nil, err
	}
	if query == "" && opt.EditedPath == "" {
		return nil, fmt.Errorf("provide search terms or an edited path")
	}
	relevance := opt.Rank == "relevance" && query != ""
	hits, err := searchTurns(db, opt, query, relevance, false)
	if err != nil {
		return nil, err
	}
	if opt.Imported && query != "" && opt.EditedPath == "" && opt.Before == 0 && hasImports(db) {
		imported, err := searchTurns(db, opt, query, relevance, true)
		if err != nil {
			return nil, err
		}
		hits = merge(hits, imported, relevance, opt.Limit)
	}
	if strings.TrimSpace(opt.Query) != "" && !opt.OmitSnippets {
		term := strings.Fields(opt.Query)[0]
		for i := range hits {
			text := hits[i].Prompt
			var reasoning string
			if db.QueryRow(`SELECT COALESCE(reasoning,'') FROM turns WHERE id=?`, hits[i].turnID).Scan(&reasoning) == nil {
				text += " " + reasoning
			}
			hits[i].Snippet = makeSnippet(text, term)
		}
	}
	return hits, nil
}

// searchTurns searches recorded turns (those with a keyframe, newest step
// first), or, with imported, turns of imported sessions, which have none
// (newest first by start time).
func searchTurns(db *sql.DB, opt Options, query string, relevance, imported bool) ([]Hit, error) {
	score := "0.0"
	if relevance {
		score = "b.score"
	}
	columns := `SELECT k.seq,COALESCE(s.agent,''),COALESCE(t.prompt,''),COALESCE(substr(t.prompt,1,4000),''),
		k.created_at,` + score + `,'','',t.id
		FROM keyframes k JOIN turns t ON t.id=k.turn_id JOIN sessions s ON s.id=t.session_id`
	order := "k.seq DESC"
	if imported {
		columns = `SELECT 0,COALESCE(s.agent,''),COALESCE(t.prompt,''),COALESCE(substr(t.prompt,1,4000),''),
		t.started_at,` + score + `,t.session_id,s.source,t.id
		FROM turns t JOIN sessions s ON s.id=t.session_id`
		order = "t.started_at DESC, t.seq DESC"
	}
	if opt.PromptLimit > 0 {
		columns = strings.Replace(columns, "COALESCE(t.prompt,'')", fmt.Sprintf("substr(COALESCE(t.prompt,''),1,%d)", opt.PromptLimit), 1)
	}
	var params []any
	var with, join string
	var where []string
	if imported {
		// Sets evaluated once: neither column has an index for a per-row
		// lookup.
		where = append(where, `t.session_id IN (SELECT id FROM sessions WHERE COALESCE(source,'')<>'')`,
			`t.id NOT IN (SELECT turn_id FROM keyframes WHERE turn_id IS NOT NULL)`)
	}
	switch {
	case query != "" && relevance:
		// Rank each matching turn by its best BM25 score (lower is better)
		// over prompts and reasoning (turn_fts) and messages
		// (message_fts). Each index is scored in its own materialized
		// step, because bm25() needs its full-text table to drive the query.
		var ctes, scored []string
		if opt.Scope != "messages" {
			ctes = append(ctes, `th AS MATERIALIZED (SELECT rowid, bm25(turn_fts) AS score FROM turn_fts WHERE turn_fts MATCH ?)`)
			scored = append(scored, `SELECT t2.id AS turn_id, th.score FROM th JOIN turns t2 ON t2.rowid=th.rowid`)
			params = append(params, query)
		}
		if opt.Scope != "turns" {
			ctes = append(ctes, `mh AS MATERIALIZED (SELECT rowid, bm25(message_fts) AS score FROM message_fts WHERE message_fts MATCH ?)`)
			scored = append(scored, `SELECT m.turn_id AS turn_id, mh.score FROM mh JOIN messages m ON m.rowid=mh.rowid`)
			params = append(params, query)
		}
		with = `WITH ` + strings.Join(ctes, ", ") + `,
			best AS (SELECT turn_id, MIN(score) AS score FROM (` + strings.Join(scored, " UNION ALL ") + `) GROUP BY turn_id) `
		join = ` JOIN best b ON b.turn_id=t.id`
		order = "b.score, " + order
	case query != "":
		// Newest first needs no scores: filter, and stop at the limit.
		turnMatch := `t.rowid IN (SELECT rowid FROM turn_fts WHERE turn_fts MATCH ?)`
		messageMatch := `t.id IN (SELECT m.turn_id FROM message_fts
			JOIN messages m ON m.rowid=message_fts.rowid WHERE message_fts MATCH ?)`
		switch opt.Scope {
		case "turns":
			where = append(where, turnMatch)
			params = append(params, query)
		case "messages":
			where = append(where, messageMatch)
			params = append(params, query)
		default:
			where = append(where, "("+turnMatch+" OR "+messageMatch+")")
			params = append(params, query, query)
		}
	}
	if opt.EditedPath != "" {
		where = append(where, `EXISTS (SELECT 1 FROM ops o WHERE o.turn_id=t.id AND o.path GLOB ?)`)
		params = append(params, opt.EditedPath)
	}
	if opt.Before > 0 && !imported {
		where = append(where, "k.seq<?")
		params = append(params, opt.Before)
	}
	statement := with + columns + join + " WHERE 1=1"
	for _, w := range where {
		statement += " AND " + w
	}
	statement += " ORDER BY " + order + " LIMIT ?"
	params = append(params, opt.Limit)
	rows, err := db.Query(statement, params...)
	if err != nil {
		return nil, fmt.Errorf("searching history: %w", err)
	}
	defer rows.Close()
	hits := make([]Hit, 0)
	for rows.Next() {
		var h Hit
		var head string
		if err := rows.Scan(&h.Step, &h.Agent, &h.Prompt, &head, &h.at, &h.score, &h.Session, &h.Source, &h.turnID); err != nil {
			return nil, fmt.Errorf("reading search result: %w", err)
		}
		// The intent comes from the prompt's start, not from a prompt cut
		// by PromptLimit.
		h.Intent = textutil.Intent(head)
		hits = append(hits, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading search results: %w", err)
	}
	return hits, nil
}

// hasImports reports whether any session was imported from another
// agent's chat history.
func hasImports(db *sql.DB) bool {
	var one int
	return db.QueryRow(`SELECT 1 FROM sessions WHERE COALESCE(source,'')<>'' LIMIT 1`).Scan(&one) == nil
}

// merge interleaves recorded and imported hits, each list keeping its own
// order: by score with relevance, otherwise newest first (a recorded turn's
// keyframe time against an imported turn's start time).
func merge(recorded, imported []Hit, relevance bool, limit int) []Hit {
	out := make([]Hit, 0, min(limit, len(recorded)+len(imported)))
	i, j := 0, 0
	for len(out) < limit && (i < len(recorded) || j < len(imported)) {
		takeRecorded := j >= len(imported)
		if i < len(recorded) && j < len(imported) {
			r, m := recorded[i], imported[j]
			if relevance && r.score != m.score {
				takeRecorded = r.score < m.score
			} else {
				takeRecorded = r.at >= m.at
			}
		}
		if takeRecorded {
			out = append(out, recorded[i])
			i++
		} else {
			out = append(out, imported[j])
			j++
		}
	}
	return out
}

func terms(query string, fuzzy bool) (string, error) {
	var result []string
	for _, word := range strings.Fields(query) {
		var alternatives []string
		for _, value := range strings.Split(word, "|") {
			if strings.IndexFunc(value, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) < 0 {
				continue
			}
			if fuzzy {
				// Prefix plus morphological variants: FTS5's unicode61
				// tokenizer does no stemming, so a bare prefix misses
				// inflected forms (restart vs restarts, retry vs
				// retries, rank vs ranking). Expand each word to the
				// forms a searcher most likely means, as alternatives
				// under the same AND group. Exact search stays exact.
				for _, variant := range fuzzyVariants(value) {
					alternatives = append(alternatives, "\""+strings.ReplaceAll(variant, "\"", "\"\"")+"\"*")
				}
			} else {
				alternatives = append(alternatives, "\""+strings.ReplaceAll(value, "\"", "\"\"")+"\"")
			}
		}
		if len(alternatives) == 0 {
			return "", fmt.Errorf("search term %q has no letters or digits", word)
		}
		result = append(result, "("+strings.Join(alternatives, " OR ")+")")
	}
	return strings.Join(result, " AND "), nil
}

func isVowel(b byte) bool {
	switch b {
	case 'a', 'e', 'i', 'o', 'u':
		return true
	}
	return false
}

// fuzzyVariants returns the word itself plus the inflected forms a prefix
// query should also find, deduplicated and in a stable order. It is a
// deliberately small English morphology, not a stemmer: plural/verb
// suffixes, -ing/-ed stems, and the common -y/-ies and -es plurals. Only
// whole-word, letter-only values expand; hyphenated and numeric terms keep
// the plain prefix form.
func fuzzyVariants(word string) []string {
	out := []string{word}
	if len(word) < 3 || strings.IndexFunc(word, func(r rune) bool { return !unicode.IsLetter(r) }) >= 0 {
		return out
	}
	lower := strings.ToLower(word)
	var cands []string
	switch {
	case strings.HasSuffix(lower, "ies"):
		cands = []string{lower[:len(lower)-3] + "y"}
	case strings.HasSuffix(lower, "ing"):
		cands = []string{lower[:len(lower)-3], lower[:len(lower)-3] + "e"}
	case strings.HasSuffix(lower, "ed"):
		cands = []string{lower[:len(lower)-2], lower[:len(lower)-2] + "e"}
	case strings.HasSuffix(lower, "es"):
		cands = []string{lower[:len(lower)-2], lower[:len(lower)-1]}
	case strings.HasSuffix(lower, "s") && !strings.HasSuffix(lower, "ss"):
		cands = []string{lower[:len(lower)-1]}
	}
	// Reverse direction: a singular query must also find its plural, and
	// a US spelling its UK spelling (retry -> retries, tokeniser ->
	// tokenizer). Prefix matching already covers word -> word+s.
	if len(lower) > 2 && lower[len(lower)-1] == 'y' && !isVowel(lower[len(lower)-2]) {
		cands = append(cands, lower[:len(lower)-1]+"ies")
	}
	// A bare stem must also find its -s, -ing and -ed forms (rank ->
	// ranks/ranking/ranked, restart -> restarts/restarting/restarted).
	// The -ing form drops a silent final e (make -> making).
	if !strings.HasSuffix(lower, "s") {
		cands = append(cands, lower+"s")
	}
	if len(lower) > 2 {
		ing := lower + "ing"
		if strings.HasSuffix(lower, "e") {
			ing = lower[:len(lower)-1] + "ing"
		}
		cands = append(cands, ing, lower+"ed")
	}
	// US/UK spelling only at the end of the word: tokeniser/tokenizer.
	// A blanket s<->z swap would corrupt ordinary words like restart.
	switch {
	case strings.HasSuffix(lower, "iser"):
		cands = append(cands, lower[:len(lower)-4]+"izer")
	case strings.HasSuffix(lower, "izer"):
		cands = append(cands, lower[:len(lower)-4]+"iser")
	case strings.HasSuffix(lower, "ise"):
		cands = append(cands, lower[:len(lower)-3]+"ize")
	case strings.HasSuffix(lower, "ize"):
		cands = append(cands, lower[:len(lower)-3]+"ise")
	}
	for _, c := range cands {
		if c == "" || c == lower {
			continue
		}
		// Preserve the query's case style for the first letter only when
		// the word was capitalized; FTS5 matching is case-insensitive,
		// so the form is only for readability of the generated query.
		variant := c
		if word[:1] != strings.ToLower(word[:1]) {
			variant = strings.ToUpper(c[:1]) + c[1:]
		}
		found := false
		for _, v := range out {
			if strings.EqualFold(v, variant) {
				found = true
				break
			}
		}
		if !found {
			out = append(out, variant)
		}
	}
	return out
}

// runeFloor returns the start of the rune at or before i.
func runeFloor(s string, i int) int {
	if i >= len(s) {
		return len(s)
	}
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return i
}

// runeCeil returns the start of the rune at or after i, so a slice ending there
// never cuts a multi-byte character in half.
func runeCeil(s string, i int) int {
	if i >= len(s) {
		return len(s)
	}
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return i
}

func makeSnippet(text, term string) string {
	lower := strings.ToLower(text)
	lowerTerm := strings.ToLower(term)
	lowerIdx := strings.Index(lower, lowerTerm)
	if lowerIdx < 0 {
		if len(text) > 120 {
			return text[:runeFloor(text, 120)] + "..."
		}
		return text
	}
	idx := len(text)
	lowerPos := 0
	for i, r := range text {
		if lowerPos >= lowerIdx {
			idx = i
			break
		}
		lowerPos += len(strings.ToLower(string(r)))
	}
	start := runeFloor(text, max(idx-60, 0))
	end := runeCeil(text, min(idx+len(term)+60, len(text)))
	snippet := text[start:end]
	if start > 0 {
		snippet = "..." + snippet
	}
	if end < len(text) {
		snippet += "..."
	}
	return snippet
}
