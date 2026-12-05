package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/review"
)

func TestCommittedReviewSectionsPreserveCoordinatesAndRedactWholeBlobs(t *testing.T) {
	start := "preamble\n<private>\n" + strings.Repeat("unchanged private line\n", 20)
	end := strings.Repeat("unchanged private line\n", 20) + "</private>\n" + strings.Repeat("separator\n", 12)
	r := newRewriteRepo(t, map[string]string{"large.txt": start + "base-hidden-sentinel\n" + end})
	var head strings.Builder
	head.WriteString(start + "head-hidden-sentinel\n" + end)
	for i := range 500 {
		fmt.Fprintf(&head, "visible data row %03d %s\n", i, strings.Repeat("body ", 35))
	}
	head.WriteString(strings.Repeat("oversized-literal-", 3500))
	r.write("large.txt", head.String())
	r.git("commit", "-qam", "large single-file change")
	r.write("large.txt", "dirty checkout sentinel\n")
	args := []string{"--rev", "HEAD^...HEAD", "--file", "large.txt"}
	out, err := runReview(t, r.root, true, append(append([]string{}, args...), "--list-sections")...)
	var catalog reviewSectionCatalog
	if err != nil || json.Unmarshal([]byte(out), &catalog) != nil || catalog.Path != "large.txt" || len(catalog.Sections) < 3 {
		t.Fatalf("could not list sections: %v %s", err, out)
	}
	var selected reviewSectionEntry
	blocked, hidden := false, false
	added := 0
	for _, part := range catalog.Sections {
		flags := append(append([]string{}, args...), "--section-id", part.ID, "--no-launch")
		out, err = runReview(t, r.root, true, flags...)
		if part.PatchSize == 0 {
			if err == nil || !strings.Contains(err.Error(), "line in this section exceeds") {
				t.Fatalf("unreviewable line was accepted: %v %s", err, out)
			}
			blocked = true
			continue
		}
		var plan reviewReport
		if err != nil || json.Unmarshal([]byte(out), &plan) != nil ||
			plan.Section == nil || *plan.Section != part.LineScope || plan.Preview == nil || !plan.Preview.DiffParsed {
			t.Fatalf("wrong selected section: %v %s", err, out)
		}
		patch := plan.Preview.Sections[len(plan.Preview.Sections)-1].Text
		if len(patch) > review.MaxReviewSectionBytes+1 || strings.Contains(patch, "hidden-sentinel") ||
			strings.Contains(patch, "dirty checkout sentinel") || strings.Contains(patch, "oversized-literal") {
			t.Fatalf("section contained data outside the authorized lines: %s", patch)
		}
		if part.NewStart <= 23 && part.NewStart+part.NewCount > 23 {
			hidden = true
			if !strings.Contains(patch, "@@ -20,7 +20,7 @@") {
				t.Fatalf("masked section moved its Git coordinates: %s", patch)
			}
		}
		if strings.Contains(patch, "visible data row 300") {
			selected = part
		}
		added += plan.Preview.Files[0].Stats.Added
	}
	if !hidden || !blocked || selected.ID == "" || added != 501 {
		t.Fatalf("sections lost changes or failed to isolate the oversized line: hidden=%t blocked=%t added=%d", hidden, blocked, added)
	}
	inside := selected.NewStart
	last := inside + selected.NewCount - 1
	installReviewStubs(t, map[string]string{
		"codex.reviewer": fmt.Sprintf(`{"findings":[{"file":"large.txt","start_line":%d,"end_line":%d,"title":"Visible finding"},{"file":"large.txt","start_line":2,"title":"Outside section"}]}`, inside, last+30),
	})
	flags := append(append([]string{}, args...), "--section-id", selected.ID, "--agent", "codex", "--structured")
	out, err = runReview(t, r.root, true, flags...)
	var report reviewReport
	if err != nil || json.Unmarshal([]byte(out), &report) != nil || report.Findings == nil || len(*report.Findings) != 1 ||
		(*report.Findings)[0].Title != "Visible finding" || (*report.Findings)[0].StartLine != inside || (*report.Findings)[0].EndLine != last {
		t.Fatalf("findings were not constrained to the displayed head lines: %v %s", err, out)
	}
	r.git("commit", "-qam", "advance reviewed head")
	if out, err = runReview(t, r.root, true, flags...); err == nil || !strings.Contains(err.Error(), "select again") || out != "" {
		t.Fatalf("stale section ID was accepted: %v %s", err, out)
	}
}
