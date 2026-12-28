package pages

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/accounts"
	"github.com/lstellway/foundations/platform/accounts/storage/memory"
	"github.com/lstellway/foundations/platform/auth"
	"github.com/lstellway/foundations/platform/memdb"
	"github.com/lstellway/foundations/platform/pagination"
	"github.com/lstellway/foundations/platform/web"
)

const password = "correct horse battery"

type server struct {
	t   *testing.T
	acc *accounts.Service
	srv *httptest.Server
}

func newServer(t *testing.T, cfg accounts.Config) *server {
	pager, err := pagination.NewPager(pagination.NewKey())
	if err != nil {
		t.Fatal(err)
	}
	acc := accounts.New(memory.New(new(memdb.DB)), pager, cfg)
	s := &server{t: t, acc: acc}
	s.srv = httptest.NewUnstartedServer(nil)
	u, _ := url.Parse("http://" + s.srv.Listener.Addr().String())
	site := &web.Site{Name: "Test", URL: u}
	mux := http.NewServeMux()
	New(site, acc).Register(mux)
	mux.Handle("GET /static/", web.Static())
	handler := auth.Middleware(acc, auth.SessionCookie(site.SessionCookie(), acc))(mux)
	s.srv.Config.Handler = http.NewCrossOriginProtection().Handler(web.Headers(handler))
	s.srv.Start()
	t.Cleanup(s.srv.Close)
	return s
}

// browser returns a client that keeps cookies and does not follow
// redirects, so tests see where they point.
func (s *server) browser() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type response struct {
	status   int
	location string
	body     string
	header   http.Header
}

