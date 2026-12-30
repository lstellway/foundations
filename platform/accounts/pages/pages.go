// Package pages is the browser pages every app gets from accounts: signing
// in, signing up, first-admin setup, signing out, your account, setting a
// password from a link, and the admin pages for managing users.
//
// Like every protocol adapter, the pages only translate: forms become calls
// to accounts.Service, and its errors become messages on the page. Whether
// someone may sign up, which password is right and how long a session
// lasts are the service's rules.
package pages

import (
	"embed"
	"html/template"
	"net/http"
	"net/url"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/accounts"
	"github.com/lstellway/foundations/platform/auth"
	"github.com/lstellway/foundations/platform/web"
)

//go:embed templates
var templates embed.FS

// Pages serves the account pages.
type Pages struct {
	site *web.Site
	acc  *accounts.Service

	signIn, signUp, setup, message *template.Template
	profile, keys, sessions        *template.Template
	setPassword                    *template.Template
	adminUsers, adminUser          *template.Template
}

// New returns the account pages of site, on acc.
func New(site *web.Site, acc *accounts.Service) *Pages {
	page := func(name string) *template.Template { return web.Page(templates, "templates/"+name) }
	accountPage := func(name string) *template.Template {
		return web.Page(templates, "templates/"+name, "templates/account-nav.html")
	}
	adminPage := func(name string) *template.Template {
		return web.Page(templates, "templates/"+name, "templates/admin-link.html")
	}
	return &Pages{
		site:        site,
		acc:         acc,
		signIn:      page("sign-in.html"),
		signUp:      page("sign-up.html"),
		setup:       page("setup.html"),
		message:     page("message.html"),
		profile:     accountPage("account.html"),
		keys:        accountPage("account-keys.html"),
		sessions:    accountPage("account-sessions.html"),
		setPassword: page("set-password.html"),
		adminUsers:  adminPage("admin-users.html"),
		adminUser:   adminPage("admin-user.html"),
	}
}

// Register adds the pages to mux. The mux must sit behind auth.Middleware
// with the session cookie, and behind http.CrossOriginProtection.
func (p *Pages) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /sign-in", p.getSignIn)
	mux.HandleFunc("POST /sign-in", p.postSignIn)
	mux.HandleFunc("GET /sign-up", p.getSignUp)
	mux.HandleFunc("POST /sign-up", p.postSignUp)
	mux.HandleFunc("GET /setup", p.getSetup)
	mux.HandleFunc("POST /setup", p.postSetup)
	mux.HandleFunc("POST /sign-out", p.postSignOut)
	mux.HandleFunc("GET /account", p.getProfile)
	mux.HandleFunc("POST /account/name", p.postName)
	mux.HandleFunc("POST /account/password", p.postPassword)
	mux.HandleFunc("GET /account/keys", p.getKeys)
	mux.HandleFunc("POST /account/keys", p.postKey)
	mux.HandleFunc("POST /account/keys/{key}/delete", p.deleteKey)
	mux.HandleFunc("GET /account/sessions", p.getSessions)
	mux.HandleFunc("POST /account/sessions/{session}/delete", p.deleteSession)
	mux.HandleFunc("GET /set-password", p.getSetPassword)
	mux.HandleFunc("POST /set-password", p.postSetPassword)
	mux.HandleFunc("GET /admin/users", p.getAdminUsers)
	mux.HandleFunc("POST /admin/users", p.postAdminUser)
	mux.HandleFunc("GET /admin/users/{user}", p.getAdminUser)
	mux.HandleFunc("POST /admin/users/{user}/profile", p.postAdminProfile)
	mux.HandleFunc("POST /admin/users/{user}/admin", p.postAdminRole)
	mux.HandleFunc("POST /admin/users/{user}/disable", p.postAdminDisable)
	mux.HandleFunc("POST /admin/users/{user}/enable", p.postAdminEnable)
	mux.HandleFunc("POST /admin/users/{user}/password-link", p.postAdminPasswordLink)
}

// PasswordLink returns the address of a password link on the site at
// siteURL, from the secret accounts.Service.CreatePasswordLink returned.
func PasswordLink(siteURL *url.URL, secret string) string {
	u := siteURL.JoinPath("set-password")
	u.RawQuery = url.Values{"token": {secret}}.Encode()
	return u.String()
}

// Me returns the signed-in user, or nil if the request has no valid
// credentials. A session cookie that no longer works is removed.
func (p *Pages) Me(w http.ResponseWriter, r *http.Request) *accountsv1.User {
	if _, err := auth.Require(r.Context()); err != nil {
		if p.site.Session(r) != "" {
			p.site.ClearSession(w)
		}
		return nil
	}
	resp, err := p.acc.GetUser(r.Context(), &accountsv1.GetUserRequest{Name: auth.Me})
	if err != nil {
		return nil
	}
	return resp.GetUser()
}

// RequireMe returns the signed-in user, or sends the browser to sign in
// and returns nil. After signing in, the browser comes back to the page
// it asked for; after a form post, to back, the page the form is on.
func (p *Pages) RequireMe(w http.ResponseWriter, r *http.Request, back string) *accountsv1.User {
	me := p.Me(w, r)
	if me == nil {
		next := r.URL.RequestURI()
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			next = back
		}
		http.Redirect(w, r, "/sign-in?next="+url.QueryEscape(next), http.StatusSeeOther)
	}
	return me
}

