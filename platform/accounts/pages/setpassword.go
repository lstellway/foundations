package pages

import (
	"net/http"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/accounts"
	"github.com/lstellway/foundations/platform/web"
)

// The page a password link opens, where someone sets their password and
// is signed in.

type setPasswordData struct {
	Token string
	// User is whose password the link sets.
	User *accountsv1.User
	// SignedInAs is the name of someone else signed in in this browser,
	// who setting the password signs out.
	SignedInAs  string
	MinPassword int
}

func (p *Pages) getSetPassword(w http.ResponseWriter, r *http.Request) {
	p.renderSetPassword(w, r, r.URL.Query().Get("token"), http.StatusOK, "")
}

func (p *Pages) postSetPassword(w http.ResponseWriter, r *http.Request) {
	err := web.ParseForm(w, r)
	token := r.PostForm.Get("token")
	if err == nil {
		var secret string
		secret, err = p.acc.UsePasswordLink(r.Context(), token, r.PostForm.Get("password"), p.client(r))
		if err == nil {
			p.startSession(w, r, secret, profilePath+"?done=password-set")
			return
		}
	}
	status, msg := web.Status(r, err)
	p.renderSetPassword(w, r, token, status, msg)
}

// renderSetPassword shows the form for the link with token, or why the
// link does not work.
func (p *Pages) renderSetPassword(w http.ResponseWriter, r *http.Request, token string, status int, errMsg string) {
	user, err := p.acc.CheckPasswordLink(r.Context(), token)
	if err != nil {
		if errMsg == "" {
			status, errMsg = web.Status(r, err)
		}
		p.showMessage(w, r, status, "Set your password", errMsg)
		return
	}
	data := setPasswordData{Token: token, User: user, MinPassword: accounts.MinPasswordLength}
	me := p.Me(w, r)
	if me != nil && me.GetName() != user.GetName() {
		data.SignedInAs = me.GetDisplayName()
	}
	// Whoever is signed in, the page is about the link's user, so the
	// header shows no one.
	v := p.View(nil, "Set your password", data)
	v.Error = errMsg
	web.Render(w, r, p.setPassword, status, v)
}
