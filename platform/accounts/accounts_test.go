package accounts

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/testing/protocmp"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/accounts/storage/memory"
	"github.com/lstellway/foundations/platform/auth"
	"github.com/lstellway/foundations/platform/errs"
	"github.com/lstellway/foundations/platform/fieldmask"
	"github.com/lstellway/foundations/platform/memdb"
	"github.com/lstellway/foundations/platform/pagination"
)

var epoch = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// testArgon makes password hashing fast in tests. Production settings are
// tested once, in TestDefaultArgon.
var testArgon = argonParams{time: 1, memory: 64, threads: 1}

type fixture struct {
	t       *testing.T
	s       *Service
	content *fakeContent
	now     time.Time
}

func newFixture(t *testing.T) *fixture {
	f := &fixture{t: t, content: &fakeContent{}, now: epoch}
	pager, err := pagination.NewPager(pagination.NewKey())
	if err != nil {
		t.Fatal(err)
	}
	f.s = New(memory.New(new(memdb.DB)), pager, Config{}, f.content)
	f.s.now = func() time.Time { return f.now }
	f.s.hasher = newHasher(testArgon)
	return f
}

// fakeContent is an app's data: a set of workspaces that hold some.
type fakeContent struct {
	holds map[string]bool
}

func (c *fakeContent) HasContent(_ context.Context, workspace string) (bool, error) {
	return c.holds[workspace], nil
}

func (c *fakeContent) DeleteContent(_ context.Context, workspace string) error {
	delete(c.holds, workspace)
	return nil
}

func (f *fixture) as(user *accountsv1.User) context.Context {
	return auth.NewContext(f.t.Context(), auth.Caller{User: user.GetName()})
}

func (f *fixture) readOnly(user *accountsv1.User) context.Context {
	return auth.NewContext(f.t.Context(), auth.Caller{User: user.GetName(), ReadOnly: true})
}

func (f *fixture) system() context.Context {
	return auth.NewContext(f.t.Context(), auth.SystemCaller)
}

