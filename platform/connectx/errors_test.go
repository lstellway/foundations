package connectx

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"

	"github.com/lstellway/foundations/platform/errs"
)

func TestToConnect(t *testing.T) {
	tests := []struct {
		name    string
		err     error
		code    connect.Code
		message string
	}{
		{"typed", errs.New(errs.NotFound, "project missing"), connect.CodeNotFound, "project missing"},
		{"plain error is hidden", errors.New("disk on fire"), connect.CodeInternal, "internal error"},
		{"canceled", context.Canceled, connect.CodeCanceled, "request canceled"},
		{"connect error passes through", connect.NewError(connect.CodeUnavailable, errors.New("down")), connect.CodeUnavailable, "down"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var ce *connect.Error
			if !errors.As(toConnect(t.Context(), "/test", tt.err), &ce) {
				t.Fatal("not a *connect.Error")
			}
			if ce.Code() != tt.code || ce.Message() != tt.message {
				t.Errorf("got %v %q, want %v %q", ce.Code(), ce.Message(), tt.code, tt.message)
			}
		})
	}
}

func TestEveryCodeIsMapped(t *testing.T) {
	for code := errs.Internal; code <= errs.ResourceExhausted; code++ {
		if _, ok := connectCodes[code]; !ok {
			t.Errorf("errs code %v has no Connect mapping", code)
		}
	}
}
