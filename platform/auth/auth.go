// Package auth carries who is calling through a request, whatever protocol it
// arrived by.
//
// Protocol adapters authenticate the request's credentials with an
// Authenticator and store the outcome in the context (Middleware does this
// for HTTP). The API layer then asks for the caller with Require and decides
// what they may do. Adapters never decide whether a call is allowed.
package auth

import (
	"context"
	"strings"

	"github.com/lstellway/foundations/platform/errs"
)

// Caller is who a request acts for.
type Caller struct {
	// User is the user's resource name, "users/{user}". Empty for System.
	User string
	// Credential is the resource name of the credential the request
	// presented: an API key's or a session's. Empty for System.
	Credential string
	// ReadOnly is set when the credential may only read.
	ReadOnly bool
	// System is set for the server's own command-line tools, which act with
	// full rights and are never reachable over the network.
	System bool
}

// SystemCaller is the Caller for the server's own command-line tools.
var SystemCaller = Caller{System: true}

// Me stands for the caller wherever an API takes a user's resource name.
const Me = "users/me"

// ReplaceMe returns name, or the caller's user name if name is Me. It fails
// with errs.FailedPrecondition for a caller who is not a user, such as
// System.
func (c Caller) ReplaceMe(name string) (string, error) {
	if name != Me {
		return name, nil
	}
	if c.User == "" {
		return "", errs.New(errs.FailedPrecondition, "%q needs a user's credentials", Me)
	}
	return c.User, nil
}

// Authenticator turns a bearer token into the Caller it belongs to.
type Authenticator interface {
	// Authenticate returns the caller token belongs to, or an
	// errs.Unauthenticated error if it is not valid.
	Authenticate(ctx context.Context, token string) (Caller, error)
}

type outcome struct {
	caller Caller
	err    error // Why the credentials were rejected, if they were.
}

type outcomeKey struct{}

// NewContext returns ctx carrying caller.
func NewContext(ctx context.Context, caller Caller) context.Context {
	return context.WithValue(ctx, outcomeKey{}, outcome{caller: caller})
}

// Authenticate authenticates the value of an Authorization header and
// returns ctx carrying the outcome for Require. An empty header leaves ctx
// as it is: the request has no caller.
func Authenticate(ctx context.Context, a Authenticator, header string) context.Context {
	if header == "" {
		return ctx
	}
	token, ok := BearerToken(header)
	if !ok {
		return context.WithValue(ctx, outcomeKey{}, outcome{
			err: errs.New(errs.Unauthenticated, `the Authorization header must be "Bearer <API key>"`),
		})
	}
	caller, err := a.Authenticate(ctx, token)
	if err != nil {
		return context.WithValue(ctx, outcomeKey{}, outcome{err: err})
	}
	return NewContext(ctx, caller)
}

// BearerToken returns the token in an Authorization header value of the
// form "Bearer <token>".
func BearerToken(header string) (string, bool) {
	scheme, token, ok := strings.Cut(header, " ")
	token = strings.TrimSpace(token)
	if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" {
		return "", false
	}
	return token, true
}

// Require returns the request's caller, or an errs.Unauthenticated error if
// it has none or its credentials were rejected.
func Require(ctx context.Context) (Caller, error) {
	o, ok := ctx.Value(outcomeKey{}).(outcome)
	switch {
	case !ok:
		return Caller{}, errs.New(errs.Unauthenticated, `sign in required: send an API key in the Authorization header as "Bearer <API key>", or sign in from a browser`)
	case o.err != nil:
		return Caller{}, o.err
	default:
		return o.caller, nil
	}
}