func (f *fixture) createUser(email string, admin bool) *accountsv1.User {
	f.t.Helper()
	resp, err := f.s.CreateUser(f.system(), &accountsv1.CreateUserRequest{
		User: &accountsv1.User{DisplayName: email, Email: email, Admin: admin},
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return resp.GetUser()
}

// workspaceOf returns a workspace owned by user, with members added in the
// given roles.
func (f *fixture) workspaceOf(owner *accountsv1.User, members map[*accountsv1.User]accountsv1.Member_Role) string {
	f.t.Helper()
	resp, err := f.s.CreateWorkspace(f.as(owner), &accountsv1.CreateWorkspaceRequest{
		Workspace: &accountsv1.Workspace{DisplayName: "Shared"},
	})
	if err != nil {
		f.t.Fatal(err)
	}
	name := resp.GetWorkspace().GetName()
	for user, role := range members {
		if _, err := f.s.CreateMember(f.as(owner), &accountsv1.CreateMemberRequest{
			Parent: name, Member: &accountsv1.Member{User: user.GetName(), Role: role},
		}); err != nil {
			f.t.Fatal(err)
		}
	}
	return name
}

func wantCode(t *testing.T, err error, want errs.Code) {
	t.Helper()
	if got := errs.CodeOf(err); err == nil || got != want {
		t.Errorf("error = %v, want code %s", err, want)
	}
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func TestCreateUser(t *testing.T) {
	f := newFixture(t)
	admin := f.createUser("Admin@Example.com ", true)
	if admin.GetEmail() != "admin@example.com" || admin.GetState() != accountsv1.User_STATE_ACTIVE {
		t.Errorf("created %v; want lower-case email and STATE_ACTIVE", admin)
	}

	// Every user gets a personal workspace they own.
	list := must[*accountsv1.ListWorkspacesResponse](t)(f.s.ListWorkspaces(f.as(admin), &accountsv1.ListWorkspacesRequest{}))
	if len(list.GetWorkspaces()) != 1 || list.GetWorkspaces()[0].GetDisplayName() != personalWorkspaceName {
		t.Fatalf("workspaces = %v, want one personal workspace", list.GetWorkspaces())
	}
	if _, err := f.s.Authorize(f.as(admin), list.GetWorkspaces()[0].GetName(), ownerRole); err != nil {
		t.Errorf("not the owner of their personal workspace: %v", err)
	}

	member := f.createUser("member@example.com", false)
	create := func(ctx context.Context, u *accountsv1.User) error {
		_, err := f.s.CreateUser(ctx, &accountsv1.CreateUserRequest{User: u})
		return err
	}
	valid := &accountsv1.User{DisplayName: "New", Email: "new@example.com"}
	wantCode(t, create(t.Context(), valid), errs.Unauthenticated)
	wantCode(t, create(f.as(member), valid), errs.PermissionDenied)
	wantCode(t, create(f.readOnly(admin), valid), errs.PermissionDenied)
	wantCode(t, create(f.as(admin), &accountsv1.User{DisplayName: "Dup", Email: "MEMBER@example.com"}), errs.AlreadyExists)
	wantCode(t, create(f.as(admin), &accountsv1.User{DisplayName: "Bad", Email: "Name <a@example.com>"}), errs.InvalidArgument)
	wantCode(t, create(f.as(admin), &accountsv1.User{Email: "x@example.com"}), errs.InvalidArgument)
	if err := create(f.as(admin), valid); err != nil {
		t.Errorf("admin creating a user: %v", err)
	}
}

func TestGetUser(t *testing.T) {
	f := newFixture(t)
	admin := f.createUser("admin@example.com", true)
	alice := f.createUser("alice@example.com", false)
	bob := f.createUser("bob@example.com", false)
	get := func(ctx context.Context, name string) (*accountsv1.User, error) {
		resp, err := f.s.GetUser(ctx, &accountsv1.GetUserRequest{Name: name})
		return resp.GetUser(), err
	}

	me := must[*accountsv1.User](t)(get(f.as(alice), "users/me"))
	if diff := cmp.Diff(alice, me, protocmp.Transform()); diff != "" {
		t.Errorf("users/me mismatch (-want +got):\n%s", diff)
	}
	// Others see who bob is, but not his email, role or state.
	other := must[*accountsv1.User](t)(get(f.as(alice), bob.GetName()))
	want := &accountsv1.User{Name: bob.GetName(), DisplayName: bob.GetDisplayName()}
	if diff := cmp.Diff(want, other, protocmp.Transform()); diff != "" {
		t.Errorf("another user mismatch (-want +got):\n%s", diff)
	}
	// Admins and the system see everything.
	for _, ctx := range []context.Context{f.as(admin), f.system()} {
		full := must[*accountsv1.User](t)(get(ctx, bob.GetName()))
		if diff := cmp.Diff(bob, full, protocmp.Transform()); diff != "" {
			t.Errorf("as admin or system, mismatch (-want +got):\n%s", diff)
		}
	}

	_, err := get(f.as(alice), "users/missing")
	wantCode(t, err, errs.NotFound)
	_, err = get(f.system(), "users/me")
	wantCode(t, err, errs.FailedPrecondition)
	_, err = get(t.Context(), "users/me")
	wantCode(t, err, errs.Unauthenticated)
}

func TestListUsers(t *testing.T) {
	f := newFixture(t)
	admin := f.createUser("admin@example.com", true)
	member := f.createUser("member@example.com", false)
	f.createUser("other@example.com", false)
	list := func(ctx context.Context, req *accountsv1.ListUsersRequest) ([]string, error) {
		resp, err := f.s.ListUsers(ctx, req)
		var emails []string
		for _, u := range resp.GetUsers() {
			emails = append(emails, u.GetEmail())
		}
		return emails, err
	}

	resp := must[*accountsv1.ListUsersResponse](t)(f.s.ListUsers(f.as(admin), &accountsv1.ListUsersRequest{PageSize: 1}))
	if len(resp.GetUsers()) != 1 || resp.GetNextPageToken() == "" {
		t.Errorf("first page = %v, %q; want one user and a token", resp.GetUsers(), resp.GetNextPageToken())
	}

	for filter, want := range map[string][]string{
		`email = "member@example.com"`:          {"member@example.com"},
		`email = "MEMBER@Example.com"`:          {"member@example.com"}, // Emails compare in lower case.
		`email = "nobody@example.com"`:          nil,
		`admin = false`:                         {"member@example.com", "other@example.com"},
		`admin = true AND state = STATE_ACTIVE`: {"admin@example.com"},
	} {
		got, err := list(f.as(admin), &accountsv1.ListUsersRequest{Filter: filter})
		if err != nil {
			t.Fatalf("%s: %v", filter, err)
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("%s: mismatch (-want +got):\n%s", filter, diff)
		}
	}
	got := must[[]string](t)(list(f.as(admin), &accountsv1.ListUsersRequest{OrderBy: "email desc"}))
	if diff := cmp.Diff([]string{"other@example.com", "member@example.com", "admin@example.com"}, got); diff != "" {
		t.Errorf("order_by email desc: mismatch (-want +got):\n%s", diff)
	}

	// Only admins list users, whatever the filter says.
	for _, filter := range []string{"", `email = "member@example.com"`} {
		_, err := list(f.as(member), &accountsv1.ListUsersRequest{Filter: filter})
		wantCode(t, err, errs.PermissionDenied)
	}
	_, err := list(f.as(admin), &accountsv1.ListUsersRequest{Filter: `etag = "x"`})
	wantCode(t, err, errs.InvalidArgument)
}

func TestUpdateUser(t *testing.T) {
	f := newFixture(t)
	admin := f.createUser("admin@example.com", true)
	member := f.createUser("member@example.com", false)
	update := func(ctx context.Context, u *accountsv1.User, paths ...string) (*accountsv1.User, error) {
		resp, err := f.s.UpdateUser(ctx, &accountsv1.UpdateUserRequest{
			User: u, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths},
		})
		return resp.GetUser(), err
	}

	renamed := must[*accountsv1.User](t)(update(f.as(member), &accountsv1.User{Name: "users/me", DisplayName: "Renamed"}))
	if renamed.GetDisplayName() != "Renamed" || renamed.GetName() != member.GetName() {
		t.Errorf("self rename = %v", renamed)
	}
	same := must[*accountsv1.User](t)(update(f.as(member), &accountsv1.User{Name: "users/me", DisplayName: "Renamed"}))
	if same.GetEtag() != renamed.GetEtag() {
		t.Error("an update that changes nothing changed the etag")
	}

	_, err := update(f.as(member), &accountsv1.User{Name: "users/me", Email: "new@example.com"})
	wantCode(t, err, errs.PermissionDenied)
	_, err = update(f.as(member), &accountsv1.User{Name: "users/me", Admin: true})
	wantCode(t, err, errs.PermissionDenied)
	_, err = update(f.as(member), &accountsv1.User{Name: admin.GetName(), DisplayName: "Nope"})
	wantCode(t, err, errs.PermissionDenied)
	_, err = update(f.readOnly(member), &accountsv1.User{Name: "users/me", DisplayName: "Nope"})
	wantCode(t, err, errs.PermissionDenied)
	_, err = update(f.as(member), &accountsv1.User{Name: "users/me", DisplayName: "Old", Etag: "stale"})
	wantCode(t, err, errs.Aborted)

	// The last active admin cannot be demoted, and admins cannot demote
	// themselves.
	_, err = update(f.system(), &accountsv1.User{Name: admin.GetName()}, "admin")
	wantCode(t, err, errs.FailedPrecondition)
	_, err = update(f.as(admin), &accountsv1.User{Name: "users/me"}, "admin")
	wantCode(t, err, errs.PermissionDenied)
	// State changes only through DisableUser and EnableUser.
	_, err = update(f.as(admin), &accountsv1.User{Name: member.GetName()}, "state")
	wantCode(t, err, errs.InvalidArgument)

	promoted := must[*accountsv1.User](t)(update(f.as(admin), &accountsv1.User{
		Name: member.GetName(), Admin: true, Email: "Promoted@example.com",
	}))
	if !promoted.GetAdmin() || promoted.GetEmail() != "promoted@example.com" {
		t.Errorf("admin update = %v", promoted)
	}
	_, err = update(f.as(admin), &accountsv1.User{Name: admin.GetName()}, "admin")
	wantCode(t, err, errs.PermissionDenied) // Still themselves, though another admin exists.
	_, err = update(f.as(member), &accountsv1.User{Name: admin.GetName()}, "admin")
	if err != nil {
		t.Errorf("demoting an admin when another exists: %v", err)
	}
	_, err = update(f.as(member), &accountsv1.User{Name: admin.GetName(), Email: "promoted@example.com"})
	wantCode(t, err, errs.AlreadyExists)
}

func TestDisableAndEnableUser(t *testing.T) {
	f := newFixture(t)
	admin := f.createUser("admin@example.com", true)
	member := f.createUser("member@example.com", false)
	disable := func(ctx context.Context, name, etag string) (*accountsv1.User, error) {
		resp, err := f.s.DisableUser(ctx, &accountsv1.DisableUserRequest{Name: name, Etag: etag})
		return resp.GetUser(), err
	}
	enable := func(ctx context.Context, name string) (*accountsv1.User, error) {
		resp, err := f.s.EnableUser(ctx, &accountsv1.EnableUserRequest{Name: name})
		return resp.GetUser(), err
	}

	_, err := disable(f.as(member), member.GetName(), "")
	wantCode(t, err, errs.PermissionDenied)
	_, err = disable(f.readOnly(admin), member.GetName(), "")
	wantCode(t, err, errs.PermissionDenied)
	_, err = disable(f.as(admin), member.GetName(), "stale")
	wantCode(t, err, errs.Aborted)
	_, err = disable(f.as(admin), "users/missing", "")
	wantCode(t, err, errs.NotFound)

	f.now = epoch.Add(time.Minute)
	disabled := must[*accountsv1.User](t)(disable(f.as(admin), member.GetName(), member.GetEtag()))
	if disabled.GetState() != accountsv1.User_STATE_DISABLED || disabled.GetEtag() == member.GetEtag() ||
		!disabled.GetUpdateTime().AsTime().Equal(f.now) {
		t.Errorf("disabled = %v; want STATE_DISABLED, a new etag and update_time", disabled)
	}
	again := must[*accountsv1.User](t)(disable(f.as(admin), member.GetName(), ""))
	if again.GetEtag() != disabled.GetEtag() {
		t.Error("disabling a disabled user changed its etag")
	}
	enabled := must[*accountsv1.User](t)(enable(f.as(admin), member.GetName()))
	if enabled.GetState() != accountsv1.User_STATE_ACTIVE {
		t.Errorf("enabled = %v; want STATE_ACTIVE", enabled)
	}

	// The last active admin cannot be disabled, and admins cannot disable
	// themselves.
	_, err = disable(f.system(), admin.GetName(), "")
	wantCode(t, err, errs.FailedPrecondition)
	must[*accountsv1.UpdateUserResponse](t)(f.s.UpdateUser(f.as(admin), &accountsv1.UpdateUserRequest{
		User: &accountsv1.User{Name: member.GetName(), Admin: true}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"admin"}},
	}))
	_, err = disable(f.as(admin), "users/me", "")
	wantCode(t, err, errs.PermissionDenied)
}

