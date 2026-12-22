package textutil

import "testing"

func TestParseHandoff(t *testing.T) {
	const text = "# Trace handoff\n\nYou are continuing work recorded by Trace in a claude-code session. The working tree is at Trace step 12 (git HEAD 1234). Review the summary below, then continue the task.\n\n" +
		"Source session: 01JFZ3G5Q6R7S8T9VWXYZABCDE\n\n## Original goal\n\nBuild the parser. Then test it.\n\n## Turns (2)\n\n- step 11: Build the parser\n"
	want := Handoff{Step: 12, Session: "01JFZ3G5Q6R7S8T9VWXYZABCDE", Agent: "claude-code", Goal: "Build the parser. Then test it."}
	for _, prompt := range []string{text, "\n" + text, text[:len(text)-1]} {
		if got, ok := ParseHandoff(prompt); !ok || got != want {
			t.Errorf("ParseHandoff = %+v, %t; want %+v", got, ok, want)
		}
	}
	if got, ok := ParseHandoff("# Trace handoff\n\nYou are continuing work recorded by Trace. The working tree is at Trace step 0.\n"); !ok || got != (Handoff{}) {
		t.Errorf("a handoff without a session = %+v, %t", got, ok)
	}
	for _, prompt := range []string{"", "Explain what a Trace handoff is", "# Trace handoff", "# Trace handoff\n\nWrite docs for it", "# Trace handoff context\n\nTrace step 3"} {
		if got, ok := ParseHandoff(prompt); ok {
			t.Errorf("ParseHandoff(%q) = %+v", prompt, got)
		}
	}
	for prompt, want := range map[string]string{
		text: "Continue from step 12: Build the parser.",
		"# Trace handoff\n\nYou are continuing work recorded by Trace. The working tree is at Trace step 0.\n": "Continue from step 0",
	} {
		if got := Intent(prompt); got != want {
			t.Errorf("Intent = %q, want %q", got, want)
		}
	}
}
