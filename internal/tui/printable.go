package tui

import (
	"reflect"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/textutil"
	tea "github.com/charmbracelet/bubbletea"
)

// printableMsg removes terminal control sequences from what a message brings
// into the App. Prompts, tool output, diffs and file names were written by
// somebody else, and a terminal obeys what they contain. Keys, mouse events
// and messages of other packages stay as they are.
func printableMsg(msg tea.Msg) tea.Msg {
	v := reflect.ValueOf(msg)
	if v.Kind() != reflect.Struct || v.Type().PkgPath() != reflect.TypeOf(App{}).PkgPath() {
		return msg
	}
	clean := reflect.New(v.Type()).Elem()
	clean.Set(v)
	printableValue(clean)
	return clean.Interface()
}

// printableValue cleans every string v holds. The arguments of a command are
// left alone: it must run as it was previewed.
func printableValue(v reflect.Value) {
	switch v.Kind() {
	case reflect.String:
		if s := v.String(); v.CanSet() && strings.IndexFunc(s, func(r rune) bool { return r < ' ' && r != '\n' && r != '\t' || r >= 0x7f }) >= 0 {
			if clean := textutil.Printable(s); clean != s {
				v.SetString(clean)
			}
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if name := v.Type().Field(i).Name; v.Type().Field(i).IsExported() && !strings.HasSuffix(name, "Args") {
				printableValue(v.Field(i))
			}
		}
	case reflect.Slice, reflect.Array:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return
		}
		for i := 0; i < v.Len(); i++ {
			printableValue(v.Index(i))
		}
	case reflect.Pointer:
		if !v.IsNil() {
			printableValue(v.Elem())
		}
	}
}
