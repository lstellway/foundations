package auth

import "net/http"

// Middleware authenticates each request's Authorization header and passes
// the outcome to next in the request context. It never rejects a request
// itself: the API layer does, through Require, so the error reaches the
// caller in the form its protocol expects.
func Middleware(a Authenticator) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := Authenticate(r.Context(), a, r.Header.Get("Authorization"))
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
