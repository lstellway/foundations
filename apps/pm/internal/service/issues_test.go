package service

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"google.golang.org/protobuf/testing/protocmp"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/lstellway/foundations/apps/pm/internal/storage/memory"
	pmv1 "github.com/lstellway/foundations/gen/pm/v1"
	"github.com/lstellway/foundations/platform/errs"
	"github.com/lstellway/foundations/platform/memdb"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// newServices returns both services over one memory store, with a clock
// that ticks one second per call.
func newServices(t *testing.T) (*Projects, *Issues) {
	t.Helper()
	store := memory.New(new(memdb.DB))
	clock := t0
	now := func() time.Time {
		clock = clock.Add(time.Second)
		return clock
	}
	pager := newPager(t)
	projects, issues := NewProjects(store, allowAll{}, pager), NewIssues(store, allowAll{}, pager)
	projects.now, issues.now = now, now
	return projects, issues
}

func createIssue(t *testing.T, s *Issues, parent string, in *pmv1.Issue) *pmv1.Issue {
	t.Helper()
	resp, err := s.CreateIssue(t.Context(), &pmv1.CreateIssueRequest{Parent: parent, Issue: in})
	if err != nil {
		t.Fatalf("CreateIssue: %v", err)
	}
	return resp.GetIssue()
}

func getIssueOK(t *testing.T, s *Issues, name string) *pmv1.Issue {
	t.Helper()
	resp, err := s.GetIssue(t.Context(), &pmv1.GetIssueRequest{Name: name})
	if err != nil {
		t.Fatalf("GetIssue: %v", err)
	}
	return resp.GetIssue()
}

// numbers lists a project's issue numbers in order.
func numbers(t *testing.T, s *Issues, parent string) []string {
	t.Helper()
	resp, err := s.ListIssues(t.Context(), &pmv1.ListIssuesRequest{Parent: parent})
	if err != nil {
		t.Fatalf("ListIssues: %v", err)
	}
	return issueNumbers(resp.GetIssues())
}

func issueNumbers(issues []*pmv1.Issue) []string {
	out := []string{}
	for _, i := range issues {
		out = append(out, i.GetName()[strings.LastIndex(i.GetName(), "/")+1:])
	}
	return out
}

func assertNumbers(t *testing.T, got []string, want ...string) {
	t.Helper()
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("issue order mismatch (-want +got):\n%s", diff)
	}
}

func TestCreateIssue(t *testing.T) {
	projects, s := newServices(t)
	p := create(t, projects, "P").GetName()
	other := create(t, projects, "Other").GetName()

	first := createIssue(t, s, p, &pmv1.Issue{
		Title:       "Fix login",
		Description: "It breaks",
		Status:      pmv1.Issue_STATUS_TODO,
		Priority:    pmv1.Issue_PRIORITY_HIGH,
		DueDate:     "2026-03-01",
		Labels:      []string{"bug", "auth"},
		Name:        ws + "/projects/ignored/issues/99", // server-assigned fields are ignored
		Rank:        "zzz",
		Etag:        "ignored",
		Creator:     "users/forged",
	})
	if first.GetName() != p+"/issues/1" {
		t.Errorf("name = %q, want %q", first.GetName(), p+"/issues/1")
	}
	if first.GetEtag() == "" || first.GetEtag() == "ignored" || first.GetRank() == "zzz" || first.GetCreator() != tester {
		t.Errorf("server-assigned fields not set: %v", first)
	}
	if !first.GetCreateTime().AsTime().After(t0) || !first.GetCreateTime().AsTime().Equal(first.GetUpdateTime().AsTime()) {
		t.Errorf("times = %v, %v", first.GetCreateTime(), first.GetUpdateTime())
	}
	if first.GetTitle() != "Fix login" || first.GetStatus() != pmv1.Issue_STATUS_TODO || len(first.GetLabels()) != 2 {
		t.Errorf("fields not kept: %v", first)
	}
	assertEqualProto(t, getIssueOK(t, s, first.GetName()), first)

	second := createIssue(t, s, p, &pmv1.Issue{Title: "Second"})
	if second.GetName() != p+"/issues/2" {
		t.Errorf("name = %q, want number 2", second.GetName())
	}
	if second.GetStatus() != pmv1.Issue_STATUS_BACKLOG {
		t.Errorf("default status = %v, want backlog", second.GetStatus())
	}
	if second.GetRank() <= first.GetRank() {
		t.Errorf("new issue rank %q is not after %q", second.GetRank(), first.GetRank())
	}

	// Numbers are per project.
	if got := createIssue(t, s, other, &pmv1.Issue{Title: "x"}).GetName(); got != other+"/issues/1" {
		t.Errorf("name = %q, want number 1 in the other project", got)
	}
}

