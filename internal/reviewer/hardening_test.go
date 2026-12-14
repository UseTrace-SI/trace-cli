package reviewer

import "testing"

func TestChatEndpointRejectsRemoteHTTP(t *testing.T) {
	for _, bad := range []string{
		"http://api.openai.com/v1",
		"http://192.168.1.5:8080",
		"http://example.com",
	} {
		if _, err := ChatEndpoint(bad); err == nil {
			t.Fatalf("expected error for non-loopback HTTP endpoint %q", bad)
		}
	}
	for _, good := range []string{
		"https://api.openai.com/v1",
		"http://127.0.0.1:11434",
		"http://localhost:11434",
		"http://[::1]:11434",
	} {
		if _, err := ChatEndpoint(good); err != nil {
			t.Fatalf("expected valid endpoint for %q, got %v", good, err)
		}
	}
	c1, c2 := DefaultClient(), DefaultClient()
	if c1 != c2 {
		t.Fatal("DefaultClient should return a shared client instance")
	}
}
