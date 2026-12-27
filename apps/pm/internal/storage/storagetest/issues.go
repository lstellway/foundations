package storagetest

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/lstellway/foundations/apps/pm/internal/storage"
	pmv1 "github.com/lstellway/foundations/gen/pm/v1"
)

// issue returns issue number n of project(p), ranked by rnk.
func issue(p, n int, rnk string) *pmv1.Issue {
	ts := timestamppb.New(epoch.Add(time.Duration(n) * time.Minute))
	return &pmv1.Issue{
		Name:        fmt.Sprintf("%s/issues/%d", project(p).GetName(), n),
		Title:       fmt.Sprintf("Issue %d", n),
		Description: "Description",
		Status:      pmv1.Issue_STATUS_TODO,
		Priority:    pmv1.Issue_PRIORITY_HIGH,
		DueDate:     "2026-02-03",
		Labels:      []string{"bug", "ui"},
		Rank:        rnk,
		CreateTime:  ts,
		UpdateTime:  ts,
		Etag:        fmt.Sprintf("etag-%d", n),
	}
}

func mustCreateIssue(t *testing.T, s storage.Store, i *pmv1.Issue) {
	t.Helper()
	if err := s.Issues().Create(t.Context(), i); err != nil {
		t.Fatalf("Create(%s): %v", i.GetName(), err)
	}
}

func mustGetIssue(t *testing.T, s storage.Store, name string) *pmv1.Issue {
	t.Helper()
	i, err := s.Issues().Get(t.Context(), name)
	if err != nil {
		t.Fatalf("Get(%s): %v", name, err)
	}
	return i
}

func issueNames(issues []*pmv1.Issue) []string {
	out := make([]string, len(issues))
	for i, issue := range issues {
		out[i] = issue.GetName()
	}
	return out
}

func testIssueCreateGet(t *testing.T, s storage.Store) {
	mustCreate(t, s, project(1))
	i := issue(1, 1, "a0")
	mustCreateIssue(t, s, i)
	assertEqual(t, mustGetIssue(t, s, i.Name), i)

	// Unset optional fields round-trip as unset.
	bare := &pmv1.Issue{
		Name:       project(1).GetName() + "/issues/2",
		Title:      "Bare",
		Status:     pmv1.Issue_STATUS_BACKLOG,
		Rank:       "a1",
		CreateTime: timestamppb.New(epoch),
		UpdateTime: timestamppb.New(epoch),
		Etag:       "e",
	}
	mustCreateIssue(t, s, bare)
	assertEqual(t, mustGetIssue(t, s, bare.Name), bare)
}

func testIssueCreateConflicts(t *testing.T, s storage.Store) {
	ctx := t.Context()
	mustCreate(t, s, project(1))
	mustCreate(t, s, project(2))
	mustCreateIssue(t, s, issue(1, 1, "a0"))

	assertErr(t, s.Issues().Create(ctx, issue(1, 1, "a1")), storage.ErrAlreadyExists) // same name
	assertErr(t, s.Issues().Create(ctx, issue(1, 2, "a0")), storage.ErrAlreadyExists) // same rank, same project
	mustCreateIssue(t, s, issue(2, 1, "a0"))                                          // same rank, other project
	assertErr(t, s.Issues().Create(ctx, issue(3, 1, "a0")), storage.ErrNotFound)      // no such project
}

func testIssueNotFound(t *testing.T, s storage.Store) {
	ctx := t.Context()
	mustCreate(t, s, project(1))
	missing := issue(1, 9, "a0")
	_, err := s.Issues().Get(ctx, missing.Name)
	assertErr(t, err, storage.ErrNotFound)
	assertErr(t, s.Issues().Update(ctx, missing), storage.ErrNotFound)
	assertErr(t, s.Issues().Delete(ctx, missing.Name), storage.ErrNotFound)
}