func TestCreateIssueValidation(t *testing.T) {
	projects, s := newServices(t)
	p := create(t, projects, "P").GetName()
	issue := func(edit func(*pmv1.Issue)) *pmv1.Issue {
		i := &pmv1.Issue{Title: "ok"}
		edit(i)
		return i
	}
	manyLabels := make([]string, 21)
	for i := range manyLabels {
		manyLabels[i] = fmt.Sprint("l", i)
	}

	tests := []struct {
		name   string
		parent string
		issue  *pmv1.Issue
		want   errs.Code
		msg    string // When set, the error's whole message.
	}{
		{"missing parent", "", issue(func(*pmv1.Issue) {}), errs.InvalidArgument, ""},
		{"bad parent", ws + "/projects/a/b", issue(func(*pmv1.Issue) {}), errs.InvalidArgument, ""},
		{"unknown project", ws + "/projects/missing", issue(func(*pmv1.Issue) {}), errs.NotFound, ""},
		{"missing issue", p, nil, errs.InvalidArgument, ""},
		{"no title", p, issue(func(i *pmv1.Issue) { i.Title = "" }), errs.InvalidArgument, "issue.title: value is required"},
		{"blank title", p, issue(func(i *pmv1.Issue) { i.Title = " " }), errs.InvalidArgument, "issue.title: must not be blank"},
		{"long title", p, issue(func(i *pmv1.Issue) { i.Title = strings.Repeat("x", 501) }), errs.InvalidArgument, "issue.title: must be at most 500 characters"},
		{"long description", p, issue(func(i *pmv1.Issue) { i.Description = strings.Repeat("x", 50_001) }), errs.InvalidArgument, "issue.description: must be at most 50000 characters"},
		{"unknown status", p, issue(func(i *pmv1.Issue) { i.Status = 99 }), errs.InvalidArgument, "issue.status: value must be one of the defined enum values"},
		{"unknown priority", p, issue(func(i *pmv1.Issue) { i.Priority = 99 }), errs.InvalidArgument, "issue.priority: value must be one of the defined enum values"},
		{"impossible date", p, issue(func(i *pmv1.Issue) { i.DueDate = "2026-02-30" }), errs.InvalidArgument, "issue.due_date: must be a date like \"2026-12-31\""},
		{"not a date", p, issue(func(i *pmv1.Issue) { i.DueDate = "tomorrow" }), errs.InvalidArgument, ""},
		{"unpadded date", p, issue(func(i *pmv1.Issue) { i.DueDate = "2026-1-01" }), errs.InvalidArgument, ""},
		{"no month 13", p, issue(func(i *pmv1.Issue) { i.DueDate = "2026-13-01" }), errs.InvalidArgument, ""},
		{"no April 31", p, issue(func(i *pmv1.Issue) { i.DueDate = "2026-04-31" }), errs.InvalidArgument, ""},
		{"not a leap year", p, issue(func(i *pmv1.Issue) { i.DueDate = "2026-02-29" }), errs.InvalidArgument, ""},
		{"century not a leap year", p, issue(func(i *pmv1.Issue) { i.DueDate = "1900-02-29" }), errs.InvalidArgument, ""},
		{"empty label", p, issue(func(i *pmv1.Issue) { i.Labels = []string{""} }), errs.InvalidArgument, "issue.labels[0]: must not be empty or start or end with spaces"},
		{"padded label", p, issue(func(i *pmv1.Issue) { i.Labels = []string{" bug"} }), errs.InvalidArgument, "issue.labels[0]: must not be empty or start or end with spaces"},
		{"long label", p, issue(func(i *pmv1.Issue) { i.Labels = []string{strings.Repeat("x", 51)} }), errs.InvalidArgument, "issue.labels[0]: must be at most 50 characters"},
		{"duplicate label", p, issue(func(i *pmv1.Issue) { i.Labels = []string{"a", "b", "a"} }), errs.InvalidArgument, "issue.labels: repeated value must contain unique items"},
		{"too many labels", p, issue(func(i *pmv1.Issue) { i.Labels = manyLabels }), errs.InvalidArgument, "issue.labels: must contain no more than 20 item(s)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := s.CreateIssue(t.Context(), &pmv1.CreateIssueRequest{Parent: tt.parent, Issue: tt.issue})
			assertCode(t, err, tt.want)
			if e := (*errs.Error)(nil); tt.msg != "" && errors.As(err, &e) && e.Message != tt.msg {
				t.Errorf("message = %q, want %q", e.Message, tt.msg)
			}
		})
	}

	// Failed creates do not use up numbers.
	if got := createIssue(t, s, p, &pmv1.Issue{Title: "ok"}).GetName(); got != p+"/issues/1" {
		t.Errorf("name = %q, want number 1", got)
	}
}

