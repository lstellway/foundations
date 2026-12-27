package mcpx

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lstellway/foundations/platform/auth"
	"github.com/lstellway/foundations/platform/errs"
)

// callerKey is where TokenVerifier keeps the auth.Caller in an MCP
// TokenInfo, for AddMethod to hand to the API layer.
const callerKey = "foundations/caller"

// RequireAuth wraps an MCP handler so that every request must carry a bearer
// token that a accepts. Requests without one get HTTP 401, as MCP clients
// expect. Each MCP session is tied to the user who opened it, so another
// user's token cannot use it.
//
// MCP tool calls do not run with the HTTP request's context, so the auth
// middleware that serves the other protocols cannot reach them; this is
// the MCP equivalent.
func RequireAuth(a auth.Authenticator, h http.Handler) http.Handler {
	return mcpauth.RequireBearerToken(TokenVerifier(a), &mcpauth.RequireBearerTokenOptions{
		AllowMissingExpiration: true, // API keys need not expire.
	})(h)
}

// TokenVerifier checks MCP bearer tokens with a.
func TokenVerifier(a auth.Authenticator) mcpauth.TokenVerifier {
	return func(ctx context.Context, token string, _ *http.Request) (*mcpauth.TokenInfo, error) {
		caller, err := a.Authenticate(ctx, token)
		if err != nil {
			code, msg := errs.Public(err)
			if code == errs.Unauthenticated {
				return nil, fmt.Errorf("%w: %s", mcpauth.ErrInvalidToken, msg)
			}
			// The SDK shows this error to the client: keep details out.
			slog.ErrorContext(ctx, "authenticate MCP request", "error", err)
			return nil, errors.New(msg)
		}
		return &mcpauth.TokenInfo{
			UserID: caller.User,
			Extra:  map[string]any{callerKey: caller},
		}, nil
	}
}

// callerContext returns ctx carrying the caller that TokenVerifier found
// for the request, if any.
func callerContext(ctx context.Context, call *mcp.CallToolRequest) context.Context {
	if call.Extra == nil || call.Extra.TokenInfo == nil {
		return ctx
	}
	if caller, ok := call.Extra.TokenInfo.Extra[callerKey].(auth.Caller); ok {
		return auth.NewContext(ctx, caller)
	}
	return ctx
}
