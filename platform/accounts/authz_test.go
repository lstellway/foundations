package accounts

import (
	"context"
	"slices"
	"testing"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/apitest"
	"github.com/lstellway/foundations/platform/auth"
	"github.com/lstellway/foundations/platform/errs"
)

// TestAccess calls every method as every kind of caller. A permitted call
// is set up to fail after the access check where it would otherwise change
// something (a stale etag, a duplicate), so each call sees the same data.
func TestAccess(t *testing.T) {
	f := newFixture(t)
	admin := f.createUser("admin@example.com", true) // A member of no workspace below.
	owner := f.createUser("owner@example.com", false)
	editor := f.createUser("editor@example.com", false)
	viewer := f.createUser("viewer@example.com", false)
	stranger := f.createUser("stranger@example.com", false)
	ws := f.workspaceOf(owner, map[*accountsv1.User]accountsv1.Member_Role{
		editor: accountsv1.Member_ROLE_EDITOR,
		viewer: accountsv1.Member_ROLE_VIEWER,
	})
	member := func(u *accountsv1.User) string { return ws + "/members/" + u.GetName()[len("users/"):] }
	key := must[*accountsv1.CreateApiKeyResponse](t)(f.s.CreateApiKey(f.as(owner), &accountsv1.CreateApiKeyRequest{
		Parent: "users/me", ApiKey: &accountsv1.ApiKey{DisplayName: "Owner's key"},
	})).GetApiKey()
	sessionSecret, err := f.s.createSession(t.Context(), owner.GetName(), Client{})
	if err != nil {
		t.Fatal(err)
	}
	session := must[auth.Caller](t)(f.s.AuthenticateSession(t.Context(), sessionSecret)).Credential

	type call struct {
		// name is the method's name in the proto. Read-only keys may call
		// only methods marked NO_SIDE_EFFECTS.
		name string
		// allowed names the callers the call is for.
		allowed []string
		// permitted is the outcome of an allowed call: errs.Internal for
		// success, or the code it fails with after the access check.
		permitted errs.Code
		call      func(context.Context) error
	}
	members := []string{"owner", "editor", "viewer"}
	users := []string{"admin", "owner", "editor", "viewer", "stranger"}
	errOf := func(_ any, err error) error { return err }
	calls := []call{
		// Users.
		{"GetUser", users, errs.Internal, func(ctx context.Context) error {
			return errOf(f.s.GetUser(ctx, &accountsv1.GetUserRequest{Name: owner.GetName()}))
		}},
		{"ListUsers", []string{"admin"}, errs.Internal, func(ctx context.Context) error {
			return errOf(f.s.ListUsers(ctx, &accountsv1.ListUsersRequest{Filter: `email = "owner@example.com"`}))
		}},
		{"CreateUser", []string{"admin"}, errs.AlreadyExists, func(ctx context.Context) error {
			return errOf(f.s.CreateUser(ctx, &accountsv1.CreateUserRequest{User: &accountsv1.User{DisplayName: "Dup", Email: "owner@example.com"}}))
		}},
		{"UpdateUser", []string{"admin"}, errs.Aborted, func(ctx context.Context) error {
			// Users may rename themselves; this is someone else for all but admin.
			return errOf(f.s.UpdateUser(ctx, &accountsv1.UpdateUserRequest{User: &accountsv1.User{Name: admin.GetName(), DisplayName: "X", Etag: "stale"}}))
		}},
		{"DisableUser", []string{"admin"}, errs.Aborted, func(ctx context.Context) error {
			return errOf(f.s.DisableUser(ctx, &accountsv1.DisableUserRequest{Name: stranger.GetName(), Etag: "stale"}))
		}},
		{"EnableUser", []string{"admin"}, errs.Aborted, func(ctx context.Context) error {
			return errOf(f.s.EnableUser(ctx, &accountsv1.EnableUserRequest{Name: stranger.GetName(), Etag: "stale"}))
		}},
		// Workspaces.
		{"ListWorkspaces", users, errs.Internal, func(ctx context.Context) error {
			return errOf(f.s.ListWorkspaces(ctx, &accountsv1.ListWorkspacesRequest{}))
		}},
		{"CreateWorkspace", users, errs.Internal, func(ctx context.Context) error {
			return errOf(f.s.CreateWorkspace(ctx, &accountsv1.CreateWorkspaceRequest{Workspace: &accountsv1.Workspace{DisplayName: "Mine"}}))
		}},
		{"GetWorkspace", members, errs.Internal, func(ctx context.Context) error {
			return errOf(f.s.GetWorkspace(ctx, &accountsv1.GetWorkspaceRequest{Name: ws}))
		}},
		{"UpdateWorkspace", []string{"owner"}, errs.Aborted, func(ctx context.Context) error {
			return errOf(f.s.UpdateWorkspace(ctx, &accountsv1.UpdateWorkspaceRequest{Workspace: &accountsv1.Workspace{Name: ws, DisplayName: "X", Etag: "stale"}}))
		}},
		{"DeleteWorkspace", []string{"owner"}, errs.Aborted, func(ctx context.Context) error {
			return errOf(f.s.DeleteWorkspace(ctx, &accountsv1.DeleteWorkspaceRequest{Name: ws, Etag: "stale"}))
		}},
		// Members.
		{"ListMembers", members, errs.Internal, func(ctx context.Context) error {
			return errOf(f.s.ListMembers(ctx, &accountsv1.ListMembersRequest{Parent: ws, Filter: `role = ROLE_OWNER`}))
		}},
		{"GetMember", members, errs.Internal, func(ctx context.Context) error {
			return errOf(f.s.GetMember(ctx, &accountsv1.GetMemberRequest{Name: member(owner)}))
		}},
		{"CreateMember", []string{"owner"}, errs.AlreadyExists, func(ctx context.Context) error {
			return errOf(f.s.CreateMember(ctx, &accountsv1.CreateMemberRequest{Parent: ws, Member: &accountsv1.Member{User: viewer.GetName(), Role: accountsv1.Member_ROLE_EDITOR}}))
		}},
		{"UpdateMember", []string{"owner"}, errs.Aborted, func(ctx context.Context) error {
			return errOf(f.s.UpdateMember(ctx, &accountsv1.UpdateMemberRequest{Member: &accountsv1.Member{Name: member(viewer), Role: accountsv1.Member_ROLE_EDITOR, Etag: "stale"}}))
		}},
		{"DeleteMember", []string{"owner", "editor"}, errs.Aborted, func(ctx context.Context) error {
			// Owners remove anyone; members remove themselves.
			return errOf(f.s.DeleteMember(ctx, &accountsv1.DeleteMemberRequest{Name: member(editor), Etag: "stale"}))
		}},
		// API keys, all the owner's.
		{"CreateApiKey", []string{"owner"}, errs.InvalidArgument, func(ctx context.Context) error {
			return errOf(f.s.CreateApiKey(ctx, &accountsv1.CreateApiKeyRequest{Parent: owner.GetName(), ApiKey: &accountsv1.ApiKey{}}))
		}},
		{"GetApiKey", []string{"admin", "owner"}, errs.Internal, func(ctx context.Context) error {
			return errOf(f.s.GetApiKey(ctx, &accountsv1.GetApiKeyRequest{Name: key.GetName()}))
		}},
		{"ListApiKeys", []string{"admin", "owner"}, errs.Internal, func(ctx context.Context) error {
			return errOf(f.s.ListApiKeys(ctx, &accountsv1.ListApiKeysRequest{Parent: owner.GetName()}))
		}},
		{"DeleteApiKey", []string{"admin", "owner"}, errs.Aborted, func(ctx context.Context) error {
			return errOf(f.s.DeleteApiKey(ctx, &accountsv1.DeleteApiKeyRequest{Name: key.GetName(), Etag: "stale"}))
		}},
		// Sessions, all the owner's.
		{"GetSession", []string{"admin", "owner"}, errs.Internal, func(ctx context.Context) error {
			return errOf(f.s.GetSession(ctx, &accountsv1.GetSessionRequest{Name: session}))
		}},
		{"ListSessions", []string{"admin", "owner"}, errs.Internal, func(ctx context.Context) error {
			return errOf(f.s.ListSessions(ctx, &accountsv1.ListSessionsRequest{Parent: owner.GetName()}))
		}},
		{"DeleteSession", []string{"admin", "owner"}, errs.Aborted, func(ctx context.Context) error {
			return errOf(f.s.DeleteSession(ctx, &accountsv1.DeleteSessionRequest{Name: session, Etag: "stale"}))
		}},
	}

	callers := []struct {
		name string
		ctx  context.Context
		// readOnly callers are allowed what owner is, except writes.
		readOnly bool
	}{
		{"admin", f.as(admin), false},
		{"owner", f.as(owner), false},
		{"editor", f.as(editor), false},
		{"viewer", f.as(viewer), false},
		{"stranger", f.as(stranger), false},
		{"owner", f.readOnly(owner), true},
		{"", t.Context(), false}, // No credentials.
	}
	methods := apitest.Methods(t, "accounts.v1")
	var names []string
	for _, call := range calls {
		names = append(names, call.name)
	}
	apitest.CheckCovered(t, methods, names)
	for _, c := range callers {
		for _, call := range calls {
			md := methods[call.name]
			if md == nil {
				continue // Reported by CheckCovered.
			}
			want := call.permitted
			switch {
			case c.name == "":
				want = errs.Unauthenticated
			case !slices.Contains(call.allowed, c.name), c.readOnly && !apitest.ReadOnly(md):
				want = errs.PermissionDenied
			}
			desc := c.name
			if c.readOnly {
				desc += " (read-only key)"
			}
			err := call.call(c.ctx)
			switch {
			case want == errs.Internal && err != nil:
				t.Errorf("%s %s: %v", desc, call.name, err)
			case want != errs.Internal && errs.CodeOf(err) != want:
				t.Errorf("%s %s: error = %v, want %s", desc, call.name, err, want)
			}
		}
	}
}

