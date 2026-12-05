package review

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const MaxReviewSectionBytes = 48 << 10
const MaxReviewSections = 4096

// SectionRange uses unified diff coordinates. A side with zero lines points
// to the preceding line, including zero at the start of a file.
type SectionRange struct {
	OldStart int `json:"old_start"`
	OldCount int `json:"old_count"`
	NewStart int `json:"new_start"`
	NewCount int `json:"new_count"`
}

type PatchSection struct {
	SectionRange
	Patch string // already redacted; empty if a source line would not fit
}

// LineScope identifies the single section covered by a review.
type LineScope struct {
	SectionRange
	Number int `json:"number"`
	Total  int `json:"total"`
}

func (r LineScope) Summary() string {
	return fmt.Sprintf("File section %d of %d (base %d,%d and head %d,%d in Git diff coordinates).",
		r.Number, r.Total, r.OldStart, r.OldCount, r.NewStart, r.NewCount)
}

// Constrain anchors findings only to lines visible in the selected section.
func (r LineScope) Constrain(findings []Finding, file string) []Finding {
	inScope := findings[:0]
	last := r.NewStart + r.NewCount - 1
	for _, finding := range findings {
		if finding.File != file {
			continue
		}
		if finding.StartLine != 0 {
			if r.NewCount == 0 || finding.StartLine < r.NewStart || finding.StartLine > last {
				continue
			}
			finding.EndLine = min(finding.EndLine, last)
		}
		inScope = append(inScope, finding)
	}
	return inScope
}

var fullHunkHeader = regexp.MustCompile(`^@@ -([0-9]+)(?:,([0-9]+))? \+([0-9]+)(?:,([0-9]+))? @@(?: .*)?$`)
var errSectionPatch = errors.New("cannot divide Git patch into reviewable text sections")

// SectionPatchHeader extracts the file header and both full blob IDs supplied
// by git diff --full-index. The caller can load and redact whole source blobs
// before taking any excerpts.
func SectionPatchHeader(patch string) (header, oldID, newID string, err error) {
	at := strings.Index(patch, "\n@@ ")
	if at < 0 || !strings.HasPrefix(patch, "diff --git ") || strings.Count(patch, "\ndiff --git ") != 0 {
		return "", "", "", errSectionPatch
	}
	header = patch[:at+1]
	for line := range strings.SplitSeq(header, "\n") {
		if index, ok := strings.CutPrefix(line, "index "); ok {
			ids, _, _ := strings.Cut(index, " ")
			oldID, newID, _ = strings.Cut(ids, "..")
			break
		}
	}
	if oldID == "" || newID == "" {
		return "", "", "", errSectionPatch
	}
	return header, oldID, newID, nil
}

