package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/lstellway/foundations/platform/errs"
)

// keys accepts "good" as a read-only key for users/u.
type keys struct{}

func (keys) Authenticate(_ context.Context, token string) (Caller, error) {
	if token == "good" {
		return Caller{User: "users/u", ReadOnly: true}, nil
	}
	return Caller{}, errs.New(errs.Unauthenticated, "invalid API key")
}

func TestRequire(t *testing.T) {
	tests := []struct {
		header string
		want   Caller
		code   errs.Code // Internal means no error.
	}{
		{"Bearer good", Caller{User: "users/u", ReadOnly: true}, errs.Internal},
		{"bearer  good ", Caller{User: "users/u", ReadOnly: true}, errs.Internal},
		{"", Caller{}, errs.Unauthenticated},
		{"Bearer bad", Caller{}, errs.Unauthenticated},
		{"Basic good", Caller{}, errs.Unauthenticated},
		{"Bearer", Caller{}, errs.Unauthenticated},
		{"good", Caller{}, errs.Unauthenticated},
	}
	for _, tt := range tests {
		var got Caller
		var err error
		h := Middleware(keys{})(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			got, err = Require(r.Context())
		}))
		r := httptest.NewRequest("POST", "/", nil)
		if tt.header != "" {
			r.Header.Set("Authorization", tt.header)
		}
		h.ServeHTTP(httptest.NewRecorder(), r)

		if tt.code == errs.Internal {
			if err != nil || got != tt.want {
				t.Errorf("%q: Require = %+v, %v; want %+v", tt.header, got, err, tt.want)
			}
		} else if errs.CodeOf(err) != tt.code {
			t.Errorf("%q: error = %v, want %s", tt.header, err, tt.code)
		}
	}
}

func TestNewContext(t *testing.T) {
	got, err := Require(NewContext(t.Context(), SystemCaller))
	if err != nil || got != SystemCaller {
		t.Errorf("Require = %+v, %v; want SystemCaller", got, err)
	}
}
