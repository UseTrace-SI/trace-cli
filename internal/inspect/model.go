// Package inspect owns each read-only Trace session. Only these view models
// cross the desktop bridge. Paths are names within the selected repository.
package inspect

type Project struct {
	Name          string   `json:"name"`
	Files         []string `json:"files"`
	Review        bool     `json:"review"`
	Commit        string   `json:"commit,omitempty"`
	Trust         string   `json:"trust_commit,omitempty"`
	TrustProblems int      `json:"trust_problems,omitempty"`
	Skipped       int      `json:"skipped,omitempty"`
}

type Source struct {
	Path  string `json:"path"`
	Lines []Line `json:"lines"`
	Total int    `json:"total"`
	Edits []Edit `json:"edits"`
	More  bool   `json:"more_edits"`
}

type Edit struct {
	Step        int64  `json:"step"`
	Agent       string `json:"agent"`
	Request     string `json:"request"`
	Interrupted bool   `json:"interrupted"`
}

type Line struct {
	Number     int      `json:"number"`
	Text       string   `json:"text"`
	Kind       string   `json:"kind"`
	Step       int64    `json:"step,omitempty"`
	Agent      string   `json:"agent,omitempty"`
	Model      string   `json:"model,omitempty"`
	Request    string   `json:"request,omitempty"`
	Confidence string   `json:"confidence"`
	Message    string   `json:"message,omitempty"`
	Commit     string   `json:"commit,omitempty"`
	Origin     string   `json:"origin_commit,omitempty"`
	Rewrites   []string `json:"rewrites,omitempty"`
	Note       *Note    `json:"note,omitempty"`
}

type Note struct {
	Contributor string `json:"contributor"`
	Signature   string `json:"signature"`
	Signer      string `json:"signer,omitempty"`
	Turn        string `json:"turn,omitempty"`
	CarriedFrom string `json:"carried_from,omitempty"`
	Inferred    bool   `json:"inferred"`
}

type Preview struct {
	Status      string `json:"status"`
	Action      string `json:"action,omitempty"`
	Removed     int    `json:"removed"`
	Restored    int    `json:"restored"`
	Adjacent    bool   `json:"adjacent"`
	Inferred    bool   `json:"inferred"`
	ModeChanged bool   `json:"mode_changed"`
	Patch       string `json:"patch,omitempty"`
	Partial     bool   `json:"partial"`
}

// A handoff is explicitly requested. Send neither the full conversation
// nor suggested shell commands back to the webview.
type Brief struct {
	Agent     string   `json:"agent"`
	Goal      string   `json:"goal"`
	LastReply string   `json:"last_reply"`
	Turns     []Turn   `json:"turns"`
	Open      []string `json:"open_items"`
}
type Turn struct {
	Step    int64    `json:"step"`
	At      int64    `json:"at"`
	Request string   `json:"request"`
	Paths   []string `json:"paths"`
}

type Recall struct {
	Protocol int      `json:"protocol"`
	Status   string   `json:"status"`
	Memories []Memory `json:"memories"`
}
type Memory struct {
	Content  string   `json:"content"`
	Scope    string   `json:"scope"`
	Source   string   `json:"source"`
	Created  int64    `json:"created_at"`
	Warnings []string `json:"poison_warnings,omitempty"`
}
type Impact struct {
	Protocol  int         `json:"protocol"`
	Changed   []Change    `json:"changed"`
	Tests     []Candidate `json:"tests"`
	Freshness Freshness   `json:"freshness"`
	Truncated bool        `json:"truncated"`
}
type Freshness struct {
	State   string `json:"state"`
	Changed int    `json:"changed_files"`
	Added   int    `json:"added_files"`
	Removed int    `json:"removed_files"`
}
type Change struct {
	Name        string   `json:"name"`
	Kind        string   `json:"kind"`
	Line        int      `json:"line"`
	CallerCount int      `json:"caller_count"`
	Callers     []Caller `json:"callers"`
	Unknown     int      `json:"unknown_calls"`
	Tests       []Link   `json:"tests"`
	More        bool     `json:"more"`
}
type Caller struct {
	Name     string `json:"name"`
	File     string `json:"file"`
	Line     int    `json:"line"`
	Evidence string `json:"evidence"`
}
type Link struct {
	Test     string `json:"test"`
	How      string `json:"how"`
	Evidence string `json:"evidence"`
}
type Candidate struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	File   string `json:"file"`
	Line   int    `json:"line"`
	Runner string `json:"runner"`
}
