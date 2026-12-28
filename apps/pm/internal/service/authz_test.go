package service

import (
	"context"
	"testing"

	"github.com/lstellway/foundations/apps/pm/internal/storage/memory"
	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	pmv1 "github.com/lstellway/foundations/gen/pm/v1"
	"github.com/lstellway/foundations/platform/accounts"
	accountsmemory "github.com/lstellway/foundations/platform/accounts/storage/memory"
	"github.com/lstellway/foundations/platform/apitest"
	"github.com/lstellway/foundations/platform/auth"
	"github.com/lstellway/foundations/platform/errs"
	"github.com/lstellway/foundations/platform/memdb"
)

// world is pm wired to the real accounts service, as the server does it.
type world struct {
	t        *testing.T
	accounts *accounts.Service
	projects *Projects
	issues   *Issues
}

func newWorld(t *testing.T) *world {
	db := new(memdb.DB)
	store := memory.New(db)
	pager := newPager(t)
	acc := accounts.New(accountsmemory.New(db), pager, accounts.Config{}, NewContent(store))
	return &world{t: t, accounts: acc, projects: NewProjects(store, acc, pager), issues: NewIssues(store, acc, pager)}
}

func (w *world) user(email string) auth.Caller {
	w.t.Helper()
	resp, err := w.accounts.CreateUser(auth.NewContext(w.t.Context(), auth.SystemCaller), &accountsv1.CreateUserRequest{
		User: &accountsv1.User{DisplayName: email, Email: email},
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return auth.Caller{User: resp.GetUser().GetName()}
}

func (w *world) ctx(c auth.Caller) context.Context { return auth.NewContext(w.t.Context(), c) }

func TestAccess(t *testing.T) {
	w := newWorld(t)
	owner, editor, viewer, stranger := w.user("owner@example.com"), w.user("editor@example.com"),
		w.user("viewer@example.com"), w.user("stranger@example.com")
	readOnlyEditor := editor
	readOnlyEditor.ReadOnly = true

	wsResp, err := w.accounts.CreateWorkspace(w.ctx(owner), &accountsv1.CreateWorkspaceRequest{
		Workspace: &accountsv1.Workspace{DisplayName: "Team"},
	})
	if err != nil {
		t.Fatal(err)
	}
	ws := wsResp.GetWorkspace().GetName()
	for caller, role := range map[auth.Caller]accountsv1.Member_Role{
		editor: accountsv1.Member_ROLE_EDITOR,
		viewer: accountsv1.Member_ROLE_VIEWER,
	} {
		if _, err := w.accounts.CreateMember(w.ctx(owner), &accountsv1.CreateMemberRequest{
			Parent: ws, Member: &accountsv1.Member{User: caller.User, Role: role},
		}); err != nil {
			t.Fatal(err)
		}
	}
	project := w.createProject(w.ctx(editor), ws)
	if project.GetCreator() != editor.User {
		t.Errorf("project creator = %q, want %q", project.GetCreator(), editor.User)
	}
	issue := w.createIssue(w.ctx(editor), project.GetName())
	other := w.createIssue(w.ctx(owner), project.GetName())
	if issue.GetCreator() != editor.User || other.GetCreator() != owner.User {
		t.Errorf("issue creators = %q, %q; want %q, %q", issue.GetCreator(), other.GetCreator(), editor.User, owner.User)
	}

	// Each method, named as in the proto. Methods marked NO_SIDE_EFFECTS
	// need a viewer; the rest need an editor.
	calls := []struct {
		name string
		call func(context.Context) error
	}{
		{"ListProjects", func(ctx context.Context) error {
			_, err := w.projects.ListProjects(ctx, &pmv1.ListProjectsRequest{Parent: ws})
			return err
		}},
		{"GetProject", func(ctx context.Context) error {
			_, err := w.projects.GetProject(ctx, &pmv1.GetProjectRequest{Name: project.GetName()})
			return err
		}},
		{"CreateProject", func(ctx context.Context) error {
			_, err := w.projects.CreateProject(ctx, &pmv1.CreateProjectRequest{Parent: ws, Project: &pmv1.Project{DisplayName: "New"}})
			return err
		}},
		{"UpdateProject", func(ctx context.Context) error {
			_, err := w.projects.UpdateProject(ctx, &pmv1.UpdateProjectRequest{Project: &pmv1.Project{Name: project.GetName(), Description: "Changed"}})
			return err
		}},
		{"DeleteProject", func(ctx context.Context) error {
			// The project has issues, so a permitted call fails with
			// failed_precondition and changes nothing.
			_, err := w.projects.DeleteProject(ctx, &pmv1.DeleteProjectRequest{Name: project.GetName()})
			if errs.CodeOf(err) == errs.FailedPrecondition {
				return nil
			}
			return err
		}},
		{"ListIssues", func(ctx context.Context) error {
			_, err := w.issues.ListIssues(ctx, &pmv1.ListIssuesRequest{Parent: project.GetName()})
			return err
		}},
		{"GetIssue", func(ctx context.Context) error {
			_, err := w.issues.GetIssue(ctx, &pmv1.GetIssueRequest{Name: issue.GetName()})
			return err
		}},
		{"CreateIssue", func(ctx context.Context) error {
			_, err := w.issues.CreateIssue(ctx, &pmv1.CreateIssueRequest{Parent: project.GetName(), Issue: &pmv1.Issue{Title: "New"}})
			return err
		}},
		{"UpdateIssue", func(ctx context.Context) error {
			_, err := w.issues.UpdateIssue(ctx, &pmv1.UpdateIssueRequest{Issue: &pmv1.Issue{Name: issue.GetName(), Description: "Changed"}})
			return err
		}},
		{"MoveIssue", func(ctx context.Context) error {
			_, err := w.issues.MoveIssue(ctx, &pmv1.MoveIssueRequest{Name: issue.GetName(), Position: &pmv1.MoveIssueRequest_After{After: other.GetName()}})
			return err
		}},
		{"DeleteIssue", func(ctx context.Context) error {
			// A missing issue: a permitted call fails with not_found.
			_, err := w.issues.DeleteIssue(ctx, &pmv1.DeleteIssueRequest{Name: project.GetName() + "/issues/99"})
			if errs.CodeOf(err) == errs.NotFound {
				return nil
			}
			return err
		}},
	}

	callers := []struct {
		name          string
		ctx           context.Context
		reads, writes errs.Code // errs.Internal means allowed.
	}{
		{"owner", w.ctx(owner), errs.Internal, errs.Internal},
		{"editor", w.ctx(editor), errs.Internal, errs.Internal},
		{"read-only editor key", w.ctx(readOnlyEditor), errs.Internal, errs.PermissionDenied},
		{"viewer", w.ctx(viewer), errs.Internal, errs.PermissionDenied},
		{"stranger", w.ctx(stranger), errs.PermissionDenied, errs.PermissionDenied},
		{"no credentials", t.Context(), errs.Unauthenticated, errs.Unauthenticated},
	}
	methods := apitest.Methods(t, "pm.v1")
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
			want := c.writes
			if apitest.ReadOnly(md) {
				want = c.reads
			}
			err := call.call(c.ctx)
			switch {
			case want == errs.Internal && err != nil:
				t.Errorf("%s %s: %v", c.name, call.name, err)
			case want != errs.Internal && errs.CodeOf(err) != want:
				t.Errorf("%s %s: error = %v, want %s", c.name, call.name, err, want)
			}
		}
	}
}

