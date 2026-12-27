// Package storagetest is the behavior every storage.Store implementation must
// have. Each implementation runs it from its own tests:
//
//	func TestStore(t *testing.T) {
//		storagetest.Run(t, func(t *testing.T) storage.Store { return newStore(t) })
//	}
package storagetest

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/testing/protocmp"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/lstellway/foundations/apps/pm/internal/storage"
	pmv1 "github.com/lstellway/foundations/gen/pm/v1"
	"github.com/lstellway/foundations/platform/listing"
	"github.com/lstellway/foundations/platform/listing/listingtest"
)

// Run runs the suite. newStore must return an empty store.
func Run(t *testing.T, newStore func(t *testing.T) storage.Store) {
	t.Run("ProjectCreateGet", func(t *testing.T) { testProjectCreateGet(t, newStore(t)) })
	t.Run("ProjectCreateDuplicate", func(t *testing.T) { testProjectCreateDuplicate(t, newStore(t)) })
	t.Run("ProjectNotFound", func(t *testing.T) { testProjectNotFound(t, newStore(t)) })
	t.Run("ProjectList", func(t *testing.T) { testProjectList(t, newStore(t)) })
	t.Run("ProjectUpdate", func(t *testing.T) { testProjectUpdate(t, newStore(t)) })
	t.Run("ProjectDelete", func(t *testing.T) { testProjectDelete(t, newStore(t)) })
	t.Run("ProjectNoAliasing", func(t *testing.T) { testProjectNoAliasing(t, newStore(t)) })
	t.Run("IssueCreateGet", func(t *testing.T) { testIssueCreateGet(t, newStore(t)) })
	t.Run("IssueCreateConflicts", func(t *testing.T) { testIssueCreateConflicts(t, newStore(t)) })
	t.Run("IssueNotFound", func(t *testing.T) { testIssueNotFound(t, newStore(t)) })
	t.Run("IssueNextNumber", func(t *testing.T) { testIssueNextNumber(t, newStore(t)) })
	t.Run("IssueList", func(t *testing.T) { testIssueList(t, newStore(t)) })
	t.Run("IssueUpdate", func(t *testing.T) { testIssueUpdate(t, newStore(t)) })
	t.Run("IssueDelete", func(t *testing.T) { testIssueDelete(t, newStore(t)) })
	t.Run("IssueNoAliasing", func(t *testing.T) { testIssueNoAliasing(t, newStore(t)) })
	t.Run("ProjectDeleteRemovesIssues", func(t *testing.T) { testProjectDeleteRemovesIssues(t, newStore(t)) })
	t.Run("AtomicCommit", func(t *testing.T) { testAtomicCommit(t, newStore(t)) })
	t.Run("AtomicRollback", func(t *testing.T) { testAtomicRollback(t, newStore(t)) })
	t.Run("AtomicRollbackIssues", func(t *testing.T) { testAtomicRollbackIssues(t, newStore(t)) })
}

var errBoom = errors.New("boom")

var epoch = time.Date(2026, 1, 2, 3, 4, 5, 123456789, time.UTC)

// workspace is where the suite's projects live, unless a test says
// otherwise. The pm store does not check that workspaces exist: they live in
// the accounts store.
const workspace = "workspaces/w1"

func project(n int) *pmv1.Project {
	return projectIn(workspace, n)
}

func projectIn(workspace string, n int) *pmv1.Project {
	ts := timestamppb.New(epoch.Add(time.Duration(n) * time.Second))
	return &pmv1.Project{
		Name:        fmt.Sprintf("%s/projects/%03d", workspace, n),
		DisplayName: fmt.Sprintf("Project %d", n),
		Description: "Description",
		CreateTime:  ts,
		UpdateTime:  ts,
		Etag:        fmt.Sprintf("etag-%d", n),
		Creator:     "users/u1",
	}
}

func mustCreate(t *testing.T, s storage.Store, p *pmv1.Project) {
	t.Helper()
	if err := s.Projects().Create(t.Context(), p); err != nil {
		t.Fatalf("Create(%s): %v", p.GetName(), err)
	}
}

func mustGet(t *testing.T, s storage.Store, name string) *pmv1.Project {
	t.Helper()
	p, err := s.Projects().Get(t.Context(), name)
	if err != nil {
		t.Fatalf("Get(%s): %v", name, err)
	}
	return p
}

func assertEqual(t *testing.T, got, want proto.Message) {
	t.Helper()
	if diff := cmp.Diff(want, got, protocmp.Transform()); diff != "" {
		t.Errorf("mismatch (-want +got):\n%s", diff)
	}
}

func assertErr(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("error = %v, want %v", err, want)
	}
}

func testProjectCreateGet(t *testing.T, s storage.Store) {
	p := project(1)
	mustCreate(t, s, p)
	assertEqual(t, mustGet(t, s, p.Name), p)
}

func testProjectCreateDuplicate(t *testing.T, s storage.Store) {
	mustCreate(t, s, project(1))
	assertErr(t, s.Projects().Create(t.Context(), project(1)), storage.ErrAlreadyExists)
}