func TestDueDates(t *testing.T) {
	projects, s := newServices(t)
	p := create(t, projects, "P").GetName()
	for _, d := range []string{"", "2026-01-31", "2026-04-30", "2026-12-31", "2024-02-29", "2000-02-29"} {
		if got := createIssue(t, s, p, &pmv1.Issue{Title: "ok", DueDate: d}).GetDueDate(); got != d {
			t.Errorf("due_date = %q, want %q", got, d)
		}
	}
}

func TestIssueNumbersAreNotReused(t *testing.T) {
	projects, s := newServices(t)
	p := create(t, projects, "P").GetName()
	createIssue(t, s, p, &pmv1.Issue{Title: "1"})
	two := createIssue(t, s, p, &pmv1.Issue{Title: "2"})
	if _, err := s.DeleteIssue(t.Context(), &pmv1.DeleteIssueRequest{Name: two.GetName()}); err != nil {
		t.Fatal(err)
	}
	if got := createIssue(t, s, p, &pmv1.Issue{Title: "3"}).GetName(); got != p+"/issues/3" {
		t.Errorf("name = %q, want number 3", got)
	}
}

func TestGetIssueErrors(t *testing.T) {
	projects, s := newServices(t)
	p := create(t, projects, "P").GetName()
	for _, name := range []string{
		"", "projects/x/issues/1", ws + "/projects/x", ws + "/projects/x/issues/", ws + "/projects/x/issues/0",
		ws + "/projects/x/issues/01", ws + "/projects/x/issues/+1", ws + "/projects/x/issues/abc",
		ws + "/projects//issues/1", ws + "/projects/x/issues/1/extra", "workspaces//projects/x/issues/1",
	} {
		_, err := s.GetIssue(t.Context(), &pmv1.GetIssueRequest{Name: name})
		if errs.CodeOf(err) != errs.InvalidArgument {
			t.Errorf("GetIssue(%q) error = %v, want invalid_argument", name, err)
		}
	}
	_, err := s.GetIssue(t.Context(), &pmv1.GetIssueRequest{Name: p + "/issues/1"})
	assertCode(t, err, errs.NotFound)
}

