package cli

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestChangelogEntries(t *testing.T) {
	tests := []struct {
		name     string
		content  string
		expected []changelogEntry
	}{
		{
			name: "dated heading uses next line first bullet as summary",
			content: "# Changelog\n" +
				"\n" +
				"## [0.0.2] - 2026-12-15\n" +
				"- First change.\n" +
				"- Second change.\n",
			expected: []changelogEntry{
				{Version: "0.0.2", Date: "2026-12-15", Summary: "First change."},
			},
		},
		{
			name: "unreleased heading without a date is skipped",
			content: "# Changelog\n" +
				"\n" +
				"## [Unreleased]\n" +
				"\n" +
				"- Unreleased change.\n" +
				"\n" +
				"## [0.0.2] - 2026-12-15\n" +
				"- Released change.\n",
			expected: []changelogEntry{
				{Version: "0.0.2", Date: "2026-12-15", Summary: "Released change."},
			},
		},
		{
			name: "heading with no following bullet has empty summary",
			content: "# Changelog\n" +
				"\n" +
				"## [0.0.2] - 2026-12-15\n" +
				"\n" +
				"Prose, not a bullet.\n" +
				"\n" +
				"## [0.0.1] - 2026-12-01\n" +
				"- Earlier change.\n",
			expected: []changelogEntry{
				{Version: "0.0.2", Date: "2026-12-15", Summary: ""},
				{Version: "0.0.1", Date: "2026-12-01", Summary: "Earlier change."},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "CHANGELOG.md"), []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := changelogEntries(root)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.expected) {
				t.Fatalf("changelogEntries() = %+v, want %+v", got, tc.expected)
			}
		})
	}
}