func TestAuthorize(t *testing.T) {
	f := newFixture(t)
	owner := f.createUser("owner@example.com", false)
	editor := f.createUser("editor@example.com", false)
	viewer := f.createUser("viewer@example.com", false)
	stranger := f.createUser("stranger@example.com", true) // Admins get no access to others' workspaces.
	ws := f.workspaceOf(owner, map[*accountsv1.User]accountsv1.Member_Role{
		editor: accountsv1.Member_ROLE_EDITOR,
		viewer: accountsv1.Member_ROLE_VIEWER,
	})

	tests := []struct {
		desc string
		ctx  context.Context
		need accountsv1.Member_Role
		want errs.Code // Internal means no error.
	}{
		{"owner as owner", f.as(owner), ownerRole, errs.Internal},
		{"editor as editor", f.as(editor), accountsv1.Member_ROLE_EDITOR, errs.Internal},
		{"editor as owner", f.as(editor), ownerRole, errs.PermissionDenied},
		{"viewer as viewer", f.as(viewer), accountsv1.Member_ROLE_VIEWER, errs.Internal},
		{"viewer as editor", f.as(viewer), accountsv1.Member_ROLE_EDITOR, errs.PermissionDenied},
		{"stranger", f.as(stranger), accountsv1.Member_ROLE_VIEWER, errs.PermissionDenied},
		{"read-only key reads", f.readOnly(owner), accountsv1.Member_ROLE_VIEWER, errs.Internal},
		{"read-only key writes", f.readOnly(owner), accountsv1.Member_ROLE_EDITOR, errs.PermissionDenied},
		{"system", f.system(), ownerRole, errs.Internal},
		{"no credentials", t.Context(), accountsv1.Member_ROLE_VIEWER, errs.Unauthenticated},
	}
	for _, tt := range tests {
		_, err := f.s.Authorize(tt.ctx, ws, tt.need)
		if tt.want == errs.Internal {
			if err != nil {
				t.Errorf("%s: %v", tt.desc, err)
			}
			continue
		}
		if errs.CodeOf(err) != tt.want {
			t.Errorf("%s: error = %v, want %s", tt.desc, err, tt.want)
		}
	}

	// A workspace that does not exist looks the same as one you're not in.
	_, err := f.s.Authorize(f.as(owner), "workspaces/missing", accountsv1.Member_ROLE_VIEWER)
	wantCode(t, err, errs.PermissionDenied)
}