func testIssueNextNumber(t *testing.T, s storage.Store) {
	ctx := t.Context()
	mustCreate(t, s, project(1))
	mustCreate(t, s, project(2))

	next := func(p string) int64 {
		t.Helper()
		n, err := s.Issues().NextNumber(ctx, p)
		if err != nil {
			t.Fatalf("NextNumber(%s): %v", p, err)
		}
		return n
	}
	p1, p2 := project(1).GetName(), project(2).GetName()
	got := []int64{next(p1), next(p1), next(p2), next(p1)}
	if diff := cmp.Diff([]int64{1, 2, 1, 3}, got); diff != "" {
		t.Errorf("numbers mismatch (-want +got):\n%s", diff)
	}

	_, err := s.Issues().NextNumber(ctx, "projects/missing")
	assertErr(t, err, storage.ErrNotFound)
}

func testIssueList(t *testing.T, s storage.Store) {
	ctx := t.Context()
	mustCreate(t, s, project(1))
	mustCreate(t, s, project(2))

	// Ranks deliberately disagree with numbers and insertion order.
	i1 := issue(1, 1, "a3")
	i2 := issue(1, 2, "a1")
	i2.Status = pmv1.Issue_STATUS_DONE
	i2.Labels = nil
	i3 := issue(1, 3, "a2")
	i3.Status = pmv1.Issue_STATUS_BACKLOG
	i3.Labels = []string{"ui"}
	i4 := issue(1, 4, "a0V")
	for _, i := range []*pmv1.Issue{i1, i2, i3, i4, issue(2, 1, "a0")} {
		mustCreateIssue(t, s, i)
	}

	p := project(1).GetName()
	name := func(n int) string { return fmt.Sprintf("%s/issues/%d", p, n) }
	tests := []struct {
		desc string
		q    storage.IssueQuery
		want []string
	}{
		{"all", storage.IssueQuery{Project: p, Limit: 10}, []string{name(4), name(2), name(3), name(1)}},
		{"limit", storage.IssueQuery{Project: p, Limit: 2}, []string{name(4), name(2)}},
		{"after", storage.IssueQuery{Project: p, After: "a1", Limit: 10}, []string{name(3), name(1)}},
		{"after last", storage.IssueQuery{Project: p, After: "a3", Limit: 10}, []string{}},
		{"reverse", storage.IssueQuery{Project: p, Reverse: true, Limit: 2}, []string{name(1), name(3)}},
		{"reverse after", storage.IssueQuery{Project: p, After: "a2", Reverse: true, Limit: 10}, []string{name(2), name(4)}},
		{"statuses", storage.IssueQuery{Project: p, Statuses: []pmv1.Issue_Status{pmv1.Issue_STATUS_DONE, pmv1.Issue_STATUS_BACKLOG}, Limit: 10}, []string{name(2), name(3)}},
		{"label", storage.IssueQuery{Project: p, Label: "ui", Limit: 10}, []string{name(4), name(3), name(1)}},
		{"label and status", storage.IssueQuery{Project: p, Label: "bug", Statuses: []pmv1.Issue_Status{pmv1.Issue_STATUS_TODO}, Limit: 10}, []string{name(4), name(1)}},
		{"unknown label", storage.IssueQuery{Project: p, Label: "u", Limit: 10}, []string{}},
		{"other project", storage.IssueQuery{Project: project(2).GetName(), Limit: 10}, []string{project(2).GetName() + "/issues/1"}},
		{"no such project", storage.IssueQuery{Project: "projects/missing", Limit: 10}, []string{}},
	}
	for _, tt := range tests {
		got, err := s.Issues().List(ctx, tt.q)
		if err != nil {
			t.Fatalf("%s: %v", tt.desc, err)
		}
		if diff := cmp.Diff(tt.want, issueNames(got)); diff != "" {
			t.Errorf("%s: mismatch (-want +got):\n%s", tt.desc, diff)
		}
	}

	all, _ := s.Issues().List(ctx, storage.IssueQuery{Project: p, Limit: 1})
	assertEqual(t, all[0], i4)
}