// TestSignInAccess covers the methods the sign-in pages call, which are
// not in the API. Signing in, signing up and setting up are how a caller
// gets credentials, so they need none; their own rules (open registration,
// a setup secret, passwords on) are tested in signin_test.go. So is using
// a password link, whose secret is its credential. Setting passwords and
// starting setup are for the server's own tools only; changing a password
// is for its owner only; making password links is for admins.
func TestSignInAccess(t *testing.T) {
	f := newFixture(t)
	admin := f.withPassword("admin@example.com", true)
	f.s.cfg.Registration = RegistrationOpen
	anonymous := t.Context()

	for _, c := range []struct {
		name string
		call func(context.Context) error
		// want is the outcome for a caller without credentials.
		want errs.Code
	}{
		{"SignIn", func(ctx context.Context) error {
			_, err := f.s.SignIn(ctx, "admin@example.com", goodPassword, browser)
			return err
		}, errs.Internal},
		{"SignUp", func(ctx context.Context) error {
			_, err := f.s.SignUp(ctx, "New", "new@example.com", goodPassword, browser)
			return err
		}, errs.Internal},
		{"CheckSetup", func(ctx context.Context) error { return f.s.CheckSetup(ctx, "fnd_setup_x") }, errs.PermissionDenied},
		{"SignOut", func(ctx context.Context) error { return f.s.SignOut(ctx, "no such session") }, errs.Internal},
		{"SetPassword", func(ctx context.Context) error {
			return f.s.SetPassword(ctx, admin.GetName(), goodPassword)
		}, errs.Unauthenticated},
		{"StartSetup", func(ctx context.Context) error {
			_, err := f.s.StartSetup(ctx)
			return err
		}, errs.Unauthenticated},
		{"HasPassword", func(ctx context.Context) error {
			_, err := f.s.HasPassword(ctx)
			return err
		}, errs.Unauthenticated},
		{"ChangePassword", func(ctx context.Context) error {
			return f.s.ChangePassword(ctx, goodPassword, "another good password")
		}, errs.Unauthenticated},
		{"CreatePasswordLink", func(ctx context.Context) error {
			_, _, err := f.s.CreatePasswordLink(ctx, admin.GetName())
			return err
		}, errs.Unauthenticated},
		{"CheckPasswordLink", func(ctx context.Context) error {
			_, err := f.s.CheckPasswordLink(ctx, "fnd_password_x")
			return err
		}, errs.PermissionDenied},
		{"UsePasswordLink", func(ctx context.Context) error {
			_, err := f.s.UsePasswordLink(ctx, "fnd_password_x", goodPassword, browser)
			return err
		}, errs.PermissionDenied},
	} {
		if err := c.call(anonymous); errs.CodeOf(err) != c.want && !(c.want == errs.Internal && err == nil) {
			t.Errorf("%s without credentials: %v, want %v", c.name, err, c.want)
		}
	}

	// Even admins cannot set someone's password or start setup.
	if err := f.s.SetPassword(f.as(admin), admin.GetName(), goodPassword); errs.CodeOf(err) != errs.PermissionDenied {
		t.Errorf("SetPassword as admin: %v, want permission_denied", err)
	}
	if _, err := f.s.StartSetup(f.as(admin)); errs.CodeOf(err) != errs.PermissionDenied {
		t.Errorf("StartSetup as admin: %v, want permission_denied", err)
	}
	// Passwords are changed by their owner, never by the server's tools or
	// with a read-only key.
	if err := f.s.ChangePassword(f.system(), "", goodPassword); errs.CodeOf(err) != errs.FailedPrecondition {
		t.Errorf("ChangePassword as system: %v, want failed_precondition", err)
	}
	if _, err := f.s.HasPassword(f.system()); errs.CodeOf(err) != errs.FailedPrecondition {
		t.Errorf("HasPassword as system: %v, want failed_precondition", err)
	}
	if err := f.s.ChangePassword(f.readOnly(admin), goodPassword, "another good password"); errs.CodeOf(err) != errs.PermissionDenied {
		t.Errorf("ChangePassword with a read-only key: %v, want permission_denied", err)
	}
	// Password links are made by admins, with a key that may write, or by
	// the server's own tools.
	member := f.createUser("member@example.com", false)
	for desc, ctx := range map[string]context.Context{"a member": f.as(member), "an admin's read-only key": f.readOnly(admin)} {
		if _, _, err := f.s.CreatePasswordLink(ctx, member.GetName()); errs.CodeOf(err) != errs.PermissionDenied {
			t.Errorf("CreatePasswordLink as %s: %v, want permission_denied", desc, err)
		}
	}
	for desc, ctx := range map[string]context.Context{"an admin": f.as(admin), "the system": f.system()} {
		if _, _, err := f.s.CreatePasswordLink(ctx, member.GetName()); err != nil {
			t.Errorf("CreatePasswordLink as %s: %v", desc, err)
		}
	}
}

