// Package errs is the error model shared by every app and every layer.
//
// The API layer returns *Error values to say what went wrong in terms a caller
// can act on. Each protocol adapter maps Code to its own form (a gRPC code, an
// HTTP status, an MCP tool error), so the API layer never needs to know which
// protocol is in use.
//
// Any error that is not an *Error is treated as Internal: its message is
// logged but never shown to callers.
package errs

import (
	"context"
	"errors"
	"fmt"
)

// Code classifies an error. The set mirrors the gRPC status codes that are
// useful to application code, which keeps mapping to protocols lossless.
type Code int

const (
	Internal Code = iota
	InvalidArgument
	NotFound
	AlreadyExists
	FailedPrecondition
	Aborted
	PermissionDenied
	Unauthenticated
	Canceled
	DeadlineExceeded
	// ResourceExhausted means the caller made too many requests, such as
	// sign-in attempts, and should wait before trying again. Keep it last:
	// tests loop up to it.
	ResourceExhausted
)

var codeNames = map[Code]string{
	Internal:           "internal",
	InvalidArgument:    "invalid_argument",
	NotFound:           "not_found",
	AlreadyExists:      "already_exists",
	FailedPrecondition: "failed_precondition",
	Aborted:            "aborted",
	PermissionDenied:   "permission_denied",
	Unauthenticated:    "unauthenticated",
	Canceled:           "canceled",
	DeadlineExceeded:   "deadline_exceeded",
	ResourceExhausted:  "resource_exhausted",
}

func (c Code) String() string {
	if name, ok := codeNames[c]; ok {
		return name
	}
	return fmt.Sprintf("code(%d)", int(c))
}

// Error is an error that is safe to show to callers.
type Error struct {
	Code Code
	// Message is shown to callers. Keep it free of internal details.
	Message string
	cause   error
}

// New returns an *Error with a caller-facing message.
func New(code Code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Wrap is New with an underlying cause, kept for errors.Is/As and logging
// but never shown to callers.
func Wrap(code Code, cause error, format string, args ...any) *Error {
	e := New(code, format, args...)
	e.cause = cause
	return e
}

func (e *Error) Error() string {
	if e.cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.cause)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *Error) Unwrap() error { return e.cause }

// CodeOf reports the Code for any error. Context cancellation and deadline
// errors map to Canceled and DeadlineExceeded; other plain errors are Internal.
func CodeOf(err error) Code {
	var e *Error
	switch {
	case errors.As(err, &e):
		return e.Code
	case errors.Is(err, context.Canceled):
		return Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return DeadlineExceeded
	default:
		return Internal
	}
}

// Public returns the code and the message that may be shown to a caller.
// Internal errors get a generic message so details never leak.
func Public(err error) (Code, string) {
	var e *Error
	if errors.As(err, &e) && e.Code != Internal {
		return e.Code, e.Message
	}
	code := CodeOf(err)
	switch code {
	case Canceled:
		return code, "request canceled"
	case DeadlineExceeded:
		return code, "deadline exceeded"
	default:
		return Internal, "internal error"
	}
}