func TestWorkspaces(t *testing.T) {
	f := newFixture(t)
	owner := f.createUser("owner@example.com", false)
	viewer := f.createUser("viewer@example.com", false)
	stranger := f.createUser("stranger@example.com", false)
	ws := f.workspaceOf(owner, map[*accountsv1.User]accountsv1.Member_Role{viewer: accountsv1.Member_ROLE_VIEWER})

	if _, err := f.s.GetWorkspace(f.as(viewer), &accountsv1.GetWorkspaceRequest{Name: ws}); err != nil {
		t.Errorf("viewer getting workspace: %v", err)
	}
	_, err := f.s.GetWorkspace(f.as(stranger), &accountsv1.GetWorkspaceRequest{Name: ws})
	wantCode(t, err, errs.PermissionDenied)

	list := must[*accountsv1.ListWorkspacesResponse](t)(f.s.ListWorkspaces(f.as(viewer), &accountsv1.ListWorkspacesRequest{}))
	if len(list.GetWorkspaces()) != 2 { // Personal and shared.
		t.Errorf("viewer's workspaces = %v, want 2", list.GetWorkspaces())
	}
	list = must[*accountsv1.ListWorkspacesResponse](t)(f.s.ListWorkspaces(f.as(stranger), &accountsv1.ListWorkspacesRequest{}))
	if len(list.GetWorkspaces()) != 1 {
		t.Errorf("stranger's workspaces = %v, want only their own", list.GetWorkspaces())
	}

	rename := &accountsv1.UpdateWorkspaceRequest{Workspace: &accountsv1.Workspace{Name: ws, DisplayName: "Renamed"}}
	_, err = f.s.UpdateWorkspace(f.as(viewer), rename)
	wantCode(t, err, errs.PermissionDenied)
	renamed := must[*accountsv1.UpdateWorkspaceResponse](t)(f.s.UpdateWorkspace(f.as(owner), rename))
	if renamed.GetWorkspace().GetDisplayName() != "Renamed" {
		t.Errorf("renamed = %v", renamed.GetWorkspace())
	}

	_, err = f.s.CreateWorkspace(f.readOnly(owner), &accountsv1.CreateWorkspaceRequest{Workspace: &accountsv1.Workspace{DisplayName: "X"}})
	wantCode(t, err, errs.PermissionDenied)
	_, err = f.s.CreateWorkspace(f.as(owner), &accountsv1.CreateWorkspaceRequest{Workspace: &accountsv1.Workspace{}})
	wantCode(t, err, errs.InvalidArgument)
}

