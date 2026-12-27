package service

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/lstellway/foundations/apps/pm/internal/storage/memory"
	pmv1 "github.com/lstellway/foundations/gen/pm/v1"
	"github.com/lstellway/foundations/platform/errs"
	"github.com/lstellway/foundations/platform/memdb"
)

func newService(t *testing.T) *Projects {
	t.Helper()
	s := NewProjects(memory.New(new(memdb.DB)), allowAll{}, newPager(t))
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time {
		clock = clock.Add(time.Second)
		return clock
	}
	return s
}

func create(t *testing.T, s *Projects, displayName string) *pmv1.Project {
	t.Helper()
	resp, err := s.CreateProject(t.Context(), &pmv1.CreateProjectRequest{
		Parent:  ws,
		Project: &pmv1.Project{DisplayName: displayName, Description: "desc"},
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	return resp.GetProject()
}

func assertCode(t *testing.T, err error, want errs.Code) {
	t.Helper()
	if got := errs.CodeOf(err); err == nil || got != want {
		t.Errorf("error = %v (code %v), want code %v", err, got, want)
	}
}

func TestCreateProject(t *testing.T) {
	s := newService(t)
	resp, err := s.CreateProject(t.Context(), &pmv1.CreateProjectRequest{Parent: ws, Project: &pmv1.Project{
		Name:        ws + "/projects/client-chosen", // ignored: the server assigns names
		Creator:     "users/forged",                 // ignored too
		DisplayName: "Roadmap",
		Description: "Q1 work",
	}})
	if err != nil {
		t.Fatal(err)
	}
	p := resp.GetProject()
	if !strings.HasPrefix(p.GetName(), ws+"/projects/") || p.GetName() == ws+"/projects/client-chosen" {
		t.Errorf("name = %q, want server-assigned", p.GetName())
	}
	if p.GetCreator() != tester {
		t.Errorf("creator = %q, want %q", p.GetCreator(), tester)
	}
	if p.GetDisplayName() != "Roadmap" || p.GetDescription() != "Q1 work" {
		t.Errorf("fields not kept: %v", p)
	}
	if p.GetEtag() == "" || p.GetCreateTime() == nil || !p.GetCreateTime().AsTime().Equal(p.GetUpdateTime().AsTime()) {
		t.Errorf("server fields not set: %v", p)
	}

	got, err := s.GetProject(t.Context(), &pmv1.GetProjectRequest{Name: p.GetName()})
	if err != nil || got.GetProject().GetDisplayName() != "Roadmap" {
		t.Errorf("GetProject = %v, %v", got, err)
	}
}

func TestCreateProjectValidation(t *testing.T) {
	s := newService(t)
	for name, project := range map[string]*pmv1.Project{
		"missing project":       nil,
		"blank display name":    {DisplayName: "  "},
		"display name too long": {DisplayName: strings.Repeat("x", maxDisplayNameLen+1)},
		"description too long":  {DisplayName: "ok", Description: strings.Repeat("x", maxDescriptionLen+1)},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := s.CreateProject(t.Context(), &pmv1.CreateProjectRequest{Parent: ws, Project: project})
			assertCode(t, err, errs.InvalidArgument)
		})
	}
}

func TestGetProjectErrors(t *testing.T) {
	s := newService(t)
	for _, name := range []string{"", "projects/a", ws + "/projects/", ws + "/issues/1", ws + "/projects/a/b", "workspaces//projects/a"} {
		_, err := s.GetProject(t.Context(), &pmv1.GetProjectRequest{Name: name})
		assertCode(t, err, errs.InvalidArgument)
	}
	_, err := s.GetProject(t.Context(), &pmv1.GetProjectRequest{Name: ws + "/projects/missing"})
	assertCode(t, err, errs.NotFound)
}

func TestListProjectsPaginates(t *testing.T) {
	s := newService(t)
	var want []string
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		want = append(want, create(t, s, name).GetName())
	}

	var got []string
	token := ""
	pages := 0
	for {
		resp, err := s.ListProjects(t.Context(), &pmv1.ListProjectsRequest{Parent: ws, PageSize: 2, PageToken: token})
		if err != nil {
			t.Fatal(err)
		}
		pages++
		for _, p := range resp.GetProjects() {
			got = append(got, p.GetName())
		}
		if token = resp.GetNextPageToken(); token == "" {
			break
		}
	}
	if pages != 3 || strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("got %d pages %v, want 3 pages %v (oldest first)", pages, got, want)
	}

	_, err := s.ListProjects(t.Context(), &pmv1.ListProjectsRequest{Parent: ws, PageToken: "garbage"})
	assertCode(t, err, errs.InvalidArgument)

	// Filters and orders.
	names := func(req *pmv1.ListProjectsRequest) string {
		t.Helper()
		req.Parent = ws
		resp, err := s.ListProjects(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, p := range resp.GetProjects() {
			out = append(out, p.GetDisplayName())
		}
		return strings.Join(out, ",")
	}
	for _, tt := range []struct {
		req  *pmv1.ListProjectsRequest
		want string
	}{
		{&pmv1.ListProjectsRequest{Filter: `display_name = "c" OR display_name = a`}, "a,c"},
		{&pmv1.ListProjectsRequest{Filter: `creator = "users/me"`}, "a,b,c,d,e"},
		{&pmv1.ListProjectsRequest{OrderBy: "display_name desc"}, "e,d,c,b,a"},
		{&pmv1.ListProjectsRequest{Filter: `display_name > "b"`, OrderBy: "create_time desc"}, "e,d,c"},
	} {
		if got := names(tt.req); got != tt.want {
			t.Errorf("%v: got %s, want %s", tt.req, got, tt.want)
		}
	}
}

