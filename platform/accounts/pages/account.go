package pages

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/accounts"
	"github.com/lstellway/foundations/platform/auth"
	"github.com/lstellway/foundations/platform/errs"
	"github.com/lstellway/foundations/platform/web"
)

// The account pages: your profile and password, your API keys and your
// sessions. Each change posts a form, then sends the browser back to the
// page with a "done" value naming what worked.

// notices are what the account and admin pages say after a change, by
// "done" value. Only these fixed texts appear, so a link cannot put its own
// words on the page.
var notices = map[string]string{
	"name":          "Your name is saved.",
	"password":      "Your password is saved. Your other sessions are signed out.",
	"password-set":  "Your password is set, and you're signed in.",
	"key-deleted":   "The API key is deleted. Programs that used it can no longer get in.",
	"session-ended": "That session is signed out.",
	"profile":       "The profile is saved.",
	"admin-on":      "They are an admin now.",
	"admin-off":     "They are no longer an admin.",
	"disabled":      "The account is disabled. They are signed out, their API keys stop working and their password link ends.",
	"enabled":       "The account is enabled again.",
}

// listPageSize is how many API keys or sessions a page shows.
const listPageSize = 50

const (
	profilePath  = "/account"
	keysPath     = "/account/keys"
	sessionsPath = "/account/sessions"
)

func notice(r *http.Request) string { return notices[r.URL.Query().Get("done")] }

func done(w http.ResponseWriter, r *http.Request, path, what string) {
	http.Redirect(w, r, path+"?done="+what, http.StatusSeeOther)
}

type profileData struct {
	User *accountsv1.User
	// DisplayName is what the name field holds: the name, or what was
	// typed when saving it failed.
	DisplayName string
	// Passwords is set when signing in with a password is on.
	Passwords   bool
	HasPassword bool
	MinPassword int
}

func (p *Pages) getProfile(w http.ResponseWriter, r *http.Request) {
	me := p.RequireMe(w, r, profilePath)
	if me == nil {
		return
	}
	p.renderProfile(w, r, me, me.GetDisplayName(), http.StatusOK, "", notice(r))
}

func (p *Pages) renderProfile(w http.ResponseWriter, r *http.Request, me *accountsv1.User, displayName string, status int, errMsg, notice string) {
	data := profileData{
		User:        me,
		DisplayName: displayName,
		Passwords:   p.acc.SignInOptions().Passwords,
		MinPassword: accounts.MinPasswordLength,
	}
	if data.Passwords {
		has, err := p.acc.HasPassword(r.Context())
		if err != nil && errMsg == "" {
			status, errMsg = web.Status(r, err)
		}
		data.HasPassword = has
	}
	v := p.View(me, "Your account", data)
	v.Error, v.Notice = errMsg, notice
	web.Render(w, r, p.profile, status, v)
}

func (p *Pages) postName(w http.ResponseWriter, r *http.Request) {
	me := p.RequireMe(w, r, profilePath)
	if me == nil {
		return
	}
	err := web.ParseForm(w, r)
	displayName := r.PostForm.Get("display_name")
	if err == nil {
		_, err = p.acc.UpdateUser(r.Context(), &accountsv1.UpdateUserRequest{
			User:       &accountsv1.User{Name: me.GetName(), DisplayName: displayName},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"display_name"}},
		})
		if err == nil {
			done(w, r, profilePath, "name")
			return
		}
	}
	status, msg := web.Status(r, err)
	p.renderProfile(w, r, me, displayName, status, msg, "")
}

func (p *Pages) postPassword(w http.ResponseWriter, r *http.Request) {
	me := p.RequireMe(w, r, profilePath)
	if me == nil {
		return
	}
	err := web.ParseForm(w, r)
	if err == nil {
		err = p.acc.ChangePassword(r.Context(), r.PostForm.Get("current_password"), r.PostForm.Get("new_password"))
		if err == nil {
			done(w, r, profilePath, "password")
			return
		}
	}
	status, msg := web.Status(r, err)
	p.renderProfile(w, r, me, me.GetDisplayName(), status, msg, "")
}

// keyExpiries are the choices for when a new API key stops working.
var keyExpiries = []struct{ Value, Text string }{
	{"30", "In 30 days"},
	{"90", "In 90 days"},
	{"365", "In a year"},
	{"never", "Never"},
}

const defaultKeyExpiry = "90"

type keysData struct {
	Keys []keyRow
	// Next is the page token of the next page of keys, if there is one;
	// Paged is set when this is not the first page.
	Next  string
	Paged bool
	// Secret is the secret of the key just created, shown this once.
	Secret  string
	Created *accountsv1.ApiKey
	Form    keyForm
}

type keyRow struct {
	*accountsv1.ApiKey
	ID      string
	Expired bool
}

type keyForm struct {
	DisplayName string
	ReadOnly    bool
	Expires     string
	Expiries    []expiryChoice
}

type expiryChoice struct {
	Value, Text string
	Selected    bool
}

func newKeyForm(displayName string, readOnly bool, expires string) keyForm {
	f := keyForm{DisplayName: displayName, ReadOnly: readOnly, Expires: expires}
	for _, e := range keyExpiries {
		f.Expiries = append(f.Expiries, expiryChoice{e.Value, e.Text, e.Value == expires})
	}
	return f
}

func (p *Pages) getKeys(w http.ResponseWriter, r *http.Request) {
	me := p.RequireMe(w, r, keysPath)
	if me == nil {
		return
	}
	data := keysData{Form: newKeyForm("", false, defaultKeyExpiry)}
	p.renderKeys(w, r, me, &data, http.StatusOK, "", notice(r))
}

