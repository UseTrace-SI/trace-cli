package syncclient

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// RemoteError wraps an HTTP error returned by the sync server so callers can
// distinguish status codes (such as 413 Payload Too Large) while keeping
// human-readable error messages intact.
type RemoteError struct {
	StatusCode int
	Code       string
	Message    string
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
	case "project_deleting":
		msg = "hosted project is being deleted; reconnect only after cleanup finishes"
	case "connection_access_denied", "personal_connection_required":
		msg = "dashboard connection expired or revoked; run trace connect again"
	}
	return &RemoteError{StatusCode: response.StatusCode, Code: body.Code, Message: msg}
}