func TestDeleteWorkspace(t *testing.T) {
	f := newFixture(t)
	owner := f.createUser("owner@example.com", false)
	editor := f.createUser("editor@example.com", false)
	ws := f.workspaceOf(owner, map[*accountsv1.User]accountsv1.Member_Role{editor: accountsv1.Member_ROLE_EDITOR})
	f.content.holds = map[string]bool{ws: true}

	del := func(ctx context.Context, force bool) error {
		_, err := f.s.DeleteWorkspace(ctx, &accountsv1.DeleteWorkspaceRequest{Name: ws, Force: force})
		return err
	}
	wantCode(t, del(f.as(editor), true), errs.PermissionDenied)
	wantCode(t, del(f.as(owner), false), errs.FailedPrecondition)
	if err := del(f.as(owner), true); err != nil {
		t.Fatal(err)
	}
	if f.content.holds[ws] {
		t.Error("force did not delete the workspace's content")
	}
	// Its members went with it.
	_, err := f.s.GetWorkspace(f.as(owner), &accountsv1.GetWorkspaceRequest{Name: ws})
	wantCode(t, err, errs.PermissionDenied)
}

func TestMembers(t *testing.T) {
	f := newFixture(t)
	owner := f.createUser("owner@example.com", false)
	editor := f.createUser("editor@example.com", false)
	viewer := f.createUser("viewer@example.com", false)
	ws := f.workspaceOf(owner, map[*accountsv1.User]accountsv1.Member_Role{
		editor: accountsv1.Member_ROLE_EDITOR,
		viewer: accountsv1.Member_ROLE_VIEWER,
	})
	newcomer := f.createUser("new@example.com", false)
	add := func(ctx context.Context, user string, role accountsv1.Member_Role) error {
		_, err := f.s.CreateMember(ctx, &accountsv1.CreateMemberRequest{
			Parent: ws, Member: &accountsv1.Member{User: user, Role: role},
		})
		return err
	}
	wantCode(t, add(f.as(editor), newcomer.GetName(), accountsv1.Member_ROLE_VIEWER), errs.PermissionDenied)
	wantCode(t, add(f.as(owner), viewer.GetName(), accountsv1.Member_ROLE_VIEWER), errs.AlreadyExists)
	wantCode(t, add(f.as(owner), "users/missing", accountsv1.Member_ROLE_VIEWER), errs.NotFound)
	wantCode(t, add(f.as(owner), newcomer.GetName(), accountsv1.Member_ROLE_UNSPECIFIED), errs.InvalidArgument)

	members := must[*accountsv1.ListMembersResponse](t)(f.s.ListMembers(f.as(viewer), &accountsv1.ListMembersRequest{Parent: ws}))
	if len(members.GetMembers()) != 3 {
		t.Errorf("members = %v, want 3", members.GetMembers())
	}

	ownerMember := memberName(ws, owner.GetName())
	setRole := func(ctx context.Context, name string, role accountsv1.Member_Role) error {
		_, err := f.s.UpdateMember(ctx, &accountsv1.UpdateMemberRequest{Member: &accountsv1.Member{Name: name, Role: role}})
		return err
	}
	remove := func(ctx context.Context, name string) error {
		_, err := f.s.DeleteMember(ctx, &accountsv1.DeleteMemberRequest{Name: name})
		return err
	}

	// The last owner can neither step down nor leave.
	wantCode(t, setRole(f.as(owner), ownerMember, accountsv1.Member_ROLE_EDITOR), errs.FailedPrecondition)
	wantCode(t, remove(f.as(owner), ownerMember), errs.FailedPrecondition)

	// Viewers can't remove others, but can leave.
	wantCode(t, remove(f.as(viewer), memberName(ws, editor.GetName())), errs.PermissionDenied)
	wantCode(t, remove(f.readOnly(viewer), memberName(ws, viewer.GetName())), errs.PermissionDenied)
	if err := remove(f.as(viewer), memberName(ws, viewer.GetName())); err != nil {
		t.Errorf("viewer leaving: %v", err)
	}

	// With a second owner, the first can step down.
	if err := setRole(f.as(owner), memberName(ws, editor.GetName()), ownerRole); err != nil {
		t.Fatal(err)
	}
	if err := setRole(f.as(owner), ownerMember, accountsv1.Member_ROLE_VIEWER); err != nil {
		t.Errorf("stepping down with another owner: %v", err)
	}
	if _, err := f.s.Authorize(f.as(owner), ws, ownerRole); errs.CodeOf(err) != errs.PermissionDenied {
		t.Errorf("former owner still an owner: %v", err)
	}
}