func TestListIssues(t *testing.T) {
	projects, s := newServices(t)
	p := create(t, projects, "P").GetName()
	createIssue(t, s, p, &pmv1.Issue{Title: "1", Labels: []string{"bug"}, Priority: pmv1.Issue_PRIORITY_LOW})
	createIssue(t, s, p, &pmv1.Issue{Title: "2", Status: pmv1.Issue_STATUS_DONE, DueDate: "2026-03-01"})
	createIssue(t, s, p, &pmv1.Issue{Title: "3", Status: pmv1.Issue_STATUS_IN_PROGRESS, Labels: []string{"bug", "ui"}, Priority: pmv1.Issue_PRIORITY_URGENT})
	createIssue(t, s, p, &pmv1.Issue{Title: "4", Status: pmv1.Issue_STATUS_CANCELED, DueDate: "2026-01-31"})
	createIssue(t, s, p, &pmv1.Issue{Title: "5", Priority: pmv1.Issue_PRIORITY_LOW})

	// Pages, in creation order.
	var pages [][]string
	token := ""
	for {
		resp, err := s.ListIssues(t.Context(), &pmv1.ListIssuesRequest{Parent: p, PageSize: 2, PageToken: token})
		if err != nil {
			t.Fatal(err)
		}
		pages = append(pages, issueNumbers(resp.GetIssues()))
		if token = resp.GetNextPageToken(); token == "" {
			break
		}
	}
	if diff := cmp.Diff([][]string{{"1", "2"}, {"3", "4"}, {"5"}}, pages); diff != "" {
		t.Errorf("pages mismatch (-want +got):\n%s", diff)
	}

	list := func(req *pmv1.ListIssuesRequest) []string {
		t.Helper()
		req.Parent = p
		resp, err := s.ListIssues(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		return issueNumbers(resp.GetIssues())
	}
	open := `status = STATUS_BACKLOG OR status = STATUS_TODO OR status = STATUS_IN_PROGRESS`
	assertNumbers(t, list(&pmv1.ListIssuesRequest{Filter: open}), "1", "3", "5")
	assertNumbers(t, list(&pmv1.ListIssuesRequest{Filter: `labels:bug`}), "1", "3")
	assertNumbers(t, list(&pmv1.ListIssuesRequest{Filter: `labels:bug AND status = STATUS_IN_PROGRESS`}), "3")
	assertNumbers(t, list(&pmv1.ListIssuesRequest{Filter: `due_date < "2026-02-15"`}), "4")
	assertNumbers(t, list(&pmv1.ListIssuesRequest{Filter: `due_date = ""`}), "1", "3", "5")
	assertNumbers(t, list(&pmv1.ListIssuesRequest{Filter: `creator = "users/me"`}), "1", "2", "3", "4", "5")
	if got := list(&pmv1.ListIssuesRequest{Filter: `creator = "users/someone-else"`}); len(got) != 0 {
		t.Errorf("someone else's issues = %v, want none", got)
	}
	assertNumbers(t, list(&pmv1.ListIssuesRequest{OrderBy: "priority desc"}), "3", "1", "5", "2", "4")
	assertNumbers(t, list(&pmv1.ListIssuesRequest{OrderBy: "due_date desc, title desc"}), "2", "4", "5", "3", "1")

	// A filtered, sorted list pages like any other.
	pages = nil
	req := &pmv1.ListIssuesRequest{Parent: p, Filter: `NOT status = STATUS_DONE`, OrderBy: "title desc", PageSize: 3}
	for {
		resp, err := s.ListIssues(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		pages = append(pages, issueNumbers(resp.GetIssues()))
		if req.PageToken = resp.GetNextPageToken(); req.PageToken == "" {
			break
		}
		// A token works only with the request that produced it.
		changed := &pmv1.ListIssuesRequest{Parent: p, Filter: `status = STATUS_DONE`, OrderBy: req.OrderBy, PageToken: req.PageToken}
		_, err = s.ListIssues(t.Context(), changed)
		assertCode(t, err, errs.InvalidArgument)
	}
	if diff := cmp.Diff([][]string{{"5", "4", "3"}, {"1"}}, pages); diff != "" {
		t.Errorf("filtered pages mismatch (-want +got):\n%s", diff)
	}

	_, err := s.ListIssues(t.Context(), &pmv1.ListIssuesRequest{Parent: ws + "/projects/missing"})
	assertCode(t, err, errs.NotFound)
	for _, bad := range []*pmv1.ListIssuesRequest{
		{Parent: p, PageToken: "bad"},
		{Parent: p, Filter: `description = "x"`},
		{Parent: p, Filter: `status = DONE`},
		{Parent: p, OrderBy: "labels"},
	} {
		_, err = s.ListIssues(t.Context(), bad)
		assertCode(t, err, errs.InvalidArgument)
	}
}

func TestUpdateIssue(t *testing.T) {
	projects, s := newServices(t)
	p := create(t, projects, "P").GetName()
	orig := createIssue(t, s, p, &pmv1.Issue{
		Title: "Original", Description: "d", Priority: pmv1.Issue_PRIORITY_LOW,
		DueDate: "2026-05-01", Labels: []string{"a"},
	})
	update := func(in *pmv1.Issue, paths ...string) *pmv1.Issue {
		t.Helper()
		var mask *fieldmaskpb.FieldMask
		if paths != nil {
			mask = &fieldmaskpb.FieldMask{Paths: paths}
		}
		resp, err := s.UpdateIssue(t.Context(), &pmv1.UpdateIssueRequest{Issue: in, UpdateMask: mask})
		if err != nil {
			t.Fatalf("UpdateIssue: %v", err)
		}
		return resp.GetIssue()
	}

	// No mask: only non-empty fields change.
	got := update(&pmv1.Issue{Name: orig.GetName(), Status: pmv1.Issue_STATUS_IN_PROGRESS, Labels: []string{"b", "c"}, Etag: orig.GetEtag()})
	want := &pmv1.Issue{
		Name: orig.GetName(), Title: "Original", Description: "d",
		Status: pmv1.Issue_STATUS_IN_PROGRESS, Priority: pmv1.Issue_PRIORITY_LOW,
		DueDate: "2026-05-01", Labels: []string{"b", "c"}, Rank: orig.GetRank(),
		CreateTime: orig.GetCreateTime(), UpdateTime: got.GetUpdateTime(), Etag: got.GetEtag(),
		Creator: tester,
	}
	assertEqualProto(t, got, want)
	if got.GetEtag() == orig.GetEtag() || !got.GetUpdateTime().AsTime().After(orig.GetUpdateTime().AsTime()) {
		t.Error("etag and update_time must change")
	}

	// An explicit mask clears fields.
	got = update(&pmv1.Issue{Name: orig.GetName()}, "due_date", "labels", "priority", "description")
	want.Description, want.Priority, want.DueDate, want.Labels = "", pmv1.Issue_PRIORITY_UNSPECIFIED, "", nil
	want.UpdateTime, want.Etag = got.GetUpdateTime(), got.GetEtag()
	assertEqualProto(t, got, want)
	assertEqualProto(t, getIssueOK(t, s, orig.GetName()), got)

	// Changing nothing keeps the etag and update_time.
	unchanged := update(&pmv1.Issue{Name: orig.GetName(), Title: "Original", Status: got.GetStatus()})
	assertEqualProto(t, unchanged, got)
	unchanged = update(&pmv1.Issue{Name: orig.GetName()})
	assertEqualProto(t, unchanged, got)
}

func TestUpdateIssueErrors(t *testing.T) {
	projects, s := newServices(t)
	p := create(t, projects, "P").GetName()
	i := createIssue(t, s, p, &pmv1.Issue{Title: "T"})
	mask := func(paths ...string) *fieldmaskpb.FieldMask { return &fieldmaskpb.FieldMask{Paths: paths} }

	tests := []struct {
		name string
		req  *pmv1.UpdateIssueRequest
		want errs.Code
	}{
		{"no issue", &pmv1.UpdateIssueRequest{}, errs.InvalidArgument},
		{"bad name", &pmv1.UpdateIssueRequest{Issue: &pmv1.Issue{Name: ws + "/projects/x", Title: "x"}}, errs.InvalidArgument},
		{"missing", &pmv1.UpdateIssueRequest{Issue: &pmv1.Issue{Name: p + "/issues/9", Title: "x"}}, errs.NotFound},
		{"rank not updatable", &pmv1.UpdateIssueRequest{Issue: &pmv1.Issue{Name: i.GetName()}, UpdateMask: mask("rank")}, errs.InvalidArgument},
		{"name not updatable", &pmv1.UpdateIssueRequest{Issue: &pmv1.Issue{Name: i.GetName()}, UpdateMask: mask("name")}, errs.InvalidArgument},
		{"clearing title", &pmv1.UpdateIssueRequest{Issue: &pmv1.Issue{Name: i.GetName()}, UpdateMask: mask("title")}, errs.InvalidArgument},
		{"clearing status", &pmv1.UpdateIssueRequest{Issue: &pmv1.Issue{Name: i.GetName()}, UpdateMask: mask("status")}, errs.InvalidArgument},
		{"bad date", &pmv1.UpdateIssueRequest{Issue: &pmv1.Issue{Name: i.GetName(), DueDate: "2026-13-01"}}, errs.InvalidArgument},
		{"stale etag", &pmv1.UpdateIssueRequest{Issue: &pmv1.Issue{Name: i.GetName(), Title: "x", Etag: "stale"}}, errs.Aborted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := s.UpdateIssue(t.Context(), tt.req)
			assertCode(t, err, tt.want)
		})
	}
	if got := getIssueOK(t, s, i.GetName()); got.GetEtag() != i.GetEtag() {
		t.Error("a failed update changed the issue")
	}
}

func TestMoveIssue(t *testing.T) {
	projects, s := newServices(t)
	p := create(t, projects, "P").GetName()
	for n := range 4 {
		createIssue(t, s, p, &pmv1.Issue{Title: fmt.Sprint(n + 1)})
	}
	name := func(n int) string { return fmt.Sprintf("%s/issues/%d", p, n) }
	move := func(req *pmv1.MoveIssueRequest) *pmv1.Issue {
		t.Helper()
		resp, err := s.MoveIssue(t.Context(), req)
		if err != nil {
			t.Fatalf("MoveIssue: %v", err)
		}
		return resp.GetIssue()
	}
	before := func(n, anchor int) *pmv1.MoveIssueRequest {
		return &pmv1.MoveIssueRequest{Name: name(n), Position: &pmv1.MoveIssueRequest_Before{Before: name(anchor)}}
	}
	after := func(n, anchor int) *pmv1.MoveIssueRequest {
		return &pmv1.MoveIssueRequest{Name: name(n), Position: &pmv1.MoveIssueRequest_After{After: name(anchor)}}
	}

	original := getIssueOK(t, s, name(4))
	moved := move(before(4, 1)) // to the top
	assertNumbers(t, numbers(t, s, p), "4", "1", "2", "3")
	if moved.GetEtag() == original.GetEtag() || moved.GetTitle() != "4" {
		t.Errorf("moved issue = %v", moved)
	}

	move(after(4, 2)) // into the middle
	assertNumbers(t, numbers(t, s, p), "1", "2", "4", "3")
	move(after(1, 3)) // to the bottom
	assertNumbers(t, numbers(t, s, p), "2", "4", "3", "1")
	move(before(4, 3)) // where it already is
	assertNumbers(t, numbers(t, s, p), "2", "4", "3", "1")
	move(after(2, 4)) // swap neighbors
	assertNumbers(t, numbers(t, s, p), "4", "2", "3", "1")

	other := create(t, projects, "Other").GetName()
	createIssue(t, s, other, &pmv1.Issue{Title: "x"})
	tests := []struct {
		name string
		req  *pmv1.MoveIssueRequest
		want errs.Code
	}{
		{"no position", &pmv1.MoveIssueRequest{Name: name(1)}, errs.InvalidArgument},
		{"bad name", &pmv1.MoveIssueRequest{Name: "x", Position: &pmv1.MoveIssueRequest_Before{Before: name(1)}}, errs.InvalidArgument},
		{"bad anchor", &pmv1.MoveIssueRequest{Name: name(1), Position: &pmv1.MoveIssueRequest_After{After: "x"}}, errs.InvalidArgument},
		{"itself", before(1, 1), errs.InvalidArgument},
		{"other project", &pmv1.MoveIssueRequest{Name: name(1), Position: &pmv1.MoveIssueRequest_Before{Before: other + "/issues/1"}}, errs.InvalidArgument},
		{"missing issue", before(9, 1), errs.NotFound},
		{"missing anchor", before(1, 9), errs.NotFound},
		{"stale etag", &pmv1.MoveIssueRequest{Name: name(1), Etag: "stale", Position: &pmv1.MoveIssueRequest_Before{Before: name(2)}}, errs.Aborted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := s.MoveIssue(t.Context(), tt.req)
			assertCode(t, err, tt.want)
		})
	}
	assertNumbers(t, numbers(t, s, p), "4", "2", "3", "1")

	// New issues still go to the bottom.
	createIssue(t, s, p, &pmv1.Issue{Title: "5"})
	assertNumbers(t, numbers(t, s, p), "4", "2", "3", "1", "5")
}

