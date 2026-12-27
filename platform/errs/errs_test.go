package errs

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestCodeOf(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want Code
	}{
		{"typed", New(NotFound, "missing"), NotFound},
		{"wrapped typed", fmt.Errorf("context: %w", New(Aborted, "conflict")), Aborted},
		{"canceled", fmt.Errorf("op: %w", context.Canceled), Canceled},
		{"deadline", context.DeadlineExceeded, DeadlineExceeded},
		{"plain", errors.New("boom"), Internal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CodeOf(tt.err); got != tt.want {
				t.Errorf("CodeOf() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPublicHidesInternalDetails(t *testing.T) {
	for _, err := range []error{
		errors.New("db password is hunter2"),
		Wrap(Internal, errors.New("db password is hunter2"), "secret detail"),
	} {
		code, msg := Public(err)
		if code != Internal || msg != "internal error" {
			t.Errorf("Public(%v) = %v, %q; want internal, generic message", err, code, msg)
		}
	}
}

func TestPublicKeepsCallerMessage(t *testing.T) {
	err := Wrap(NotFound, errors.New("sql: no rows"), "project %q not found", "projects/1")
	code, msg := Public(err)
	if code != NotFound || msg != `project "projects/1" not found` {
		t.Errorf("Public() = %v, %q", code, msg)
	}
	if !errors.Is(err, err.Unwrap()) {
		t.Error("cause not reachable through errors.Is")
	}
}
