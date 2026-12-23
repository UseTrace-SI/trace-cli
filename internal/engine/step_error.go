package engine

import (
	"database/sql"
	"errors"
	"fmt"
)

// missingStep says that the history has no step of this number. It still
// matches sql.ErrNoRows, which it stands for.
type missingStep int64

func (s missingStep) Error() string {
	return fmt.Sprintf("step %d not found; list steps with `trace log`", int64(s))
}

func (s missingStep) Is(target error) bool { return target == sql.ErrNoRows }

// StepError explains why a step could not be read.
func StepError(step int64, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return missingStep(step)
	}
	return fmt.Errorf("finding step %d: %w", step, err)
}