func TestDeleteWorkspaceDeletesProjects(t *testing.T) {
	w := newWorld(t)
	owner := w.user("owner@example.com")
	list, err := w.accounts.ListWorkspaces(w.ctx(owner), &accountsv1.ListWorkspacesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	ws := list.GetWorkspaces()[0].GetName()
	project := w.createProject(w.ctx(owner), ws)
	issue := w.createIssue(w.ctx(owner), project.GetName())

	_, err = w.accounts.DeleteWorkspace(w.ctx(owner), &accountsv1.DeleteWorkspaceRequest{Name: ws})
	if errs.CodeOf(err) != errs.FailedPrecondition {
		t.Fatalf("deleting a workspace with projects: %v, want failed_precondition", err)
	}
	if _, err := w.accounts.DeleteWorkspace(w.ctx(owner), &accountsv1.DeleteWorkspaceRequest{Name: ws, Force: true}); err != nil {
		t.Fatal(err)
	}

	// The project and issue are gone, not just out of reach.
	sys := w.ctx(auth.SystemCaller)
	if _, err := w.projects.GetProject(sys, &pmv1.GetProjectRequest{Name: project.GetName()}); errs.CodeOf(err) != errs.NotFound {
		t.Errorf("project after deleting its workspace: %v, want not_found", err)
	}
	if _, err := w.issues.GetIssue(sys, &pmv1.GetIssueRequest{Name: issue.GetName()}); errs.CodeOf(err) != errs.NotFound {
		t.Errorf("issue after deleting its workspace: %v, want not_found", err)
	}
}

func (w *world) createProject(ctx context.Context, ws string) *pmv1.Project {
	w.t.Helper()
	resp, err := w.projects.CreateProject(ctx, &pmv1.CreateProjectRequest{Parent: ws, Project: &pmv1.Project{DisplayName: "P"}})
	if err != nil {
		w.t.Fatal(err)
	}
	return resp.GetProject()
}

func (w *world) createIssue(ctx context.Context, project string) *pmv1.Issue {
	w.t.Helper()
	resp, err := w.issues.CreateIssue(ctx, &pmv1.CreateIssueRequest{Parent: project, Issue: &pmv1.Issue{Title: "I"}})
	if err != nil {
		w.t.Fatal(err)
	}
	return resp.GetIssue()
}