func TestAPIKeys(t *testing.T) {
	f := newFixture(t)
	admin := f.createUser("admin@example.com", true)
	alice := f.createUser("alice@example.com", false)
	bob := f.createUser("bob@example.com", false)

	create := func(ctx context.Context, parent string, key *accountsv1.ApiKey) (*accountsv1.CreateApiKeyResponse, error) {
		return f.s.CreateApiKey(ctx, &accountsv1.CreateApiKeyRequest{Parent: parent, ApiKey: key})
	}
	created := must[*accountsv1.CreateApiKeyResponse](t)(create(f.as(alice), "users/me", &accountsv1.ApiKey{DisplayName: "Laptop"}))
	caller := must[auth.Caller](t)(f.s.Authenticate(t.Context(), created.GetSecret()))
	want := auth.Caller{User: alice.GetName(), Credential: created.GetApiKey().GetName()}
	if caller != want {
		t.Errorf("Authenticate = %+v, want %+v", caller, want)
	}

	readOnly := must[*accountsv1.CreateApiKeyResponse](t)(create(f.as(alice), alice.GetName(), &accountsv1.ApiKey{DisplayName: "Reader", ReadOnly: true}))
	if c := must[auth.Caller](t)(f.s.Authenticate(t.Context(), readOnly.GetSecret())); !c.ReadOnly {
		t.Error("read-only key authenticated as read-write")
	}

	_, err := create(f.as(alice), bob.GetName(), &accountsv1.ApiKey{DisplayName: "For Bob"})
	wantCode(t, err, errs.PermissionDenied)
	_, err = create(f.as(admin), bob.GetName(), &accountsv1.ApiKey{DisplayName: "For Bob"})
	wantCode(t, err, errs.PermissionDenied) // Not even admins.
	if _, err := create(f.system(), bob.GetName(), &accountsv1.ApiKey{DisplayName: "For Bob"}); err != nil {
		t.Errorf("system creating a key for bob: %v", err)
	}
	_, err = create(f.readOnly(alice), "users/me", &accountsv1.ApiKey{DisplayName: "Escalate"})
	wantCode(t, err, errs.PermissionDenied)
	_, err = create(f.as(alice), "users/me", &accountsv1.ApiKey{DisplayName: "Past", ExpireTime: timestamppb.New(epoch)})
	wantCode(t, err, errs.InvalidArgument)

	// Owners and admins can see keys; others can't.
	listKeys := func(ctx context.Context, parent string) ([]*accountsv1.ApiKey, error) {
		resp, err := f.s.ListApiKeys(ctx, &accountsv1.ListApiKeysRequest{Parent: parent})
		return resp.GetApiKeys(), err
	}
	if keys := must[[]*accountsv1.ApiKey](t)(listKeys(f.as(alice), "users/me")); len(keys) != 2 {
		t.Errorf("alice's keys = %v, want 2", keys)
	}
	if keys := must[[]*accountsv1.ApiKey](t)(listKeys(f.as(admin), alice.GetName())); len(keys) != 2 {
		t.Errorf("alice's keys as admin = %v, want 2", keys)
	}
	_, err = listKeys(f.as(bob), alice.GetName())
	wantCode(t, err, errs.PermissionDenied)
	_, err = f.s.DeleteApiKey(f.as(bob), &accountsv1.DeleteApiKeyRequest{Name: created.GetApiKey().GetName()})
	wantCode(t, err, errs.PermissionDenied)

	// A deleted key stops working.
	if _, err := f.s.DeleteApiKey(f.as(alice), &accountsv1.DeleteApiKeyRequest{Name: created.GetApiKey().GetName()}); err != nil {
		t.Fatal(err)
	}
	_, err = f.s.Authenticate(t.Context(), created.GetSecret())
	wantCode(t, err, errs.Unauthenticated)
}

