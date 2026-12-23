package hookcmd

import (
	"strconv"
	"strings"
)

// Bridge fills in the paths of a bridge script that Trace writes.
func Bridge(template, binary, root string) string {
	data := strings.ReplaceAll(template, "__TRACE_BIN__", strconv.Quote(binary))
	return strings.ReplaceAll(data, "__TRACE_ROOT__", strconv.Quote(root))
}

// IsBridge reports whether data is what Bridge made of template, also when
// the Trace executable or the repository was somewhere else then. The lines
// that hold the paths start with binary and root.
func IsBridge(data, template, binary, root string) bool {
	exe, ok := Recorded(data, binary)
	if !ok {
		return false
	}
	dir, ok := Recorded(data, root)
	return ok && data == Bridge(template, exe, dir)
}

// Recorded reads the quoted value of the first line that starts with prefix.
func Recorded(data, prefix string) (string, bool) {
	for line := range strings.Lines(data) {
		if quoted, ok := strings.CutPrefix(line, prefix); ok {
			value, err := strconv.Unquote(strings.TrimSuffix(strings.TrimRight(quoted, "\r\n"), ";"))
			return value, err == nil && value != ""
		}
	}
	return "", false
}