// View returns a page's view for me, who may be nil.
func (p *Pages) View(me *accountsv1.User, title string, data any) web.View {
	v := web.View{Site: p.site, Title: title, Data: data}
	if me != nil {
		v.Me = &web.Me{DisplayName: me.GetDisplayName(), Admin: me.GetAdmin()}
	}
	return v
}

func (p *Pages) client(r *http.Request) accounts.Client {
	return accounts.Client{Address: p.site.ClientAddress(r), UserAgent: r.UserAgent()}
}

// startSession stores a new session in the browser, ends the one it had,
// if any, and sends it on to next.
func (p *Pages) startSession(w http.ResponseWriter, r *http.Request, secret, next string) {
	if old := p.site.Session(r); old != "" {
		_ = p.acc.SignOut(r.Context(), old) // Best effort: it ends on its own.
	}
	p.site.SetSession(w, secret)
	http.Redirect(w, r, web.LocalPath(next), http.StatusSeeOther)
}

type signInData struct {
	Options     accounts.SignInOptions
	Next, Email string
}

func (p *Pages) getSignIn(w http.ResponseWriter, r *http.Request) {
	next := web.LocalPath(r.URL.Query().Get("next"))
	if p.Me(w, r) != nil {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	web.Render(w, r, p.signIn, http.StatusOK, p.View(nil, "Sign in", signInData{Options: p.acc.SignInOptions(), Next: next}))
}

func (p *Pages) postSignIn(w http.ResponseWriter, r *http.Request) {
	data := signInData{Options: p.acc.SignInOptions()}
	err := web.ParseForm(w, r)
	if err == nil {
		data.Next, data.Email = web.LocalPath(r.PostForm.Get("next")), r.PostForm.Get("email")
		var secret string
		secret, err = p.acc.SignIn(r.Context(), data.Email, r.PostForm.Get("password"), p.client(r))
		if err == nil {
			p.startSession(w, r, secret, data.Next)
			return
		}
	}
	status, msg := web.Status(r, err)
	v := p.View(nil, "Sign in", data)
	v.Error = msg
	web.Render(w, r, p.signIn, status, v)
}

type newAccountData struct {
	Token, DisplayName, Email string
	MinPassword               int
}

func (p *Pages) getSignUp(w http.ResponseWriter, r *http.Request) {
	if !p.acc.SignInOptions().SignUp {
		p.showMessage(w, r, http.StatusForbidden, "Signing up is closed", "Ask an admin of this server to add you.")
		return
	}
	web.Render(w, r, p.signUp, http.StatusOK, p.View(nil, "Sign up", newAccountData{MinPassword: accounts.MinPasswordLength}))
}

func (p *Pages) postSignUp(w http.ResponseWriter, r *http.Request) {
	data := newAccountData{MinPassword: accounts.MinPasswordLength}
	err := web.ParseForm(w, r)
	if err == nil {
		data.DisplayName, data.Email = r.PostForm.Get("display_name"), r.PostForm.Get("email")
		var secret string
		secret, err = p.acc.SignUp(r.Context(), data.DisplayName, data.Email, r.PostForm.Get("password"), p.client(r))
		if err == nil {
			p.startSession(w, r, secret, "/")
			return
		}
	}
	status, msg := web.Status(r, err)
	v := p.View(nil, "Sign up", data)
	v.Error = msg
	web.Render(w, r, p.signUp, status, v)
}

func (p *Pages) getSetup(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	if err := p.acc.CheckSetup(r.Context(), token); err != nil {
		status, msg := web.Status(r, err)
		p.showMessage(w, r, status, "Set up", msg)
		return
	}
	web.Render(w, r, p.setup, http.StatusOK, p.View(nil, "Set up", newAccountData{Token: token, MinPassword: accounts.MinPasswordLength}))
}

func (p *Pages) postSetup(w http.ResponseWriter, r *http.Request) {
	data := newAccountData{MinPassword: accounts.MinPasswordLength}
	err := web.ParseForm(w, r)
	if err == nil {
		data.Token, data.DisplayName, data.Email = r.PostForm.Get("token"), r.PostForm.Get("display_name"), r.PostForm.Get("email")
		var secret string
		secret, err = p.acc.SetUp(r.Context(), data.Token, data.DisplayName, data.Email, r.PostForm.Get("password"), p.client(r))
		if err == nil {
			p.startSession(w, r, secret, "/")
			return
		}
	}
	status, msg := web.Status(r, err)
	v := p.View(nil, "Set up", data)
	v.Error = msg
	web.Render(w, r, p.setup, status, v)
}

func (p *Pages) postSignOut(w http.ResponseWriter, r *http.Request) {
	if secret := p.site.Session(r); secret != "" {
		if err := p.acc.SignOut(r.Context(), secret); err != nil {
			status, msg := web.Status(r, err)
			p.showMessage(w, r, status, "Sign out", msg)
			return
		}
	}
	p.site.ClearSession(w)
	http.Redirect(w, r, "/sign-in", http.StatusSeeOther)
}

// showMessage renders a page that only says something, such as why a link
// does not work.
func (p *Pages) showMessage(w http.ResponseWriter, r *http.Request, status int, title, msg string) {
	me := p.Me(w, r)
	link := &web.Link{Text: "Go to sign in", Href: "/sign-in"}
	if me != nil {
		link = &web.Link{Text: "Go to your account", Href: profilePath}
	}
	v := p.View(me, title, link)
	v.Error = msg
	web.Render(w, r, p.message, status, v)
}
