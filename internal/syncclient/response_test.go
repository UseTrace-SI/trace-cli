package syncclient

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestGitHubRateLimitMessage(t *testing.T) {
	for _, tc := range []struct{ retryAfter, want string }{
		{"90", "try again later (in 2 min)"},
		{"", "try again later"},
	} {
		err := remoteError(&http.Response{
			StatusCode: http.StatusTooManyRequests, Status: "429 Too Many Requests",
			Header: http.Header{"Retry-After": {tc.retryAfter}},
			Body:   io.NopCloser(strings.NewReader(`{"error":"github_rate_limited"}`)),
		})
		var remote *RemoteError
		if !errors.As(err, &remote) || !strings.HasSuffix(remote.Message, tc.want) || !strings.HasPrefix(remote.Message, "GitHub's request limit") {
			t.Fatalf("Retry-After %q: %v", tc.retryAfter, err)
		}
		if tc.retryAfter != "" && remote.RetryAfter != 90*time.Second {
			t.Fatalf("RetryAfter = %v", remote.RetryAfter)
		}
	}
}