func testProjectNotFound(t *testing.T, s storage.Store) {
	ctx := t.Context()
	missing := project(9).GetName()
	_, err := s.Projects().Get(ctx, missing)
	assertErr(t, err, storage.ErrNotFound)
	assertErr(t, s.Projects().Update(ctx, project(9)), storage.ErrNotFound)
	assertErr(t, s.Projects().Delete(ctx, missing), storage.ErrNotFound)
}

func testProjectList(t *testing.T, s storage.Store) {
	ctx := t.Context()
	// Values tie and vary so that every filter and order has something to
	// tell apart.
	var projects []*pmv1.Project
	for n := range 8 {
		p := project(n + 1)
		p.DisplayName = []string{"Home", "Garden", "home", ""}[n%4]
		p.Creator = []string{"users/u1", "users/u2"}[n%2]
		p.CreateTime = timestamppb.New(epoch.Add(time.Duration(n/2) * time.Second))
		p.UpdateTime = timestamppb.New(epoch.Add(time.Duration(n%3) * time.Hour))
		projects = append(projects, p)
	}
	// Insert out of order to check that List sorts.
	for _, i := range []int{3, 0, 5, 7, 1, 6, 2, 4} {
		mustCreate(t, s, projects[i])
	}
	// Projects in other workspaces are never listed, even when their names
	// sort in between.
	mustCreate(t, s, projectIn("workspaces/w0", 9))
	mustCreate(t, s, projectIn("workspaces/w2", 10))
	mustCreate(t, s, projectIn("workspaces/w1x", 11))

	listingtest.Check(t, storage.ProjectSchema, projects, func(q listing.Query) ([]*pmv1.Project, error) {
		return s.Projects().List(ctx, workspace, q)
	})

	got, err := s.Projects().List(ctx, "workspaces/none", listing.Query{Order: byName(storage.ProjectSchema), Limit: 10})
	if err != nil || len(got) != 0 {
		t.Errorf("List in an empty workspace = %v, %v; want nothing", got, err)
	}
}

// byName is the order every schema allows.
func byName(s *listing.Schema) []listing.Key { return s.MustParseOrderBy("name") }

func testProjectUpdate(t *testing.T, s storage.Store) {
	original := project(1)
	mustCreate(t, s, original)

	changed := proto.CloneOf(original)
	changed.DisplayName = "Renamed"
	changed.Description = ""
	changed.UpdateTime = timestamppb.New(epoch.Add(time.Hour))
	changed.Etag = "etag-new"
	changed.CreateTime = timestamppb.New(epoch.Add(-time.Hour)) // must be ignored

	if err := s.Projects().Update(t.Context(), changed); err != nil {
		t.Fatal(err)
	}
	want := proto.CloneOf(changed)
	want.CreateTime = original.CreateTime
	assertEqual(t, mustGet(t, s, original.Name), want)
}

func testProjectDelete(t *testing.T, s storage.Store) {
	mustCreate(t, s, project(1))
	mustCreate(t, s, project(2))
	if err := s.Projects().Delete(t.Context(), project(1).GetName()); err != nil {
		t.Fatal(err)
	}
	_, err := s.Projects().Get(t.Context(), project(1).GetName())
	assertErr(t, err, storage.ErrNotFound)
	mustGet(t, s, project(2).GetName())
}

func testProjectNoAliasing(t *testing.T, s storage.Store) {
	p := project(1)
	mustCreate(t, s, p)
	p.DisplayName = "changed after create"

	got := mustGet(t, s, p.Name)
	got.DisplayName = "changed after get"

	assertEqual(t, mustGet(t, s, p.Name), project(1))
}

func testAtomicCommit(t *testing.T, s storage.Store) {
	err := s.Atomic(t.Context(), func(ctx context.Context) error {
		if err := s.Projects().Create(ctx, project(1)); err != nil {
			t.Fatal(err)
		}
		// Reads inside the unit of work see its own writes.
		if _, err := s.Projects().Get(ctx, project(1).GetName()); err != nil {
			t.Fatal(err)
		}
		// Nested Atomic joins the same unit of work.
		return s.Atomic(ctx, func(ctx context.Context) error {
			return s.Projects().Create(ctx, project(2))
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	mustGet(t, s, project(1).GetName())
	mustGet(t, s, project(2).GetName())
}

func testAtomicRollback(t *testing.T, s storage.Store) {
	mustCreate(t, s, project(1))

	err := s.Atomic(t.Context(), func(ctx context.Context) error {
		if err := s.Projects().Create(ctx, project(2)); err != nil {
			t.Fatal(err)
		}
		changed := project(1)
		changed.DisplayName = "changed"
		if err := s.Projects().Update(ctx, changed); err != nil {
			t.Fatal(err)
		}
		if err := s.Projects().Delete(ctx, project(1).GetName()); err != nil {
			t.Fatal(err)
		}
		return errBoom
	})
	assertErr(t, err, errBoom)

	assertEqual(t, mustGet(t, s, project(1).GetName()), project(1))
	_, err = s.Projects().Get(t.Context(), project(2).GetName())
	assertErr(t, err, storage.ErrNotFound)
}
