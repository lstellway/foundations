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
	err := func(_ any, err error) error { return err }
	calls := []call{
		// Users.
		{"GetUser", users, errs.Internal, func(ctx context.Context) error {
			return err(f.s.GetUser(ctx, &accountsv1.GetUserRequest{Name: owner.GetName()}))
		}},
		{"ListUsers", []string{"admin"}, errs.Internal, func(ctx context.Context) error {
			return err(f.s.ListUsers(ctx, &accountsv1.ListUsersRequest{Filter: `email = "owner@example.com"`}))
		}},
		{"CreateUser", []string{"admin"}, errs.AlreadyExists, func(ctx context.Context) error {
			return err(f.s.CreateUser(ctx, &accountsv1.CreateUserRequest{User: &accountsv1.User{DisplayName: "Dup", Email: "owner@example.com"}}))
		}},
		{"UpdateUser", []string{"admin"}, errs.Aborted, func(ctx context.Context) error {
			// Users may rename themselves; this is someone else for all but admin.
			return err(f.s.UpdateUser(ctx, &accountsv1.UpdateUserRequest{User: &accountsv1.User{Name: admin.GetName(), DisplayName: "X", Etag: "stale"}}))
		}},
		{"DisableUser", []string{"admin"}, errs.Aborted, func(ctx context.Context) error {
			return err(f.s.DisableUser(ctx, &accountsv1.DisableUserRequest{Name: stranger.GetName(), Etag: "stale"}))
		}},
		{"EnableUser", []string{"admin"}, errs.Aborted, func(ctx context.Context) error {
			return err(f.s.EnableUser(ctx, &accountsv1.EnableUserRequest{Name: stranger.GetName(), Etag: "stale"}))
		}},
		// Workspaces.
		{"ListWorkspaces", users, errs.Internal, func(ctx context.Context) error {
			return err(f.s.ListWorkspaces(ctx, &accountsv1.ListWorkspacesRequest{}))
		}},
		{"CreateWorkspace", users, errs.Internal, func(ctx context.Context) error {
			return err(f.s.CreateWorkspace(ctx, &accountsv1.CreateWorkspaceRequest{Workspace: &accountsv1.Workspace{DisplayName: "Mine"}}))
		}},
		{"GetWorkspace", members, errs.Internal, func(ctx context.Context) error {
			return err(f.s.GetWorkspace(ctx, &accountsv1.GetWorkspaceRequest{Name: ws}))
		}},
		{"UpdateWorkspace", []string{"owner"}, errs.Aborted, func(ctx context.Context) error {
			return err(f.s.UpdateWorkspace(ctx, &accountsv1.UpdateWorkspaceRequest{Workspace: &accountsv1.Workspace{Name: ws, DisplayName: "X", Etag: "stale"}}))
		}},
		{"DeleteWorkspace", []string{"owner"}, errs.Aborted, func(ctx context.Context) error {
			return err(f.s.DeleteWorkspace(ctx, &accountsv1.DeleteWorkspaceRequest{Name: ws, Etag: "stale"}))
		}},
		// Members.
		{"ListMembers", members, errs.Internal, func(ctx context.Context) error {
			return err(f.s.ListMembers(ctx, &accountsv1.ListMembersRequest{Parent: ws, Filter: `role = ROLE_OWNER`}))
		}},
		{"GetMember", members, errs.Internal, func(ctx context.Context) error {
			return err(f.s.GetMember(ctx, &accountsv1.GetMemberRequest{Name: member(owner)}))
		}},
		{"CreateMember", []string{"owner"}, errs.AlreadyExists, func(ctx context.Context) error {
			return err(f.s.CreateMember(ctx, &accountsv1.CreateMemberRequest{Parent: ws, Member: &accountsv1.Member{User: viewer.GetName(), Role: accountsv1.Member_ROLE_EDITOR}}))
		}},
		{"UpdateMember", []string{"owner"}, errs.Aborted, func(ctx context.Context) error {
			return err(f.s.UpdateMember(ctx, &accountsv1.UpdateMemberRequest{Member: &accountsv1.Member{Name: member(viewer), Role: accountsv1.Member_ROLE_EDITOR, Etag: "stale"}}))
		}},
		{"DeleteMember", []string{"owner", "editor"}, errs.Aborted, func(ctx context.Context) error {
			// Owners remove anyone; members remove themselves.
			return err(f.s.DeleteMember(ctx, &accountsv1.DeleteMemberRequest{Name: member(editor), Etag: "stale"}))
		}},
		// API keys, all the owner's.
		{"CreateApiKey", []string{"owner"}, errs.InvalidArgument, func(ctx context.Context) error {
			return err(f.s.CreateApiKey(ctx, &accountsv1.CreateApiKeyRequest{Parent: owner.GetName(), ApiKey: &accountsv1.ApiKey{}}))
		}},
		{"GetApiKey", []string{"admin", "owner"}, errs.Internal, func(ctx context.Context) error {
			return err(f.s.GetApiKey(ctx, &accountsv1.GetApiKeyRequest{Name: key.GetName()}))
		}},
		{"ListApiKeys", []string{"admin", "owner"}, errs.Internal, func(ctx context.Context) error {
			return err(f.s.ListApiKeys(ctx, &accountsv1.ListApiKeysRequest{Parent: owner.GetName()}))
		}},
		{"DeleteApiKey", []string{"admin", "owner"}, errs.Aborted, func(ctx context.Context) error {
			return err(f.s.DeleteApiKey(ctx, &accountsv1.DeleteApiKeyRequest{Name: key.GetName(), Etag: "stale"}))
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
