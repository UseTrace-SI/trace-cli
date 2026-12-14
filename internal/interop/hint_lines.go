package interop

import "sort"

// LineHint is a note's attribution for one line. Covered distinguishes a
// conflicting note from the absence of a note at that location.
type LineHint struct {
	// Hint supplies the agreed contributor metadata. The lookup line comes
	// from the caller, since multiple ranges may identify the same owner.
	Hint    *Hint
	Covered bool
}

// HintsForLines returns matches in the requested order. Overlapping ranges
// must agree on the contributor, tool, model and session before they can
// explain a line. A sweep over range boundaries also handles large files
// without visiting every line for every range.
func HintsForLines(db querier, commit, path string, lines []int) ([]LineHint, error) {
	return SourceHintsForLines(db, SourceGitAI, commit, path, lines)
}

// SourceHintsForLines is HintsForLines for source's hints.
func SourceHintsForLines(db querier, source, commit, path string, lines []int) ([]LineHint, error) {
	hints, err := SourceHintsFor(db, source, commit, path)
	if err != nil || len(hints) == 0 || len(lines) == 0 {
		return nil, err
	}
	matches := make([]LineHint, len(lines))
	if len(hints) > MaxHintsPerPath {
		// An older database may have accumulated ranges from several notes.
		// The truncated set cannot prove that a line has a consistent owner.
		for i := range matches {
			matches[i].Covered = true
		}
		return matches, nil
	}
	requested := make([]int, len(lines))
	for i := range requested {
		requested[i] = i
	}
	if !sort.IntsAreSorted(lines) {
		sort.Slice(requested, func(i, j int) bool { return lines[requested[i]] < lines[requested[j]] })
	}
	last := lines[requested[len(requested)-1]]
	type owner struct{ contributor, tool, model, session string }
	type event struct {
		line, delta int
		owner       owner
	}
	events := make([]event, 0, 2*len(hints))
	representative := make(map[owner]*Hint)
	for i := range hints {
		h := &hints[i]
		if h.StartLine < 1 || h.EndLine < h.StartLine || h.StartLine > last {
			continue
		}
		key := owner{h.Contributor, h.Tool, h.Model, h.Session}
		representative[key] = h
		events = append(events, event{h.StartLine, 1, key})
		if h.EndLine < last {
			events = append(events, event{h.EndLine + 1, -1, key})
		}
	}
	sort.Slice(events, func(i, j int) bool { return events[i].line < events[j].line })
	active := map[owner]int{}
	next := 0
	for _, i := range requested {
		for next < len(events) && events[next].line <= lines[i] {
			e := events[next]
			active[e.owner] += e.delta
			if active[e.owner] == 0 {
				delete(active, e.owner)
			}
			next++
		}
		matches[i].Covered = len(active) != 0
		if len(active) == 1 {
			for key := range active {
				if key.session != "" && (key.contributor == "ai" || key.contributor == "human") {
					matches[i].Hint = representative[key]
				}
			}
		}
	}
	return matches, nil
}
