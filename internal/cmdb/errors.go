package cmdb

import (
	"errors"
	"fmt"
)

// Sentinel errors. The gateway maps them to HTTP statuses:
// ErrValidation → 400, ErrNotFound → 404, ErrRetired → 409, ErrRevConflict → 409, ErrConflict → 409,
// ErrSecretUnavailable → 503.
var (
	ErrValidation        = errors.New("cmdb: validation failed")
	ErrNotFound          = errors.New("cmdb: not found")
	ErrConflict          = errors.New("cmdb: conflict")
	ErrRevConflict       = errors.New("cmdb: revision conflict")
	ErrRetired           = errors.New("cmdb: configuration item is retired")
	ErrSecretUnavailable = errors.New("cmdb: secret unavailable")
)

// revConflictError carries the current revision so the API can return it.
// It matches both ErrRevConflict and ErrConflict through errors.Is.
type revConflictError struct {
	Key     string
	Current int
}

func (e *revConflictError) Error() string {
	return fmt.Sprintf("cmdb: revision conflict on %s (current rev %d)", e.Key, e.Current)
}

func (e *revConflictError) Is(target error) bool {
	return target == ErrRevConflict || target == ErrConflict
}

func isNotFound(err error) bool { return errors.Is(err, ErrNotFound) }

func isConflict(err error) bool { return errors.Is(err, ErrConflict) }

// RevConflictCurrent reports the stored revision carried by a rev-conflict
// error, or 0 when err is not a rev conflict.
func RevConflictCurrent(err error) int {
	var rc *revConflictError
	if errors.As(err, &rc) {
		return rc.Current
	}
	return 0
}