func testIssueUpdate(t *testing.T, s storage.Store) {
	mustCreate(t, s, project(1))
	original := issue(1, 1, "a0")
	mustCreateIssue(t, s, original)
	mustCreateIssue(t, s, issue(1, 2, "a1"))

	changed := proto.CloneOf(original)
	changed.Title = "Renamed"
	changed.Description = ""
	changed.Status = pmv1.Issue_STATUS_DONE
	changed.Priority = pmv1.Issue_PRIORITY_UNSPECIFIED
	changed.DueDate = ""
	changed.Labels = []string{"x"}
	changed.Rank = "a2"
	changed.UpdateTime = timestamppb.New(epoch.Add(time.Hour))
	changed.Etag = "etag-new"
	changed.CreateTime = timestamppb.New(epoch.Add(-time.Hour)) // must be ignored

	if err := s.Issues().Update(t.Context(), changed); err != nil {
		t.Fatal(err)
	}
	want := proto.CloneOf(changed)
	want.CreateTime = original.CreateTime
	assertEqual(t, mustGetIssue(t, s, original.Name), want)

	// Taking another issue's rank fails.
	changed.Rank = "a1"
	assertErr(t, s.Issues().Update(t.Context(), changed), storage.ErrAlreadyExists)
}

func testIssueDelete(t *testing.T, s storage.Store) {
	mustCreate(t, s, project(1))
	i1, i2 := issue(1, 1, "a0"), issue(1, 2, "a1")
	mustCreateIssue(t, s, i1)
	mustCreateIssue(t, s, i2)
	if err := s.Issues().Delete(t.Context(), i1.Name); err != nil {
		t.Fatal(err)
	}
	_, err := s.Issues().Get(t.Context(), i1.Name)
	assertErr(t, err, storage.ErrNotFound)
	mustGetIssue(t, s, i2.Name)
}

func testIssueNoAliasing(t *testing.T, s storage.Store) {
	mustCreate(t, s, project(1))
	i := issue(1, 1, "a0")
	mustCreateIssue(t, s, i)
	i.Labels[0] = "changed after create"

	got := mustGetIssue(t, s, i.Name)
	got.Labels[0] = "changed after get"
	listed, err := s.Issues().List(t.Context(), storage.IssueQuery{Project: project(1).GetName(), Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	listed[0].Labels[0] = "changed after list"

	assertEqual(t, mustGetIssue(t, s, i.Name), issue(1, 1, "a0"))
}

func testProjectDeleteRemovesIssues(t *testing.T, s storage.Store) {
	ctx := t.Context()
	mustCreate(t, s, project(1))
	mustCreate(t, s, project(2))
	mustCreateIssue(t, s, issue(1, 1, "a0"))
	mustCreateIssue(t, s, issue(2, 1, "a0"))

	if err := s.Projects().Delete(ctx, project(1).GetName()); err != nil {
		t.Fatal(err)
	}
	_, err := s.Issues().Get(ctx, issue(1, 1, "a0").GetName())
	assertErr(t, err, storage.ErrNotFound)
	_, err = s.Issues().NextNumber(ctx, project(1).GetName())
	assertErr(t, err, storage.ErrNotFound)
	mustGetIssue(t, s, issue(2, 1, "a0").GetName())
}

func testAtomicRollbackIssues(t *testing.T, s storage.Store) {
	ctx := t.Context()
	mustCreate(t, s, project(1))
	p := project(1).GetName()

	err := s.Atomic(ctx, func(tx storage.Store) error {
		if _, err := tx.Issues().NextNumber(ctx, p); err != nil {
			t.Fatal(err)
		}
		mustCreateIssue(t, tx, issue(1, 1, "a0"))
		return errBoom
	})
	assertErr(t, err, errBoom)

	_, err = s.Issues().Get(ctx, issue(1, 1, "a0").GetName())
	assertErr(t, err, storage.ErrNotFound)
	if n, err := s.Issues().NextNumber(ctx, p); err != nil || n != 1 {
		t.Errorf("NextNumber after rollback = %d, %v; want 1", n, err)
	}
}
