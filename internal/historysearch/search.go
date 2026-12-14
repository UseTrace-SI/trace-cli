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
}

type Hit struct {
	Step    int64  `json:"step"`
	Agent   string `json:"agent"`
	Prompt  string `json:"prompt"`
	Intent  string `json:"intent"`
	Snippet string `json:"snippet,omitempty"`
	Repo    string `json:"repo,omitempty"`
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
	relevance := opt.Rank == "relevance"
	statement := `SELECT k.seq,COALESCE(s.agent,''),COALESCE(t.prompt,''),COALESCE(substr(t.prompt,1,4000),'')
		FROM keyframes k JOIN turns t ON t.id=k.turn_id JOIN sessions s ON s.id=t.session_id WHERE 1=1`
	var params []any
	if query != "" {
		turnMatch := `t.rowid IN (SELECT rowid FROM turn_fts WHERE turn_fts MATCH ?)`
		messageMatch := `t.id IN (SELECT m.turn_id FROM message_fts
			JOIN messages m ON m.rowid=message_fts.rowid WHERE message_fts MATCH ?)`
		switch opt.Scope {
		case "turns":
			if relevance {
				statement = `SELECT k.seq,COALESCE(s.agent,''),COALESCE(t.prompt,''),COALESCE(substr(t.prompt,1,4000),'')
					FROM keyframes k JOIN turns t ON t.id=k.turn_id JOIN sessions s ON s.id=t.session_id
					JOIN turn_fts ON turn_fts.rowid=t.rowid WHERE turn_fts MATCH ?`
				params = append(params, query)
			} else {
				statement += " AND " + turnMatch
				params = append(params, query)
			}
		case "messages":
			if relevance {
				statement = `SELECT k.seq,COALESCE(s.agent,''),COALESCE(t.prompt,''),COALESCE(substr(t.prompt,1,4000),'')
					FROM keyframes k JOIN turns t ON t.id=k.turn_id JOIN sessions s ON s.id=t.session_id
					JOIN messages m ON m.turn_id=t.id JOIN message_fts ON message_fts.rowid=m.rowid
					WHERE message_fts MATCH ?`
				params = append(params, query)
			} else {
				statement += " AND " + messageMatch
				params = append(params, query)
			}
		default:
			statement += " AND (" + turnMatch + " OR " + messageMatch + ")"
			params = append(params, query, query)
		}
	}
	if opt.EditedPath != "" {
		statement += ` AND EXISTS (SELECT 1 FROM ops o WHERE o.turn_id=t.id AND o.path GLOB ?)`
		params = append(params, opt.EditedPath)
	}
	if opt.Before > 0 {
		statement += " AND k.seq<?"
		params = append(params, opt.Before)
	}
	if relevance && query != "" && opt.Scope == "turns" {
		statement += " ORDER BY bm25(turn_fts) LIMIT ?"
	} else if relevance && query != "" && opt.Scope == "messages" {
		statement += " GROUP BY k.seq ORDER BY MIN(bm25(message_fts)) LIMIT ?"
	} else {
		statement += " ORDER BY k.seq DESC LIMIT ?"
	}
	params = append(params, opt.Limit)
	if opt.PromptLimit > 0 {
		statement = strings.ReplaceAll(statement, "COALESCE(t.prompt,'')", fmt.Sprintf("substr(COALESCE(t.prompt,''),1,%d)", opt.PromptLimit))
	}
	rows, err := db.Query(statement, params...)
	if err != nil {
		return nil, fmt.Errorf("searching history: %w", err)
	}
	defer rows.Close()
	hits := make([]Hit, 0)
	for rows.Next() {
		var h Hit
		var head string
		if err := rows.Scan(&h.Step, &h.Agent, &h.Prompt, &head); err != nil {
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
	if opt.Query != "" && !opt.OmitSnippets {
		term := strings.Fields(opt.Query)[0]
		for i := range hits {
			text := hits[i].Prompt
			rows2, err := db.Query(`SELECT COALESCE(t.reasoning,'') FROM turns t JOIN keyframes k ON k.turn_id=t.id WHERE k.seq=?`, hits[i].Step)
			if err == nil {
				for rows2.Next() {
					var r string
					if err := rows2.Scan(&r); err == nil {
						text += " " + r
					}
				}
				rows2.Close()
			}
			hits[i].Snippet = makeSnippet(text, term)
		}
	}
	return hits, nil
}

func terms(query string, fuzzy bool) (string, error) {
	var result []string
	for _, word := range strings.Fields(query) {
		var alternatives []string
		for _, value := range strings.Split(word, "|") {
			if strings.IndexFunc(value, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) < 0 {
				continue
			}
			term := strings.ReplaceAll(value, `"`, `""`)
			if fuzzy {
				term += "*"
			}
			alternatives = append(alternatives, `"`+term+`"`)
		}
		if len(alternatives) == 0 {
			return "", fmt.Errorf("search term %q has no letters or digits", word)
		}
		result = append(result, "("+strings.Join(alternatives, " OR ")+")")
	}
	return strings.Join(result, " AND "), nil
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
