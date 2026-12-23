package cli

import (
	"io"

	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

// terminalOutput prints to a terminal. Prompts, tool output and file names
// were written by somebody else, and a terminal obeys the control sequences
// in them, so only color and style sequences pass. Output that goes to a file
// or another program stays as it was recorded.
type terminalOutput struct{ w io.Writer }

func (t terminalOutput) Write(p []byte) (int, error) {
	if _, err := io.WriteString(t.w, textutil.Styled(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// childOutput is the output for a program that Trace starts. It needs the
// terminal itself, to know that it has one and to control it.
func childOutput(w io.Writer) io.Writer {
	if t, ok := w.(terminalOutput); ok {
		return t.w
	}
	return w
}
