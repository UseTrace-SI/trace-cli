package cli

import (
	"slices"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/review"
)

const maxReviewPreviewFiles = 128
const maxReviewPreviewPathBytes = 32 << 10
const maxReviewSourceTargets = 64
const maxReviewSourceTargetBytes = 16 << 10

type reviewPreview struct {
	Version  int                    `json:"version"`
	Sections []reviewPreviewSection `json:"sections"`
	Files    []reviewPreviewFile    `json:"files"`
	// FileCount includes reviewed paths omitted from the bounded Files list.
	FileCount         int                  `json:"file_count"`
	DiffParsed        bool                 `json:"diff_parsed"`
	SourceTargets     []reviewSourceTarget `json:"source_targets,omitempty"`
	sourceTargetBytes int
}

type reviewPreviewSection struct {
	Kind string `json:"kind"`
	Line int    `json:"line"` // One-based location in each planned reviewer's prompt.
	Text string `json:"text"`
}

type reviewPreviewFile struct {
	Path  string              `json:"path"` // A redacted display string, not an openable path.
	Stats *reviewPreviewStats `json:"stats,omitempty"`
}

type reviewPreviewStats struct {
	Added   int  `json:"added"`
	Removed int  `json:"removed"`
	Binary  bool `json:"binary"`
	Deleted bool `json:"deleted"`
}

func reviewDisplayPath(file string, redactor redact.Redactor) string {
	return strings.ToValidUTF8(redactor.Text(file), "�")
}

func newReviewPreview(files []review.FileDiff, parsed bool, redactor redact.Redactor) *reviewPreview {
	p := &reviewPreview{Version: 1, Files: []reviewPreviewFile{}, FileCount: len(files), DiffParsed: parsed}
	remaining := maxReviewPreviewPathBytes
	for _, file := range files {
		path := reviewDisplayPath(file.Path, redactor)
		if len(p.Files) == maxReviewPreviewFiles || len(path) > remaining {
			break
		}
		entry := reviewPreviewFile{Path: path}
		if parsed {
			entry.Stats = &reviewPreviewStats{Added: file.Additions(), Removed: file.Deletions(), Binary: file.Binary, Deleted: file.Deleted}
		}
		remaining -= len(path)
		p.Files = append(p.Files, entry)
	}
	return p
}

func (p *reviewPreview) addSourceTarget(target reviewSourceTarget, excluded func(string) bool, redactor redact.Redactor) {
	file := target.Path
	if p == nil || len(p.SourceTargets) >= maxReviewSourceTargets || p.sourceTargetBytes+len(file) > maxReviewSourceTargetBytes ||
		target.Line < 1 || target.Line > 1<<20 || !validReviewSourcePath(file) || excluded(file) || redactor.Text(file) != file {
		return
	}
	if slices.ContainsFunc(p.SourceTargets, func(existing reviewSourceTarget) bool {
		return existing.Side == target.Side && existing.Path == file && existing.Line == target.Line
	}) {
		return
	}
	p.SourceTargets = append(p.SourceTargets, target)
	p.sourceTargetBytes += len(file)
}

func reviewPromptLine(prefix string) int {
	// Editors count CRLF as one line break and also recognize bare CR.
	return 1 + strings.Count(prefix, "\n") + strings.Count(prefix, "\r") - strings.Count(prefix, "\r\n")
}