// renderKeys shows the keys page, with the page of keys the address names.
func (p *Pages) renderKeys(w http.ResponseWriter, r *http.Request, me *accountsv1.User, data *keysData, status int, errMsg, notice string) {
	token := r.URL.Query().Get("page")
	resp, err := p.acc.ListApiKeys(r.Context(), &accountsv1.ListApiKeysRequest{
		Parent:    me.GetName(),
		PageSize:  listPageSize,
		PageToken: token,
		OrderBy:   "create_time desc",
	})
	if err != nil && errMsg == "" {
		status, errMsg = web.Status(r, err)
	}
	now := time.Now()
	for _, k := range resp.GetApiKeys() {
		exp := k.GetExpireTime()
		data.Keys = append(data.Keys, keyRow{ApiKey: k, ID: lastSegment(k.GetName()), Expired: exp != nil && !exp.AsTime().After(now)})
	}
	data.Next, data.Paged = resp.GetNextPageToken(), token != ""
	v := p.View(me, "API keys", data)
	v.Error, v.Notice = errMsg, notice
	web.Render(w, r, p.keys, status, v)
}

func (p *Pages) postKey(w http.ResponseWriter, r *http.Request) {
	me := p.RequireMe(w, r, keysPath)
	if me == nil {
		return
	}
	err := web.ParseForm(w, r)
	form := newKeyForm(r.PostForm.Get("display_name"), r.PostForm.Get("read_only") != "", r.PostForm.Get("expires"))
	data := keysData{Form: form}
	if err == nil {
		var expire *timestamppb.Timestamp
		expire, err = keyExpireTime(form.Expires, time.Now())
		if err == nil {
			var resp *accountsv1.CreateApiKeyResponse
			resp, err = p.acc.CreateApiKey(r.Context(), &accountsv1.CreateApiKeyRequest{
				Parent: me.GetName(),
				ApiKey: &accountsv1.ApiKey{DisplayName: form.DisplayName, ReadOnly: form.ReadOnly, ExpireTime: expire},
			})
			if err == nil {
				// Shown here, not after a redirect: the secret must not be
				// in an address, and is never shown again.
				data = keysData{Secret: resp.GetSecret(), Created: resp.GetApiKey(), Form: newKeyForm("", false, defaultKeyExpiry)}
				p.renderKeys(w, r, me, &data, http.StatusOK, "", "")
				return
			}
		}
	}
	status, msg := web.Status(r, err)
	p.renderKeys(w, r, me, &data, status, msg, "")
}

// keyExpireTime turns an expiry choice into the time a key stops working.
func keyExpireTime(choice string, now time.Time) (*timestamppb.Timestamp, error) {
	if choice == "never" {
		return nil, nil
	}
	days, err := strconv.Atoi(choice)
	if err != nil || days <= 0 {
		return nil, errs.New(errs.InvalidArgument, "choose when the key expires")
	}
	return timestamppb.New(now.AddDate(0, 0, days)), nil
}

func (p *Pages) deleteKey(w http.ResponseWriter, r *http.Request) {
	me := p.RequireMe(w, r, keysPath)
	if me == nil {
		return
	}
	_, err := p.acc.DeleteApiKey(r.Context(), &accountsv1.DeleteApiKeyRequest{Name: me.GetName() + "/apiKeys/" + r.PathValue("key")})
	if err == nil {
		done(w, r, keysPath, "key-deleted")
		return
	}
	status, msg := web.Status(r, err)
	p.renderKeys(w, r, me, &keysData{Form: newKeyForm("", false, defaultKeyExpiry)}, status, msg, "")
}

type sessionsData struct {
	Sessions []sessionRow
	Next     string
	Paged    bool
}

type sessionRow struct {
	*accountsv1.Session
	ID string
	// Current is set for the session of the browser looking at the page.
	Current bool
}

func (p *Pages) getSessions(w http.ResponseWriter, r *http.Request) {
	me := p.RequireMe(w, r, sessionsPath)
	if me == nil {
		return
	}
	p.renderSessions(w, r, me, http.StatusOK, "", notice(r))
}

func (p *Pages) renderSessions(w http.ResponseWriter, r *http.Request, me *accountsv1.User, status int, errMsg, notice string) {
	token := r.URL.Query().Get("page")
	resp, err := p.acc.ListSessions(r.Context(), &accountsv1.ListSessionsRequest{
		Parent:    me.GetName(),
		PageSize:  listPageSize,
		PageToken: token,
		OrderBy:   "last_use_time desc",
	})
	if err != nil && errMsg == "" {
		status, errMsg = web.Status(r, err)
	}
	caller, _ := auth.Require(r.Context())
	data := sessionsData{Next: resp.GetNextPageToken(), Paged: token != ""}
	for _, s := range resp.GetSessions() {
		data.Sessions = append(data.Sessions, sessionRow{Session: s, ID: lastSegment(s.GetName()), Current: s.GetName() == caller.Credential})
	}
	v := p.View(me, "Sessions", data)
	v.Error, v.Notice = errMsg, notice
	web.Render(w, r, p.sessions, status, v)
}

func (p *Pages) deleteSession(w http.ResponseWriter, r *http.Request) {
	me := p.RequireMe(w, r, sessionsPath)
	if me == nil {
		return
	}
	_, err := p.acc.DeleteSession(r.Context(), &accountsv1.DeleteSessionRequest{Name: me.GetName() + "/sessions/" + r.PathValue("session")})
	if err == nil {
		done(w, r, sessionsPath, "session-ended")
		return
	}
	status, msg := web.Status(r, err)
	p.renderSessions(w, r, me, status, msg, "")
}

// lastSegment returns the ID at the end of a resource name.
func lastSegment(name string) string { return name[strings.LastIndexByte(name, '/')+1:] }
