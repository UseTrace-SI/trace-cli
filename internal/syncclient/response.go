package syncclient

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// RemoteError wraps an HTTP error returned by the sync server so callers can
// distinguish status codes (such as 413 Payload Too Large) while keeping
// human-readable error messages intact.
type RemoteError struct {
	StatusCode int
	Code       string
	Message    string
	// RetryAfter is the wait the server asked for, or 0.
	RetryAfter time.Duration
}

func (e *RemoteError) Error() string { return e.Message }

func remoteError(response *http.Response) error {
	var body struct {
		Code string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(response.Body, 8192)).Decode(&body)
	msg := fmt.Sprintf("sync server rejected request: %s", response.Status)
	switch body.Code {
	case "storage_quota_exceeded":
		msg = "hosted storage quota reached; delete a synced project in the dashboard or contact support"
	case "upload_rate_limited":
		msg = "upload rate limited; automatic sync will retry"
	case "github_rate_limited":
		msg = "GitHub's request limit for your account is used up, so access could not be checked; try again later"
	case "daily_upload_limit":
		msg = "this account's daily upload allowance is used; the rest syncs after 00:00 UTC"
	case "write_budget_exhausted":
		msg = "the sync service has reached its daily upload limit; the rest syncs after 00:00 UTC"
	case "project_deleting":
		msg = "hosted project is being deleted; reconnect only after cleanup finishes"
	case "connection_access_denied", "personal_connection_required":
		msg = "dashboard connection expired or revoked; run trace connect again"
	}
	seconds, _ := strconv.Atoi(response.Header.Get("Retry-After"))
	if body.Code == "github_rate_limited" && seconds > 0 {
		msg = fmt.Sprintf("%s (in %d min)", msg, (seconds+59)/60)
	}
	return &RemoteError{StatusCode: response.StatusCode, Code: body.Code, Message: msg, RetryAfter: time.Duration(max(seconds, 0)) * time.Second}
}
