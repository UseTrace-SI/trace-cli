package engine

import (
	"database/sql"
	"errors"
	"testing"
)

func TestStepError(t *testing.T) {
	missing := StepError(7, sql.ErrNoRows)
	if missing.Error() != "step 7 not found; list steps with `trace log`" || !errors.Is(missing, sql.ErrNoRows) {
		t.Errorf("missing step: %v", missing)
	}
	broken := errors.New("disk I/O error")
	if err := StepError(7, broken); !errors.Is(err, broken) || errors.Is(err, sql.ErrNoRows) || err.Error() != "finding step 7: disk I/O error" {
		t.Errorf("other failure: %v", err)
	}
}
