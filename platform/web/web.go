// Package web is what every app's browser pages share: the layout and
// stylesheet, security headers, the session cookie, and safe redirects.
//
// Pages are a protocol adapter, like Connect and MCP: they read forms, call
// the API layer with the caller that platform/auth found, and render the
// outcome. They never decide what a caller may do. Templates are Go's
// html/template, which escapes everything it inserts; there is no
// JavaScript.
//
// Serve pages and the API behind http.CrossOriginProtection: session
// cookies authenticate both, and browsers send cookies along with requests
// that other sites start.
package web

import (
	"embed"
	"errors"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/lstellway/foundations/platform/errs"
)

//go:embed templates/layout.html
var layout embed.FS

//go:embed static
var static embed.FS

// Site is an app's pages as a whole.
type Site struct {
	// Name is the app's name, shown in every page's header and title.
	Name string
	// URL is the address people reach the app at, such as
	// "https://pm.example.com". With https, cookies are sent only over
	// HTTPS.
	URL *url.URL
	// AddressHeader names the header a reverse proxy puts the client's
	// address in, such as "X-Forwarded-For". Empty means requests come
	// straight from clients.
	AddressHeader string
	// Nav is the app's own links, shown to signed-in people.
	Nav []Link
}

// Link is a link in the page header.
type Link struct {
	Text, Href string
}

// Me is the signed-in person, as the page header shows them.
type Me struct {
	DisplayName string
	Admin       bool
}

// View is what every page template receives.
type View struct {
	Site  *Site
	Title string
	// Me is the signed-in person, or nil.
	Me *Me
	// Error is a message to show above the page's form.
	Error string
	// Notice says that something worked, such as "Your name is saved."
	Notice string
	// Data is the page's own data.
	Data any
}

// Page parses the template files names in fsys, together with the layout
// and Funcs. One file defines "content", and may define "title"; the rest
// hold templates it shares with other pages.
func Page(fsys fs.FS, names ...string) *template.Template {
	t := template.Must(template.New("layout.html").Funcs(Funcs).ParseFS(layout, "templates/layout.html"))
	return template.Must(t.ParseFS(fsys, names...))
}

// Render writes a page with status.
func Render(w http.ResponseWriter, r *http.Request, t *template.Template, status int, v View) {
	if v.Title == "" {
		v.Title = v.Site.Name
	}
	var b strings.Builder
	if err := t.Execute(&b, v); err != nil {
		slog.ErrorContext(r.Context(), "render page", "path", r.URL.Path, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(b.String()))
}

// Status returns the HTTP status and message to show for an error from the
// API layer. Internal errors are logged and get a generic message.
func Status(r *http.Request, err error) (int, string) {
	code, msg := errs.Public(err)
	if code == errs.Internal {
		slog.ErrorContext(r.Context(), "page failed", "path", r.URL.Path, "error", err)
		msg = "Something went wrong. Try again in a moment."
	}
	status, ok := statuses[code]
	if !ok {
		status = http.StatusInternalServerError
	}
	return status, msg
}

var statuses = map[errs.Code]int{
	errs.InvalidArgument:    http.StatusBadRequest,
	errs.NotFound:           http.StatusNotFound,
	errs.AlreadyExists:      http.StatusConflict,
	errs.FailedPrecondition: http.StatusConflict,
	errs.Aborted:            http.StatusConflict,
	errs.PermissionDenied:   http.StatusForbidden,
	errs.Unauthenticated:    http.StatusUnauthorized,
	errs.ResourceExhausted:  http.StatusTooManyRequests,
	errs.Canceled:           499,
	errs.DeadlineExceeded:   http.StatusGatewayTimeout,
}

// Headers sets security headers on every response of h: nothing may load
// from or frame the pages from elsewhere, forms post only to the app, and
// no address (which may hold a setup or password link) leaks to other sites.
func Headers(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr := w.Header()
		hdr.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; img-src 'self'; "+
			"form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		hdr.Set("X-Content-Type-Options", "nosniff")
		hdr.Set("Referrer-Policy", "no-referrer")
		hdr.Set("Cache-Control", "no-store")
		h.ServeHTTP(w, r)
	})
}

// Static serves the stylesheet and other files every page uses, under
// /static/.
func Static() http.Handler {
	files, err := fs.Sub(static, "static")
	if err != nil {
		panic(err)
	}
	fileServer := http.StripPrefix("/static/", http.FileServerFS(files))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		fileServer.ServeHTTP(w, r)
	})
}

// Secure reports whether the site is served over HTTPS.
func (s *Site) Secure() bool { return s.URL != nil && s.URL.Scheme == "https" }

// SessionCookie is the name of the cookie that holds the session secret.
// Over HTTPS it has the __Host- prefix, which browsers accept only from
// the site itself, over HTTPS, for every path: another site on the same
// domain cannot plant one.
func (s *Site) SessionCookie() string {
	if s.Secure() {
		return "__Host-session"
	}
	return "session"
}

// sessionCookieAge is how long browsers keep the session cookie: the most
// they allow. The server ends sessions long before, 30 days after their
// last use.
const sessionCookieAge = 400 * 24 * time.Hour

// SetSession stores a session secret in the browser.
func (s *Site) SetSession(w http.ResponseWriter, secret string) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.SessionCookie(),
		Value:    secret,
		Path:     "/",
		MaxAge:   int(sessionCookieAge.Seconds()),
		Secure:   s.Secure(),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

// ClearSession removes the session secret from the browser.
func (s *Site) ClearSession(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.SessionCookie(),
		Path:     "/",
		MaxAge:   -1,
		Secure:   s.Secure(),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

// Session returns the session secret the request carries, or "".
func (s *Site) Session(r *http.Request) string {
	c, err := r.Cookie(s.SessionCookie())
	if err != nil {
		return ""
	}
	return c.Value
}

// ClientAddress returns the address of the client behind r: from
// AddressHeader if the site has one, else from the connection. With a
// header, it takes the last address, which is the one the proxy added;
// clients can put anything before it.
func (s *Site) ClientAddress(r *http.Request) string {
	if s.AddressHeader != "" {
		if v := r.Header.Values(s.AddressHeader); len(v) > 0 {
			last := v[len(v)-1]
			if i := strings.LastIndexByte(last, ','); i >= 0 {
				last = last[i+1:]
			}
			if addr := strings.TrimSpace(last); addr != "" {
				return addr
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// LocalPath returns next if it is a path on this site, such as
// "/projects?page=2", and "/" otherwise. Use it on any address a request
// asks to be sent to after signing in, so a link cannot send someone to
// another site.
func LocalPath(next string) string {
	if next == "" || next[0] != '/' || strings.ContainsAny(next, "\\\r\n\t") {
		return "/"
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || strings.HasPrefix(next, "//") {
		return "/"
	}
	return next
}

// ParseForm reads a form of at most 64 KiB.
func ParseForm(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return errs.New(errs.InvalidArgument, "the form is too large")
		}
		return errs.New(errs.InvalidArgument, "the form could not be read")
	}
	return nil
}
