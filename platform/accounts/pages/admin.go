package pages

import (
	"net/http"
	"strconv"
	"time"

	"google.golang.org/protobuf/types/known/fieldmaskpb"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/errs"
	"github.com/lstellway/foundations/platform/web"
)

// The admin pages: the list of users, adding one, and each user's page,
// where admins change their profile, role and status and make password
// links. The service decides who may do each; these pages only offer it.

const adminUsersPath = "/admin/users"

func adminUserPath(id string) string { return adminUsersPath + "/" + id }

// passwordLink is a password link just made, shown this once.
type passwordLink struct {
	User       *accountsv1.User
	ID         string
	URL        string
	ExpireTime time.Time
	// Added is set when the user was just added.
	Added bool
}

// makePasswordLink makes a password link for the user named name.
func (p *Pages) makePasswordLink(r *http.Request, name string) (*passwordLink, error) {
	link, err := p.acc.CreatePasswordLink(r.Context(), name)
	if err != nil {
		return nil, err
	}
	return &passwordLink{
		User:       link.User,
		ID:         lastSegment(name),
		URL:        PasswordLink(p.site.URL, link.Secret),
		ExpireTime: link.ExpireTime,
	}, nil
}

type adminUsersData struct {
	Users []adminUserRow
	Next  string
	Paged bool
	Form  newUserForm
	// Created is the user just added, and Link the password link made for
	// them, if one was.
	Created   *accountsv1.User
	CreatedID string
	Link      *passwordLink
	// Passwords is set when signing in with a password is on.
	Passwords bool
}

type adminUserRow struct {
	*accountsv1.User
	ID       string
	Disabled bool
}

type newUserForm struct {
	DisplayName, Email string
	Admin              bool
}

func (p *Pages) getAdminUsers(w http.ResponseWriter, r *http.Request) {
	me := p.RequireMe(w, r, adminUsersPath)
	if me == nil {
		return
	}
	p.renderAdminUsers(w, r, me, &adminUsersData{}, http.StatusOK, "", notice(r))
}

// renderAdminUsers shows the users page, with the page of users the
// address names, or only the reason the list failed.
func (p *Pages) renderAdminUsers(w http.ResponseWriter, r *http.Request, me *accountsv1.User, data *adminUsersData, status int, errMsg, notice string) {
	token := r.URL.Query().Get("page")
	resp, err := p.acc.ListUsers(r.Context(), &accountsv1.ListUsersRequest{
		PageSize:  listPageSize,
		PageToken: token,
		OrderBy:   "email",
	})
	if err != nil {
		if errMsg == "" {
			status, errMsg = web.Status(r, err)
		}
		p.showMessage(w, r, status, "Users", errMsg)
		return
	}
	for _, u := range resp.GetUsers() {
		data.Users = append(data.Users, adminUserRow{User: u, ID: lastSegment(u.GetName()), Disabled: u.GetState() != accountsv1.User_STATE_ACTIVE})
	}
	data.Next, data.Paged = resp.GetNextPageToken(), token != ""
	data.Passwords = p.acc.SignInOptions().Passwords
	v := p.View(me, "Users", data)
	v.Error, v.Notice = errMsg, notice
	web.Render(w, r, p.adminUsers, status, v)
}

// postAdminUser adds a user and, when passwords are on, makes them a
// password link.
func (p *Pages) postAdminUser(w http.ResponseWriter, r *http.Request) {
	me := p.RequireMe(w, r, adminUsersPath)
	if me == nil {
		return
	}
	err := web.ParseForm(w, r)
	data := adminUsersData{Form: newUserForm{
		DisplayName: r.PostForm.Get("display_name"),
		Email:       r.PostForm.Get("email"),
		Admin:       r.PostForm.Get("admin") != "",
	}}
	if err == nil {
		var resp *accountsv1.CreateUserResponse
		resp, err = p.acc.CreateUser(r.Context(), &accountsv1.CreateUserRequest{
			User: &accountsv1.User{DisplayName: data.Form.DisplayName, Email: data.Form.Email, Admin: data.Form.Admin},
		})
		if err == nil {
			created := resp.GetUser()
			data = adminUsersData{Created: created, CreatedID: lastSegment(created.GetName())}
			if p.acc.SignInOptions().Passwords {
				// Shown here, not after a redirect: the link must not be
				// in an address, and is never shown again.
				data.Link, err = p.makePasswordLink(r, created.GetName())
				if err == nil {
					data.Link.Added = true
				}
			}
			if err == nil {
				p.renderAdminUsers(w, r, me, &data, http.StatusOK, "", "")
				return
			}
		}
	}
	status, msg := web.Status(r, err)
	p.renderAdminUsers(w, r, me, &data, status, msg, "")
}

type adminUserData struct {
	User     *accountsv1.User
	ID       string
	Disabled bool
	// Self is set on the signed-in admin's own page.
	Self bool
	// Form is what the profile form holds: the user's name and email, or
	// what was typed when saving them failed.
	Form      newUserForm
	Link      *passwordLink
	Passwords bool
}

