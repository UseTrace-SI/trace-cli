package redact

import (
	"strings"
	"testing"
)

func TestTraceTokenAndUnterminatedPEMRedacted(t *testing.T) {
	r := Redactor{}
	token := "trace_" + strings.Repeat("a", 43)
	got := r.Text("cli token " + token + " end")
	if strings.Contains(got, token) || !strings.Contains(got, "redacted:trace-token") {
		t.Fatalf("trace-token not redacted: %q", got)
	}
	unterminatedPEM := "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQCtruncated"
	gotPEM := r.Text(unterminatedPEM)
	if strings.Contains(gotPEM, "MIIEvQIBADAN") || !strings.Contains(gotPEM, "redacted:private-key") {
		t.Fatalf("unterminated PEM not redacted: %q", gotPEM)
	}
}