func TestAuthenticateRejects(t *testing.T) {
	f := newFixture(t)
	admin := f.createUser("admin@example.com", true)
	alice := f.createUser("alice@example.com", false)
	expiring := must[*accountsv1.CreateApiKeyResponse](t)(f.s.CreateApiKey(f.as(alice), &accountsv1.CreateApiKeyRequest{
		Parent: "users/me", ApiKey: &accountsv1.ApiKey{DisplayName: "Short", ExpireTime: timestamppb.New(epoch.Add(time.Hour))},
	}))
	secret := expiring.GetSecret()

	for desc, token := range map[string]string{
		"empty":        "",
		"no prefix":    "abc",
		"unknown":      secretPrefix + "AAAAAAAAAAAAAAAAAAAAAAAAAA",
		"almost right": secret[:len(secret)-1],
	} {
		_, err := f.s.Authenticate(t.Context(), token)
		if errs.CodeOf(err) != errs.Unauthenticated {
			t.Errorf("%s: error = %v, want unauthenticated", desc, err)
		}
	}

	f.now = epoch.Add(time.Hour)
	_, err := f.s.Authenticate(t.Context(), secret)
	wantCode(t, err, errs.Unauthenticated)

	f.now = epoch
	if _, err := f.s.DisableUser(f.as(admin), &accountsv1.DisableUserRequest{Name: alice.GetName()}); err != nil {
		t.Fatal(err)
	}
	_, err = f.s.Authenticate(t.Context(), secret)
	wantCode(t, err, errs.Unauthenticated)
}