// TestListsStayInScope checks that no filter widens a list beyond what the
// caller may see.
func TestListsStayInScope(t *testing.T) {
	f := newFixture(t)
	alice := f.createUser("alice@example.com", false)
	bob := f.createUser("bob@example.com", false)
	f.workspaceOf(bob, nil)

	resp := must[*accountsv1.ListWorkspacesResponse](t)(f.s.ListWorkspaces(f.as(alice), &accountsv1.ListWorkspacesRequest{
		Filter: `display_name != "" OR NOT display_name != ""`,
	}))
	if len(resp.GetWorkspaces()) != 1 || resp.GetWorkspaces()[0].GetDisplayName() != personalWorkspaceName {
		t.Errorf("alice's workspaces = %v, want only her personal one", resp.GetWorkspaces())
	}

	// A page token from one caller's list does not work in another's.
	f.workspaceOf(alice, nil)
	first := must[*accountsv1.ListWorkspacesResponse](t)(f.s.ListWorkspaces(f.as(alice), &accountsv1.ListWorkspacesRequest{PageSize: 1}))
	_, err := f.s.ListWorkspaces(f.as(bob), &accountsv1.ListWorkspacesRequest{PageSize: 1, PageToken: first.GetNextPageToken()})
	wantCode(t, err, errs.InvalidArgument)

	// "users/me" in a filter needs a user.
	_, err = f.s.ListMembers(auth.NewContext(t.Context(), auth.SystemCaller), &accountsv1.ListMembersRequest{
		Parent: resp.GetWorkspaces()[0].GetName(), Filter: `user = "users/me"`,
	})
	wantCode(t, err, errs.FailedPrecondition)
}