func (p *Pages) getAdminUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("user")
	me := p.RequireMe(w, r, adminUserPath(id))
	if me == nil {
		return
	}
	p.renderAdminUser(w, r, me, id, &adminUserData{}, http.StatusOK, "", notice(r))
}

// renderAdminUser shows the page of the user with id, or only the reason
// it cannot.
func (p *Pages) renderAdminUser(w http.ResponseWriter, r *http.Request, me *accountsv1.User, id string, data *adminUserData, status int, errMsg, notice string) {
	user, err := p.findUser(r, "users/"+id)
	if err != nil {
		if errMsg == "" {
			status, errMsg = web.Status(r, err)
		}
		p.showMessage(w, r, status, "Users", errMsg)
		return
	}
	data.User, data.ID = user, id
	data.Disabled = user.GetState() != accountsv1.User_STATE_ACTIVE
	data.Self = user.GetName() == me.GetName()
	if data.Form == (newUserForm{}) {
		data.Form = newUserForm{DisplayName: user.GetDisplayName(), Email: user.GetEmail()}
	}
	data.Passwords = p.acc.SignInOptions().Passwords
	v := p.View(me, user.GetDisplayName(), data)
	v.Error, v.Notice = errMsg, notice
	web.Render(w, r, p.adminUser, status, v)
}

// findUser returns the user named name, through ListUsers rather than
// GetUser: GetUser shows anyone a user's name, but only admins may list
// users, so the service refuses the page to everyone else.
func (p *Pages) findUser(r *http.Request, name string) (*accountsv1.User, error) {
	resp, err := p.acc.ListUsers(r.Context(), &accountsv1.ListUsersRequest{
		Filter:   "name = " + strconv.Quote(name),
		PageSize: 1,
	})
	if err != nil {
		return nil, err
	}
	if len(resp.GetUsers()) == 0 {
		return nil, errs.New(errs.NotFound, "user %q not found", name)
	}
	return resp.GetUsers()[0], nil
}

// adminChange reads the form, runs change on the user in the address, and
// sends the browser back to their page with the "done" value change
// returns, or shows why it failed.
func (p *Pages) adminChange(w http.ResponseWriter, r *http.Request, change func(name string) (string, error)) {
	id := r.PathValue("user")
	me := p.RequireMe(w, r, adminUserPath(id))
	if me == nil {
		return
	}
	err := web.ParseForm(w, r)
	if err == nil {
		var what string
		if what, err = change("users/" + id); err == nil {
			done(w, r, adminUserPath(id), what)
			return
		}
	}
	status, msg := web.Status(r, err)
	p.renderAdminUser(w, r, me, id, &adminUserData{}, status, msg, "")
}

func (p *Pages) postAdminProfile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("user")
	me := p.RequireMe(w, r, adminUserPath(id))
	if me == nil {
		return
	}
	err := web.ParseForm(w, r)
	form := newUserForm{DisplayName: r.PostForm.Get("display_name"), Email: r.PostForm.Get("email")}
	if err == nil {
		_, err = p.acc.UpdateUser(r.Context(), &accountsv1.UpdateUserRequest{
			User:       &accountsv1.User{Name: "users/" + id, DisplayName: form.DisplayName, Email: form.Email},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"display_name", "email"}},
		})
		if err == nil {
			done(w, r, adminUserPath(id), "profile")
			return
		}
	}
	status, msg := web.Status(r, err)
	p.renderAdminUser(w, r, me, id, &adminUserData{Form: form}, status, msg, "")
}

func (p *Pages) postAdminRole(w http.ResponseWriter, r *http.Request) {
	p.adminChange(w, r, func(name string) (string, error) {
		admin := r.PostForm.Get("admin") == "on"
		_, err := p.acc.UpdateUser(r.Context(), &accountsv1.UpdateUserRequest{
			User:       &accountsv1.User{Name: name, Admin: admin},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"admin"}},
		})
		if admin {
			return "admin-on", err
		}
		return "admin-off", err
	})
}

func (p *Pages) postAdminDisable(w http.ResponseWriter, r *http.Request) {
	p.adminChange(w, r, func(name string) (string, error) {
		_, err := p.acc.DisableUser(r.Context(), &accountsv1.DisableUserRequest{Name: name})
		return "disabled", err
	})
}

func (p *Pages) postAdminEnable(w http.ResponseWriter, r *http.Request) {
	p.adminChange(w, r, func(name string) (string, error) {
		_, err := p.acc.EnableUser(r.Context(), &accountsv1.EnableUserRequest{Name: name})
		return "enabled", err
	})
}

// postAdminPasswordLink makes a password link and shows it, this once.
func (p *Pages) postAdminPasswordLink(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("user")
	me := p.RequireMe(w, r, adminUserPath(id))
	if me == nil {
		return
	}
	data := &adminUserData{}
	err := web.ParseForm(w, r)
	if err == nil {
		data.Link, err = p.makePasswordLink(r, "users/"+id)
		if err == nil {
			p.renderAdminUser(w, r, me, id, data, http.StatusOK, "", "")
			return
		}
	}
	status, msg := web.Status(r, err)
	p.renderAdminUser(w, r, me, id, &adminUserData{}, status, msg, "")
}
