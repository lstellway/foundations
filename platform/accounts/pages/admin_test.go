package pages

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/accounts"
	"github.com/lstellway/foundations/platform/auth"
)

// createUser adds a user with a password, as the server's own tools would.
func (s *server) createUser(email string, admin bool) *accountsv1.User {
	s.t.Helper()
	sys := auth.NewContext(s.t.Context(), auth.SystemCaller)
	resp, err := s.acc.CreateUser(sys, &accountsv1.CreateUserRequest{User: &accountsv1.User{DisplayName: email, Email: email, Admin: admin}})
	if err != nil {
		s.t.Fatal(err)
	}
	if err := s.acc.SetPassword(sys, resp.GetUser().GetName(), password); err != nil {
		s.t.Fatal(err)
	}
	return resp.GetUser()
}

// passwordLink returns the path of the password link on a page, and its
// token.
func (s *server) passwordLink(body string) (path, token string) {
	s.t.Helper()
	input := s.find(body, `(<input[^>]*id="password-link"[^>]*>)`)
	link := html.UnescapeString(s.find(input, `value="([^"]+)"`))
	u, err := url.Parse(link)
	if err != nil || !strings.HasPrefix(link, s.srv.URL+"/set-password?token=") {
		s.t.Fatalf("password link %q is not on this site", link)
	}
	return u.RequestURI(), u.Query().Get("token")
}

func TestAdminAddsUser(t *testing.T) {
	s := newServer(t, accounts.Config{})
	s.createUser("admin@example.com", true)
	b := s.browser()
	s.signIn(b, "admin@example.com", password)
	s.want(s.do(b, "GET", "/admin/users", nil), http.StatusOK, "", "Add a user")

	s.want(s.do(b, "POST", "/admin/users", url.Values{"display_name": {"Dee"}, "email": {"admin@example.com"}}),
		http.StatusConflict, "", "already exists")
	r := s.do(b, "POST", "/admin/users", url.Values{"display_name": {"Dee"}, "email": {"dee@example.com"}})
	s.want(r, http.StatusOK, "", "Dee is added. Send them this link")
	link, token := s.passwordLink(r.body)
	s.want(s.do(b, "GET", "/admin/users", nil), http.StatusOK, "", "dee@example.com")

	// Dee opens the link in her own browser, sets a password and is in.
	dee := s.browser()
	s.want(s.do(dee, "GET", link, nil), http.StatusOK, "", "sign in with dee@example.com")
	s.want(s.do(dee, "POST", "/set-password", url.Values{"token": {token}, "password": {"short"}}),
		http.StatusBadRequest, "", "at least 12 characters")
	s.want(s.do(dee, "POST", "/set-password", url.Values{"token": {token}, "password": {password}}),
		http.StatusSeeOther, "/account?done=password-set", "")
	s.want(s.do(dee, "GET", "/account?done=password-set", nil), http.StatusOK, "", "Your password is set")
	s.signIn(s.browser(), "dee@example.com", password)

	// The link works once.
	s.want(s.do(s.browser(), "GET", link, nil), http.StatusForbidden, "", "expired or was already used")
	s.want(s.do(s.browser(), "POST", "/set-password", url.Values{"token": {token}, "password": {password}}),
		http.StatusForbidden, "", "expired or was already used")
}

func TestAdminUserPage(t *testing.T) {
	s := newServer(t, accounts.Config{})
	s.createUser("admin@example.com", true)
	eve := s.createUser("eve@example.com", false)
	id := lastSegment(eve.GetName())
	page := "/admin/users/" + id
	b := s.browser()
	s.signIn(b, "admin@example.com", password)
	eveBrowser := s.browser()
	s.signIn(eveBrowser, "eve@example.com", password)

	s.want(s.do(b, "GET", page, nil), http.StatusOK, "", `value="eve@example.com"`)
	s.want(s.do(b, "GET", "/admin/users/missing", nil), http.StatusNotFound, "", "not found")

	s.want(s.do(b, "POST", page+"/profile", url.Values{"display_name": {"Eve"}, "email": {"admin@example.com"}}),
		http.StatusConflict, "", `value="admin@example.com"`)
	s.want(s.do(b, "POST", page+"/profile", url.Values{"display_name": {"Eve"}, "email": {"eve@example.org"}}),
		http.StatusSeeOther, page+"?done=profile", "")
	s.want(s.do(b, "GET", page+"?done=profile", nil), http.StatusOK, "", "The profile is saved.")

	s.want(s.do(b, "POST", page+"/admin", url.Values{"admin": {"on"}}), http.StatusSeeOther, page+"?done=admin-on", "")
	s.want(s.do(b, "GET", page, nil), http.StatusOK, "", "Remove admin")
	s.want(s.do(b, "POST", page+"/admin", url.Values{"admin": {"off"}}), http.StatusSeeOther, page+"?done=admin-off", "")

	// Disabling signs her out; enabling lets her sign in again.
	s.want(s.do(b, "POST", page+"/disable", url.Values{}), http.StatusSeeOther, page+"?done=disabled", "")
	s.want(s.do(b, "GET", page, nil), http.StatusOK, "", "Enable them to make a password link.")
	s.want(s.do(eveBrowser, "GET", "/account", nil), http.StatusSeeOther, "/sign-in?next=%2Faccount", "")
	s.want(s.do(b, "POST", page+"/password-link", url.Values{}), http.StatusConflict, "", "enable them first")
	s.want(s.do(b, "POST", page+"/enable", url.Values{}), http.StatusSeeOther, page+"?done=enabled", "")
	s.signIn(eveBrowser, "eve@example.org", password)

	// A password link signs her out everywhere once she uses it.
	r := s.do(b, "POST", page+"/password-link", url.Values{})
	s.want(r, http.StatusOK, "", "Password link for Eve")
	link, token := s.passwordLink(r.body)
	other := s.browser()
	s.want(s.do(other, "GET", link, nil), http.StatusOK, "", "sign in with eve@example.org")
	const newPassword = "a brand new password"
	s.want(s.do(other, "POST", "/set-password", url.Values{"token": {token}, "password": {newPassword}}),
		http.StatusSeeOther, "/account?done=password-set", "")
	s.want(s.do(eveBrowser, "GET", "/account", nil), http.StatusSeeOther, "/sign-in?next=%2Faccount", "")
	s.signIn(eveBrowser, "eve@example.org", newPassword)

	// Opening a link while signed in as someone else says so.
	r = s.do(b, "POST", page+"/password-link", url.Values{})
	link, _ = s.passwordLink(r.body)
	s.want(s.do(b, "GET", link, nil), http.StatusOK, "", "You are signed in as admin@example.com.")
}

