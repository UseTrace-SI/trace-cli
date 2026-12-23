package cli

import (
	"bytes"
	"fmt"
	"testing"
)

func TestTerminalOutputDropsControlSequencesOfRecordedText(t *testing.T) {
	var screen bytes.Buffer
	out := terminalOutput{&screen}
	prompt := "copy\x1b]52;c;ZXZpbA==\x07 \x1b[2J\x1b[31mred\x1b[0m é 漢\r\n\tend"
	if n, err := fmt.Fprint(out, prompt); err != nil || n != len(prompt) {
		t.Fatal(n, err)
	}
	if got, want := screen.String(), "copy \x1b[31mred\x1b[0m é 漢\n\tend"; got != want {
		t.Errorf("printed %q, want %q", got, want)
	}
	if childOutput(out) != &screen || childOutput(&screen) != &screen {
		t.Error("a started program must get the terminal itself")
	}
}
