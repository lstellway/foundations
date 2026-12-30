package pages

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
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
	return s.read(resp)
}

func (s *server) read(resp *http.Response) response {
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
	for _, path := range []string{"/sign-in", "/sign-up", "/sign-out", "/setup",
		"/account/name", "/account/password", "/account/keys", "/account/keys/x/delete", "/account/sessions/x/delete",
		"/set-password", "/admin/users", "/admin/users/x/profile", "/admin/users/x/admin", "/admin/users/x/disable",
		"/admin/users/x/enable", "/admin/users/x/password-link"} {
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

// signUp signs up a new user in browser b.
func (s *server) signUp(b *http.Client, email string) {
	s.t.Helper()
	s.want(s.do(b, "POST", "/sign-up", url.Values{"display_name": {"Bo"}, "email": {email}, "password": {password}}),
		http.StatusSeeOther, "/", "")
}

func (s *server) signIn(b *http.Client, email, pw string) {
	s.t.Helper()
	s.want(s.do(b, "POST", "/sign-in", url.Values{"email": {email}, "password": {pw}}), http.StatusSeeOther, "/", "")
}

// find returns the first group of pattern in body, failing the test if
// there is none.
func (s *server) find(body, pattern string) string {
	s.t.Helper()
	m := regexp.MustCompile(pattern).FindStringSubmatch(body)
	if m == nil {
		s.t.Fatalf("no %s in\n%s", pattern, body)
	}
	return m[1]
}

func TestProfilePage(t *testing.T) {
	s := newServer(t, accounts.Config{Registration: accounts.RegistrationOpen})
	b := s.browser()
	s.signUp(b, "bo@example.com")
	s.want(s.do(b, "GET", "/account", nil), http.StatusOK, "", "Change your password")

	s.want(s.do(b, "POST", "/account/name", url.Values{"display_name": {"  "}}), http.StatusBadRequest, "", "must not be blank")
	s.want(s.do(b, "POST", "/account/name", url.Values{"display_name": {"Bo Peep"}}), http.StatusSeeOther, "/account?done=name", "")
	s.want(s.do(b, "GET", "/account?done=name", nil), http.StatusOK, "", "Your name is saved.")
	s.want(s.do(b, "GET", "/account", nil), http.StatusOK, "", `value="Bo Peep"`)
	// Only fixed notices appear, whatever the address says.
	if r := s.do(b, "GET", "/account?done=You+won", nil); strings.Contains(r.body, `role="status"`) {
		t.Errorf("a made-up notice was shown:\n%s", r.body)
	}

	// Changing the password asks for the current one and signs out every
	// other browser.
	other := s.browser()
	s.signIn(other, "bo@example.com", password)
	const newPassword = "a brand new password"
	s.want(s.do(b, "POST", "/account/password", url.Values{"current_password": {"wrong password"}, "new_password": {newPassword}}),
		http.StatusBadRequest, "", "the current password is wrong")
	s.want(s.do(b, "POST", "/account/password", url.Values{"current_password": {password}, "new_password": {newPassword}}),
		http.StatusSeeOther, "/account?done=password", "")
	s.want(s.do(b, "GET", "/account", nil), http.StatusOK, "", "bo@example.com")
	s.want(s.do(other, "GET", "/account", nil), http.StatusSeeOther, "/sign-in?next=%2Faccount", "")
	s.signIn(other, "bo@example.com", newPassword)

	// A form posted after the session ended goes to sign in, then back to
	// the page the form was on.
	s.want(s.do(s.browser(), "POST", "/account/name", url.Values{"display_name": {"Mallory"}}),
		http.StatusSeeOther, "/sign-in?next=%2Faccount", "")
}

func TestFirstPasswordPage(t *testing.T) {
	s := newServer(t, accounts.Config{})
	sys := auth.NewContext(t.Context(), auth.SystemCaller)
	user, err := s.acc.CreateUser(sys, &accountsv1.CreateUserRequest{User: &accountsv1.User{DisplayName: "Cy", Email: "cy@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	// A user without a password, such as one an outside provider signs
	// in, is not asked for a current password.
	key, err := s.acc.CreateApiKey(sys, &accountsv1.CreateApiKeyRequest{Parent: user.GetUser().GetName(), ApiKey: &accountsv1.ApiKey{DisplayName: "k"}})
	if err != nil {
		t.Fatal(err)
	}
	b := s.browser()
	get := func(method, path string, form url.Values) response {
		req, _ := http.NewRequestWithContext(t.Context(), method, s.srv.URL+path, strings.NewReader(form.Encode()))
		req.Header.Set("Authorization", "Bearer "+key.GetSecret())
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := b.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return response{status: resp.StatusCode, location: resp.Header.Get("Location"), body: string(body)}
	}
	r := get("GET", "/account", nil)
	s.want(r, http.StatusOK, "", "Set a password")
	if strings.Contains(r.body, "current_password") {
		t.Error("the page asks a user without a password for their current one")
	}
	s.want(get("POST", "/account/password", url.Values{"new_password": {password}}), http.StatusSeeOther, "/account?done=password", "")
	s.signIn(s.browser(), "cy@example.com", password)
}

func TestKeysPage(t *testing.T) {
	s := newServer(t, accounts.Config{Registration: accounts.RegistrationOpen})
	b := s.browser()
	s.signUp(b, "bo@example.com")
	s.want(s.do(b, "GET", "/account/keys", nil), http.StatusOK, "", "You have no API keys.")

	r := s.do(b, "POST", "/account/keys", url.Values{"display_name": {"Laptop"}, "expires": {"forever"}})
	s.want(r, http.StatusBadRequest, "", "choose when the key expires")
	s.want(r, http.StatusBadRequest, "", `value="Laptop"`)

	r = s.do(b, "POST", "/account/keys", url.Values{"display_name": {"Laptop"}, "expires": {"30"}, "read_only": {"on"}})
	s.want(r, http.StatusOK, "", "Copy it now")
	secret := s.find(r.body, `value="(fnd_[^"]+)"`)
	caller, err := s.acc.Authenticate(t.Context(), secret)
	if err != nil || !caller.ReadOnly {
		t.Fatalf("new key's caller = %+v, %v; want a read-only one", caller, err)
	}

	r = s.do(b, "GET", "/account/keys", nil)
	s.want(r, http.StatusOK, "", "<td>Read only</td>")
	if strings.Contains(r.body, secret) {
		t.Error("the keys page shows a secret after it was created")
	}
	id := s.find(r.body, `action="/account/keys/([^/"]+)/delete"`)
	s.want(s.do(b, "POST", "/account/keys/"+id+"/delete", url.Values{}), http.StatusSeeOther, "/account/keys?done=key-deleted", "")
	if _, err := s.acc.Authenticate(t.Context(), secret); err == nil {
		t.Error("a deleted key still works")
	}

	// Someone else's key cannot be deleted from here.
	other := s.browser()
	s.signUp(other, "eve@example.com")
	r = s.do(b, "POST", "/account/keys", url.Values{"display_name": {"Desktop"}, "expires": {"never"}})
	s.want(r, http.StatusOK, "", "<td>Never</td>")
	id = s.find(s.do(b, "GET", "/account/keys", nil).body, `action="/account/keys/([^/"]+)/delete"`)
	s.want(s.do(other, "POST", "/account/keys/"+id+"/delete", url.Values{}), http.StatusNotFound, "", "not found")
}

func TestSessionsPage(t *testing.T) {
	s := newServer(t, accounts.Config{Registration: accounts.RegistrationOpen})
	b := s.browser()
	s.signUp(b, "bo@example.com")
	other := s.browser()
	s.signIn(other, "bo@example.com", password)

	r := s.do(b, "GET", "/account/sessions", nil)
	s.want(r, http.StatusOK, "", "This browser")
	if n := strings.Count(r.body, "This browser"); n != 1 {
		t.Errorf("%d sessions are marked as this browser, want 1", n)
	}
	id := s.find(r.body, `action="/account/sessions/([^/"]+)/delete"`)
	s.want(s.do(b, "POST", "/account/sessions/"+id+"/delete", url.Values{}), http.StatusSeeOther, "/account/sessions?done=session-ended", "")
	s.want(s.do(other, "GET", "/account", nil), http.StatusSeeOther, "/sign-in?next=%2Faccount", "")
	s.want(s.do(b, "GET", "/account/sessions?done=session-ended", nil), http.StatusOK, "", "That session is signed out.")
}

func mustURL(s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil {
		panic(err)
	}
	return u
}