func TestAuthenticateRecordsUseNowAndThen(t *testing.T) {
	f := newFixture(t)
	alice := f.createUser("alice@example.com", false)
	created := must[*accountsv1.CreateApiKeyResponse](t)(f.s.CreateApiKey(f.as(alice), &accountsv1.CreateApiKeyRequest{
		Parent: "users/me", ApiKey: &accountsv1.ApiKey{DisplayName: "Laptop"},
	}))
	lastUse := func() time.Time {
		t.Helper()
		resp := must[*accountsv1.GetApiKeyResponse](t)(f.s.GetApiKey(f.as(alice), &accountsv1.GetApiKeyRequest{Name: created.GetApiKey().GetName()}))
		if resp.GetApiKey().GetEtag() != created.GetApiKey().GetEtag() {
			t.Error("recording use changed the etag")
		}
		return resp.GetApiKey().GetLastUseTime().AsTime()
	}

	use := func(at time.Time) {
		t.Helper()
		f.now = at
		must[auth.Caller](t)(f.s.Authenticate(t.Context(), created.GetSecret()))
	}
	use(epoch)
	use(epoch.Add(lastUseGranularity - time.Second))
	if got := lastUse(); !got.Equal(epoch) {
		t.Errorf("last use = %v, want %v (uses within %v aren't recorded)", got, epoch, lastUseGranularity)
	}
	use(epoch.Add(lastUseGranularity))
	if got := lastUse(); !got.Equal(epoch.Add(lastUseGranularity)) {
		t.Errorf("last use = %v, want %v", got, epoch.Add(lastUseGranularity))
	}
}

// TestUpdatableFields pins the fields Update methods may change, which
// come from the protos' field_behavior annotations. Widening one is a
// decision, not a side effect of editing a proto.
func TestUpdatableFields(t *testing.T) {
	for _, tt := range []struct {
		resource proto.Message
		want     []string
	}{
		{&accountsv1.User{}, []string{"display_name", "email", "admin"}},
		{&accountsv1.Workspace{}, []string{"display_name"}},
		{&accountsv1.Member{}, []string{"role"}},
	} {
		md := tt.resource.ProtoReflect().Descriptor()
		if diff := cmp.Diff(tt.want, fieldmask.Updatable(md)); diff != "" {
			t.Errorf("%s updatable fields (-want +got):\n%s", md.FullName(), diff)
		}
	}
}

// The rules in the protos apply to every resource the service saves.
func TestValidation(t *testing.T) {
	f := newFixture(t)
	admin := f.createUser("admin@example.com", true)
	newcomer := f.createUser("new@example.com", false)
	ws := f.workspaceOf(admin, nil)
	ctx := f.as(admin)
	long := strings.Repeat("x", 201)

	tests := []struct {
		name string
		call func() error
		want string
	}{
		{"user without email", func() error {
			_, err := f.s.CreateUser(ctx, &accountsv1.CreateUserRequest{User: &accountsv1.User{DisplayName: "A"}})
			return err
		}, "user.email: value is required"},
		{"user with a bad email", func() error {
			_, err := f.s.CreateUser(ctx, &accountsv1.CreateUserRequest{User: &accountsv1.User{DisplayName: "A", Email: "a@"}})
			return err
		}, "user.email: must be a valid email address"},
		{"user with a blank name", func() error {
			_, err := f.s.CreateUser(ctx, &accountsv1.CreateUserRequest{User: &accountsv1.User{DisplayName: " ", Email: "a@example.com"}})
			return err
		}, "user.display_name: must not be blank"},
		{"renaming a user to nothing", func() error {
			_, err := f.s.UpdateUser(ctx, &accountsv1.UpdateUserRequest{
				User: &accountsv1.User{Name: newcomer.GetName()}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"display_name"}},
			})
			return err
		}, "user.display_name: value is required"},
		{"workspace with a long name", func() error {
			_, err := f.s.CreateWorkspace(ctx, &accountsv1.CreateWorkspaceRequest{Workspace: &accountsv1.Workspace{DisplayName: long}})
			return err
		}, "workspace.display_name: must be at most 200 characters"},
		{"member with an unknown role", func() error {
			_, err := f.s.CreateMember(ctx, &accountsv1.CreateMemberRequest{
				Parent: ws, Member: &accountsv1.Member{User: newcomer.GetName(), Role: 99},
			})
			return err
		}, "member.role: value must be one of the defined enum values"},
		{"API key without a name", func() error {
			_, err := f.s.CreateApiKey(ctx, &accountsv1.CreateApiKeyRequest{Parent: admin.GetName(), ApiKey: &accountsv1.ApiKey{}})
			return err
		}, "api_key.display_name: value is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.call()
			var e *errs.Error
			if !errors.As(err, &e) || e.Code != errs.InvalidArgument || e.Message != tt.want {
				t.Errorf("error = %v; want invalid_argument: %s", err, tt.want)
			}
		})
	}
}
