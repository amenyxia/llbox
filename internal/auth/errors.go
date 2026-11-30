package auth

import (
	"errors"
	"fmt"
	"time"
)

// Sentinel errors returned by the auth service.
var (
	ErrNotFound           = errors.New("not found")
	ErrConflict           = errors.New("already exists")
	ErrForbidden          = errors.New("forbidden")
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrSetupNotNeeded     = errors.New("setup already completed")
	ErrLastOwner          = errors.New("cannot remove, demote or disable the last enabled owner")
)

// ValidationError reports a bad input field.
type ValidationError struct{ Field, Message string }

func (e *ValidationError) Error() string { return e.Field + ": " + e.Message }

// LockedError is returned while the limiter is blocking an attempt.
type LockedError struct{ RetryAfter time.Duration }

func (e *LockedError) Error() string {
	return fmt.Sprintf("too many failed attempts; retry in %s", e.RetryAfter.Round(time.Second))
}