func TestUpdateProject(t *testing.T) {
	s := newService(t)
	p := create(t, s, "Old")

	tests := []struct {
		name            string
		in              *pmv1.Project
		mask            []string
		wantDisplayName string
		wantDescription string
	}{
		{"mask selects field", &pmv1.Project{DisplayName: "New", Description: "ignored"}, []string{"display_name"}, "New", "desc"},
		{"empty mask uses non-empty fields", &pmv1.Project{Description: "changed"}, nil, "New", "changed"},
		{"star replaces all and can clear", &pmv1.Project{DisplayName: "Star"}, []string{"*"}, "Star", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before, _ := s.GetProject(t.Context(), &pmv1.GetProjectRequest{Name: p.GetName()})
			tt.in.Name = p.GetName()
			resp, err := s.UpdateProject(t.Context(), &pmv1.UpdateProjectRequest{
				Project:    tt.in,
				UpdateMask: &fieldmaskpb.FieldMask{Paths: tt.mask},
			})
			if err != nil {
				t.Fatal(err)
			}
			got := resp.GetProject()
			if got.GetDisplayName() != tt.wantDisplayName || got.GetDescription() != tt.wantDescription {
				t.Errorf("got %q/%q, want %q/%q", got.GetDisplayName(), got.GetDescription(), tt.wantDisplayName, tt.wantDescription)
			}
			if got.GetEtag() == before.GetProject().GetEtag() {
				t.Error("etag did not change")
			}
			if !got.GetUpdateTime().AsTime().After(before.GetProject().GetUpdateTime().AsTime()) {
				t.Error("update_time did not advance")
			}
			if !got.GetCreateTime().AsTime().Equal(p.GetCreateTime().AsTime()) {
				t.Error("create_time changed")
			}
		})
	}
}

func TestUpdateProjectErrors(t *testing.T) {
	s := newService(t)
	p := create(t, s, "Name")

	tests := []struct {
		name string
		req  *pmv1.UpdateProjectRequest
		want errs.Code
	}{
		{"missing project", &pmv1.UpdateProjectRequest{}, errs.InvalidArgument},
		{"not updatable", &pmv1.UpdateProjectRequest{
			Project:    &pmv1.Project{Name: p.GetName()},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"create_time"}},
		}, errs.InvalidArgument},
		{"star mixed", &pmv1.UpdateProjectRequest{
			Project:    &pmv1.Project{Name: p.GetName()},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"*", "description"}},
		}, errs.InvalidArgument},
		{"clears required field", &pmv1.UpdateProjectRequest{
			Project:    &pmv1.Project{Name: p.GetName()},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"display_name"}},
		}, errs.InvalidArgument},
		{"not found", &pmv1.UpdateProjectRequest{Project: &pmv1.Project{Name: ws + "/projects/missing", DisplayName: "x"}}, errs.NotFound},
		{"stale etag", &pmv1.UpdateProjectRequest{Project: &pmv1.Project{Name: p.GetName(), DisplayName: "x", Etag: "stale"}}, errs.Aborted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := s.UpdateProject(t.Context(), tt.req)
			assertCode(t, err, tt.want)
		})
	}

	got, _ := s.GetProject(t.Context(), &pmv1.GetProjectRequest{Name: p.GetName()})
	if got.GetProject().GetEtag() != p.GetEtag() {
		t.Error("a failed update changed the project")
	}
}

func TestDeleteProject(t *testing.T) {
	s := newService(t)
	p := create(t, s, "Doomed")

	_, err := s.DeleteProject(t.Context(), &pmv1.DeleteProjectRequest{Name: p.GetName(), Etag: "stale"})
	assertCode(t, err, errs.Aborted)

	if _, err := s.DeleteProject(t.Context(), &pmv1.DeleteProjectRequest{Name: p.GetName(), Etag: p.GetEtag()}); err != nil {
		t.Fatal(err)
	}
	_, err = s.GetProject(t.Context(), &pmv1.GetProjectRequest{Name: p.GetName()})
	assertCode(t, err, errs.NotFound)

	_, err = s.DeleteProject(t.Context(), &pmv1.DeleteProjectRequest{Name: p.GetName()})
	assertCode(t, err, errs.NotFound)
}

func TestUpdateProjectWithoutChangesKeepsEtag(t *testing.T) {
	s := newService(t)
	p := create(t, s, "Name")

	for name, req := range map[string]*pmv1.UpdateProjectRequest{
		"no fields":   {Project: &pmv1.Project{Name: p.GetName()}},
		"same values": {Project: &pmv1.Project{Name: p.GetName(), DisplayName: "Name", Description: "desc"}},
	} {
		t.Run(name, func(t *testing.T) {
			resp, err := s.UpdateProject(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			if got := resp.GetProject(); got.GetEtag() != p.GetEtag() || !got.GetUpdateTime().AsTime().Equal(p.GetUpdateTime().AsTime()) {
				t.Error("an update that changed nothing changed the etag or update_time")
			}
		})
	}
}

func TestUpdateProjectNamesTheField(t *testing.T) {
	s := newService(t)
	_, err := s.UpdateProject(t.Context(), &pmv1.UpdateProjectRequest{Project: &pmv1.Project{Name: "bad", DisplayName: "x"}})
	if err == nil || !strings.Contains(err.Error(), "project.name") {
		t.Errorf("error = %v, want it to name project.name", err)
	}
}
