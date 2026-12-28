package auth

import (
	"context"
	"net/http"
)

// SessionAuthenticator turns a session secret, from a cookie that the
// sign-in pages set, into the Caller it belongs to.
type SessionAuthenticator interface {
	// AuthenticateSession returns the caller secret belongs to, or an
	// errs.Unauthenticated error if the session is not valid.
	AuthenticateSession(ctx context.Context, secret string) (Caller, error)
}

// Option changes what Middleware accepts.
type Option func(*options)

type options struct {
	cookie   string
	sessions SessionAuthenticator
}

// SessionCookie makes Middleware also accept a session secret in the
// cookie named name, from requests without an Authorization header.
// Browsers send cookies along with requests that other sites start, so
// serve such requests behind http.CrossOriginProtection.
func SessionCookie(name string, s SessionAuthenticator) Option {
	return func(o *options) { o.cookie, o.sessions = name, s }
}

// Middleware authenticates each request's Authorization header, or its
// session cookie, and passes the outcome to next in the request context.
// It never rejects a request itself: the API layer does, through Require,
// so the error reaches the caller in the form its protocol expects.
func Middleware(a Authenticator, opts ...Option) func(http.Handler) http.Handler {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			if header := r.Header.Get("Authorization"); header != "" || o.sessions == nil {
				ctx = Authenticate(ctx, a, header)
			} else if c, err := r.Cookie(o.cookie); err == nil && c.Value != "" {
				caller, err := o.sessions.AuthenticateSession(ctx, c.Value)
				if err != nil {
					ctx = context.WithValue(ctx, outcomeKey{}, outcome{err: err})
				} else {
					ctx = NewContext(ctx, caller)
				}
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