// SplitReviewPatch reconstructs bounded fragments of a single Git diff.
// Raw lines verify its coordinates, while displayed lines always come from
// the fully redacted blobs. A section never exposes a piece of a private
// block just because its opening or closing line fell elsewhere in the diff.
func SplitReviewPatch(body, header, old, head, maskedOld, maskedHead string) ([]PatchSection, error) {
	oldRaw, oldMasked, err := sectionSourceLines(old, maskedOld)
	if err != nil {
		return nil, err
	}
	newRaw, newMasked, err := sectionSourceLines(head, maskedHead)
	if err != nil {
		return nil, err
	}
	budget := MaxReviewSectionBytes - len(header) - 128
	if budget <= 0 {
		return nil, errSectionPatch
	}
	var sections []PatchSection
	for body != "" {
		line, rest, ok := strings.Cut(body, "\n")
		if !ok {
			return nil, errSectionPatch
		}
		hunk, ok := sectionHunk(line)
		if !ok {
			return nil, errSectionPatch
		}
		body = rest
		oldLine, newLine := sectionCursor(hunk.OldStart, hunk.OldCount), sectionCursor(hunk.NewStart, hunk.NewCount)
		oldLeft, newLeft := hunk.OldCount, hunk.NewCount
		var chunk strings.Builder
		var content SectionRange
		rows := 0
		push := func(blocked bool) error {
			if len(sections) == MaxReviewSections {
				return fmt.Errorf("file exceeds %d review sections", MaxReviewSections)
			}
			content.OldStart = sectionStart(content.OldStart, content.OldCount)
			content.NewStart = sectionStart(content.NewStart, content.NewCount)
			section := PatchSection{SectionRange: content}
			if !blocked {
				section.Patch = fmt.Sprintf("%s@@ -%d,%d +%d,%d @@\n%s", header, content.OldStart, content.OldCount,
					content.NewStart, content.NewCount, chunk.String())
			}
			sections = append(sections, section)
			chunk.Reset()
			content = SectionRange{}
			rows = 0
			return nil
		}
		for oldLeft+newLeft != 0 {
			line, body, ok = strings.Cut(body, "\n")
			if !ok || len(line) == 0 || !strings.ContainsRune(" +-", rune(line[0])) {
				return nil, errSectionPatch
			}
			oldSide, newSide := line[0] != '+', line[0] != '-'
			var oldText, newText string
			if oldSide {
				if oldLeft == 0 || oldLine < 1 || oldLine > len(oldRaw) || oldRaw[oldLine-1] != line[1:] {
					return nil, errSectionPatch
				}
				oldText = oldMasked[oldLine-1]
			}
			if newSide {
				if newLeft == 0 || newLine < 1 || newLine > len(newRaw) || newRaw[newLine-1] != line[1:] {
					return nil, errSectionPatch
				}
				newText = newMasked[newLine-1]
			}
			text := newText
			if !newSide {
				text = oldText
			} else if oldSide && oldText != newText {
				text = "[redacted context]"
			}
			marker := ""
			if suffix, found := strings.CutPrefix(body, "\\ No newline at end of file\n"); found {
				marker = "\\ No newline at end of file\n"
				body = suffix
			}
			bytes := 2 + len(text) + len(marker)
			if rows > 0 && (rows == 256 || chunk.Len()+bytes > budget) {
				if err := push(false); err != nil {
					return nil, err
				}
			}
			if rows == 0 {
				content.OldStart, content.NewStart = oldLine, newLine
			}
			if oldSide {
				oldLine++
				oldLeft--
				content.OldCount++
			}
			if newSide {
				newLine++
				newLeft--
				content.NewCount++
			}
			rows++
			if bytes > budget {
				if err := push(true); err != nil {
					return nil, err
				}
			} else {
				chunk.WriteByte(line[0])
				chunk.WriteString(text)
				chunk.WriteByte('\n')
				chunk.WriteString(marker)
			}
		}
		if rows > 0 {
			if err := push(false); err != nil {
				return nil, err
			}
		}
	}
	return sections, nil
}

func sectionSourceLines(raw, masked string) ([]string, []string, error) {
	if strings.Count(raw, "\n") > 500000 || strings.Count(raw, "\n") != strings.Count(masked, "\n") {
		return nil, nil, fmt.Errorf("source exceeds the review line budget or redaction changed its line count")
	}
	if raw == "" {
		return nil, nil, nil
	}
	rawLines, maskedLines := strings.Split(raw, "\n"), strings.Split(masked, "\n")
	if strings.HasSuffix(raw, "\n") {
		rawLines, maskedLines = rawLines[:len(rawLines)-1], maskedLines[:len(maskedLines)-1]
	}
	return rawLines, maskedLines, nil
}

func sectionHunk(line string) (SectionRange, bool) {
	match := fullHunkHeader.FindStringSubmatch(line)
	if match == nil {
		return SectionRange{}, false
	}
	values := [4]int{}
	for n, value := range match[1:] {
		if value == "" {
			values[n] = 1
			continue
		}
		i, err := strconv.Atoi(value)
		if err != nil || i > 500001 {
			return SectionRange{}, false
		}
		values[n] = i
	}
	return SectionRange{values[0], values[1], values[2], values[3]}, values[1]+values[3] > 0
}

func sectionCursor(start, count int) int {
	if count == 0 {
		return start + 1
	}
	return start
}

func sectionStart(cursor, count int) int {
	if count == 0 {
		return cursor - 1
	}
	return cursor
}
