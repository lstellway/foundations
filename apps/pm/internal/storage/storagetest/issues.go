package storagetest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/lstellway/foundations/apps/pm/internal/storage"
	pmv1 "github.com/lstellway/foundations/gen/pm/v1"
	"github.com/lstellway/foundations/platform/listing"
	"github.com/lstellway/foundations/platform/listing/listingtest"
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
		Creator:     "users/u2",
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

	_, err := s.Issues().NextNumber(ctx, project(9).GetName())
	assertErr(t, err, storage.ErrNotFound)
}

func testIssueList(t *testing.T, s storage.Store) {
	ctx := t.Context()
	mustCreate(t, s, project(1))
	mustCreate(t, s, project(2))

	// Values tie and vary so that every filter and order has something to
	// tell apart. Ranks disagree with numbers and insertion order.
	var issues []*pmv1.Issue
	for n := range 10 {
		i := issue(1, n+1, fmt.Sprintf("a%d", (n*7)%10))
		i.Title = []string{"Fix", "Write", "fix", ""}[n%4]
		i.Status = pmv1.Issue_Status(n % 6)
		i.Priority = pmv1.Issue_Priority((n * 3) % 5)
		i.DueDate = []string{"2026-02-03", "", "2026-01-15", "2026-02-03", ""}[n%5]
		i.Labels = [][]string{{"bug", "ui"}, nil, {"ui"}, {"bug"}}[n%4]
		i.Creator = []string{"users/u1", "users/u2", "users/u3"}[n%3]
		i.CreateTime = timestamppb.New(epoch.Add(time.Duration(n/3) * time.Minute))
		i.UpdateTime = timestamppb.New(epoch.Add(time.Duration(n%4) * time.Hour))
		issues = append(issues, i)
	}
	for _, i := range []int{4, 9, 0, 7, 2, 5, 1, 8, 3, 6} {
		mustCreateIssue(t, s, issues[i])
	}
	mustCreateIssue(t, s, issue(2, 1, "a0")) // In another project: never listed.

	listingtest.Check(t, storage.IssueSchema, issues, func(q listing.Query) ([]*pmv1.Issue, error) {
		return s.Issues().List(ctx, project(1).GetName(), q)
	})

	got, err := s.Issues().List(ctx, project(9).GetName(), listing.Query{Order: byName(storage.IssueSchema), Limit: 10})
	if err != nil || len(got) != 0 {
		t.Errorf("List in a missing project = %v, %v; want nothing", got, err)
	}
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
	listed, err := s.Issues().List(t.Context(), project(1).GetName(), listing.Query{Order: byName(storage.IssueSchema), Limit: 1})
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

	err := s.Atomic(ctx, func(ctx context.Context) error {
		if _, err := s.Issues().NextNumber(ctx, p); err != nil {
			t.Fatal(err)
		}
		if err := s.Issues().Create(ctx, issue(1, 1, "a0")); err != nil {
			t.Fatal(err)
		}
		return errBoom
	})
	assertErr(t, err, errBoom)

	_, err = s.Issues().Get(ctx, issue(1, 1, "a0").GetName())
	assertErr(t, err, storage.ErrNotFound)
	if n, err := s.Issues().NextNumber(ctx, p); err != nil || n != 1 {
		t.Errorf("NextNumber after rollback = %d, %v; want 1", n, err)
	}
}
