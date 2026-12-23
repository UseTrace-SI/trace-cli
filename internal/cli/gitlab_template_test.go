package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// GitLab refuses the whole pipeline when the template is not YAML. A list item
// that starts with a quote ends with it, and an unquoted one holds no ": ".
func TestGitLabTemplateItemsAreYAML(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "ci", "gitlab-trace.yml"))
	if err != nil {
		t.Fatal(err)
	}
	quoted := regexp.MustCompile(`^("(?:[^"\\]|\\.)*"|'(?:[^']|'')*')$`)
	block, items := -1, 0
	for n, line := range strings.Split(string(b), "\n") {
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if strings.TrimSpace(line) == "" || block >= 0 && indent > block {
			continue
		}
		block = -1
		item, ok := strings.CutPrefix(strings.TrimSpace(line), "- ")
		if !ok {
			continue
		}
		items++
		switch {
		case item == "|":
			block = indent
		case strings.HasPrefix(item, "if: "):
			if !quoted.MatchString(strings.TrimPrefix(item, "if: ")) {
				t.Errorf("line %d: %s", n+1, line)
			}
		case strings.HasPrefix(item, `"`) || strings.HasPrefix(item, "'"):
			if !quoted.MatchString(item) {
				t.Errorf("line %d is not one quoted text: %s", n+1, line)
			}
		case strings.Contains(item, ": ") || strings.Contains(item, " #"):
			t.Errorf("line %d needs a block or quotes: %s", n+1, line)
		}
	}
	if items < 8 {
		t.Fatalf("found only %d list items", items)
	}
}