func (s *server) do(c *http.Client, method, path string, form url.Values) response {
	s.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(s.t.Context(), method, s.srv.URL+path, body)
	if err != nil {
		s.t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := c.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return response{resp.StatusCode, resp.Header.Get("Location"), string(b), resp.Header}
}

func (s *server) want(r response, status int, location, body string) {
	s.t.Helper()
	if r.status != status || r.location != location || !strings.Contains(r.body, body) {
		s.t.Errorf("got %d to %q with body\n%s\nwant %d to %q containing %q", r.status, r.location, r.body, status, location, body)
	}
}

func TestSetUpAndSignIn(t *testing.T) {
	s := newServer(t, accounts.Config{})
	b := s.browser()
	secret, err := s.acc.StartSetup(auth.NewContext(t.Context(), auth.SystemCaller))
	if err != nil {
		t.Fatal(err)
	}

	s.want(s.do(b, "GET", "/setup?token=fnd_setup_wrong", nil), http.StatusForbidden, "", "not valid")
	s.want(s.do(b, "GET", "/setup?token="+secret, nil), http.StatusOK, "", `name="token" value="`+secret+`"`)
	s.want(s.do(b, "POST", "/setup", url.Values{
		"token": {secret}, "display_name": {"Ada"}, "email": {"ada@example.com"}, "password": {"short"},
	}), http.StatusBadRequest, "", "at least 12 characters")
	s.want(s.do(b, "POST", "/setup", url.Values{
		"token": {secret}, "display_name": {"Ada"}, "email": {"ada@example.com"}, "password": {password},
	}), http.StatusSeeOther, "/", "")

	// The browser is signed in.
	s.want(s.do(b, "GET", "/account", nil), http.StatusOK, "", "ada@example.com")
	s.want(s.do(b, "GET", "/sign-in?next=/account", nil), http.StatusSeeOther, "/account", "")

	// Signing out ends the session, not just the cookie.
	stolen := b.Jar.Cookies(mustURL(s.srv.URL))
	s.want(s.do(b, "POST", "/sign-out", url.Values{}), http.StatusSeeOther, "/sign-in", "")
	s.want(s.do(b, "GET", "/account", nil), http.StatusSeeOther, "/sign-in?next=%2Faccount", "")
	thief := s.browser()
	thief.Jar.SetCookies(mustURL(s.srv.URL), stolen)
	s.want(s.do(thief, "GET", "/account", nil), http.StatusSeeOther, "/sign-in?next=%2Faccount", "")

	// Signing in again sends the browser where it was going, if that is
	// on this site.
	s.want(s.do(b, "POST", "/sign-in", url.Values{"email": {"ada@example.com"}, "password": {"wrong password"}, "next": {"/account"}}),
		http.StatusUnauthorized, "", "wrong email or password")
	s.want(s.do(b, "POST", "/sign-in", url.Values{"email": {"ada@example.com"}, "password": {password}, "next": {"//evil.example/"}}),
		http.StatusSeeOther, "/", "")
	s.want(s.do(b, "POST", "/sign-in", url.Values{"email": {"ada@example.com"}, "password": {password}, "next": {"/account"}}),
		http.StatusSeeOther, "/account", "")

	// The setup link is used up.
	s.want(s.do(s.browser(), "GET", "/setup?token="+secret, nil), http.StatusForbidden, "", "not valid")
}

func TestSessionCookieAuthenticatesTheAPI(t *testing.T) {
	s := newServer(t, accounts.Config{Registration: accounts.RegistrationOpen})
	b := s.browser()
	s.want(s.do(b, "POST", "/sign-up", url.Values{
		"display_name": {"Bo"}, "email": {"bo@example.com"}, "password": {password},
	}), http.StatusSeeOther, "/", "")
	cookies := b.Jar.Cookies(mustURL(s.srv.URL))
	if len(cookies) != 1 || cookies[0].Name != "session" {
		t.Fatalf("cookies = %v, want one session cookie", cookies)
	}
	caller, err := s.acc.AuthenticateSession(t.Context(), cookies[0].Value)
	if err != nil {
		t.Fatal(err)
	}
	me, err := s.acc.GetUser(auth.NewContext(t.Context(), caller), &accountsv1.GetUserRequest{Name: auth.Me})
	if err != nil || me.GetUser().GetEmail() != "bo@example.com" {
		t.Errorf("session's user = %v, %v", me.GetUser(), err)
	}
}

func TestSignUpClosed(t *testing.T) {
	s := newServer(t, accounts.Config{})
	b := s.browser()
	s.want(s.do(b, "GET", "/sign-up", nil), http.StatusForbidden, "", "Signing up is closed")
	s.want(s.do(b, "POST", "/sign-up", url.Values{
		"display_name": {"Bo"}, "email": {"bo@example.com"}, "password": {password},
	}), http.StatusForbidden, "", "signing up is closed")
	if r := s.do(b, "GET", "/sign-in", nil); strings.Contains(r.body, "/sign-up") {
		t.Error("the sign-in page links to a closed sign-up")
	}
}

// TestOtherSitesCannotPost checks that a form on another site cannot sign
// someone in, up or out: browsers say where a request came from, and
// http.CrossOriginProtection refuses requests from elsewhere.
func TestOtherSitesCannotPost(t *testing.T) {
	s := newServer(t, accounts.Config{Registration: accounts.RegistrationOpen})
	for _, path := range []string{"/sign-in", "/sign-up", "/sign-out", "/setup"} {
		req, _ := http.NewRequestWithContext(t.Context(), "POST", s.srv.URL+path, strings.NewReader("email=x"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		resp, err := s.browser().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("cross-site POST %s: status %d, want 403", path, resp.StatusCode)
		}
	}
}

func TestPagesSendSecurityHeaders(t *testing.T) {
	s := newServer(t, accounts.Config{})
	r := s.do(s.browser(), "GET", "/sign-in", nil)
	for name, want := range map[string]string{
		"Content-Security-Policy": "default-src 'none'",
		"Referrer-Policy":         "no-referrer",
		"X-Content-Type-Options":  "nosniff",
		"Cache-Control":           "no-store",
	} {
		if got := r.header.Get(name); !strings.Contains(got, want) {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	s.want(s.do(s.browser(), "GET", "/static/style.css", nil), http.StatusOK, "", "--accent")
}

func mustURL(s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil {
		panic(err)
	}
	return u
}