func TestDeleteIssue(t *testing.T) {
	projects, s := newServices(t)
	p := create(t, projects, "P").GetName()
	i := createIssue(t, s, p, &pmv1.Issue{Title: "Doomed"})

	_, err := s.DeleteIssue(t.Context(), &pmv1.DeleteIssueRequest{Name: i.GetName(), Etag: "stale"})
	assertCode(t, err, errs.Aborted)
	if _, err := s.DeleteIssue(t.Context(), &pmv1.DeleteIssueRequest{Name: i.GetName(), Etag: i.GetEtag()}); err != nil {
		t.Fatal(err)
	}
	_, err = s.GetIssue(t.Context(), &pmv1.GetIssueRequest{Name: i.GetName()})
	assertCode(t, err, errs.NotFound)
	_, err = s.DeleteIssue(t.Context(), &pmv1.DeleteIssueRequest{Name: i.GetName()})
	assertCode(t, err, errs.NotFound)
}

func TestDeleteProjectWithIssues(t *testing.T) {
	projects, s := newServices(t)
	p := create(t, projects, "P").GetName()
	i := createIssue(t, s, p, &pmv1.Issue{Title: "Keep me"})

	_, err := projects.DeleteProject(t.Context(), &pmv1.DeleteProjectRequest{Name: p})
	assertCode(t, err, errs.FailedPrecondition)
	getIssueOK(t, s, i.GetName())

	if _, err := projects.DeleteProject(t.Context(), &pmv1.DeleteProjectRequest{Name: p, Force: true}); err != nil {
		t.Fatal(err)
	}
	_, err = s.GetIssue(t.Context(), &pmv1.GetIssueRequest{Name: i.GetName()})
	assertCode(t, err, errs.NotFound)
}

func assertEqualProto(t *testing.T, got, want *pmv1.Issue) {
	t.Helper()
	if diff := cmp.Diff(want, got, protocmp.Transform()); diff != "" {
		t.Errorf("mismatch (-want +got):\n%s", diff)
	}
}