func TestAdminOwnPage(t *testing.T) {
	s := newServer(t, accounts.Config{})
	admin := s.createUser("admin@example.com", true)
	s.createUser("other@example.com", true)
	page := "/admin/users/" + lastSegment(admin.GetName())
	b := s.browser()
	s.signIn(b, "admin@example.com", password)

	r := s.do(b, "GET", page, nil)
	s.want(r, http.StatusOK, "", "remove your own admin role or disable yourself")
	for _, action := range []string{"/admin", "/disable"} {
		if strings.Contains(r.body, `action="`+page+action+`"`) {
			t.Errorf("their own page offers %s", action)
		}
	}
	// The service refuses it too.
	s.want(s.do(b, "POST", page+"/disable", url.Values{}), http.StatusForbidden, "", "disable yourself")
	s.want(s.do(b, "POST", page+"/admin", url.Values{"admin": {"off"}}), http.StatusForbidden, "", "your own admin role")
}

func TestAdminPagesNeedAnAdmin(t *testing.T) {
	s := newServer(t, accounts.Config{})
	admin := s.createUser("admin@example.com", true)
	s.createUser("mo@example.com", false)
	b := s.browser()
	s.signIn(b, "mo@example.com", password)
	page := "/admin/users/" + lastSegment(admin.GetName())

	s.want(s.do(b, "GET", "/admin/users", nil), http.StatusForbidden, "", "only admins")
	s.want(s.do(b, "GET", page, nil), http.StatusForbidden, "", "only admins")
	for _, path := range []string{"/admin/users", page + "/profile", page + "/admin", page + "/disable", page + "/enable", page + "/password-link"} {
		r := s.do(b, "POST", path, url.Values{"display_name": {"Mo"}, "email": {"mo@example.org"}, "admin": {"on"}})
		if r.status != http.StatusForbidden {
			t.Errorf("POST %s as a member: status %d, want 403", path, r.status)
		}
	}
	if r := s.do(b, "GET", "/account", nil); strings.Contains(r.body, `href="/admin/users"`) {
		t.Error("a member's header links to the users page")
	}
	// Nothing changed.
	sys := auth.NewContext(t.Context(), auth.SystemCaller)
	users, err := s.acc.ListUsers(sys, &accountsv1.ListUsersRequest{OrderBy: "email"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, u := range users.GetUsers() {
		got = append(got, fmt.Sprintf("%s admin=%t %s", u.GetEmail(), u.GetAdmin(), u.GetState()))
	}
	want := []string{"admin@example.com admin=true STATE_ACTIVE", "mo@example.com admin=false STATE_ACTIVE"}
	if !slices.Equal(got, want) {
		t.Errorf("after a member's posts, users = %q, want %q", got, want)
	}

	// Signed-out browsers go to sign in, and come back.
	s.want(s.do(s.browser(), "GET", "/admin/users", nil), http.StatusSeeOther, "/sign-in?next=%2Fadmin%2Fusers", "")
	s.want(s.do(s.browser(), "POST", page+"/disable", url.Values{}), http.StatusSeeOther, "/sign-in?next="+url.QueryEscape(page), "")
}

func TestNoPasswordLinksWhenPasswordsAreOff(t *testing.T) {
	s := newServer(t, accounts.Config{PasswordsOff: true})
	admin := s.createUser("admin@example.com", true)
	// Sign in with an API key: passwords are off.
	sys := auth.NewContext(t.Context(), auth.SystemCaller)
	key, err := s.acc.CreateApiKey(sys, &accountsv1.CreateApiKeyRequest{Parent: admin.GetName(), ApiKey: &accountsv1.ApiKey{DisplayName: "k"}})
	if err != nil {
		t.Fatal(err)
	}
	b := s.browser()
	post := func(path string, form url.Values) response {
		req, _ := http.NewRequestWithContext(t.Context(), "POST", s.srv.URL+path, strings.NewReader(form.Encode()))
		req.Header.Set("Authorization", "Bearer "+key.GetSecret())
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := b.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return s.read(resp)
	}
	r := post("/admin/users", url.Values{"display_name": {"Dee"}, "email": {"dee@example.com"}})
	s.want(r, http.StatusOK, "", "Signing in with a password is turned off")
	if strings.Contains(r.body, "Password link") {
		t.Error("a password link was offered with passwords off")
	}
	s.want(s.do(s.browser(), "GET", "/set-password?token=fnd_password_x", nil), http.StatusConflict, "", "turned off")
}
