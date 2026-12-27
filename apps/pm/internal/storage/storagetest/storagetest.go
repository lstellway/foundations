// Package storagetest is the behavior every storage.Store implementation must
// have. Each implementation runs it from its own tests:
//
//	func TestStore(t *testing.T) {
//		storagetest.Run(t, func(t *testing.T) storage.Store { return newStore(t) })
//	}
package storagetest

import (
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

func project(n int) *pmv1.Project {
	ts := timestamppb.New(epoch.Add(time.Duration(n) * time.Second))
	return &pmv1.Project{
		Name:        fmt.Sprintf("projects/%03d", n),
		DisplayName: fmt.Sprintf("Project %d", n),
		Description: "Description",
		CreateTime:  ts,
		UpdateTime:  ts,
		Etag:        fmt.Sprintf("etag-%d", n),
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
	_, err := s.Projects().Get(ctx, "projects/missing")
	assertErr(t, err, storage.ErrNotFound)
	assertErr(t, s.Projects().Update(ctx, &pmv1.Project{Name: "projects/missing"}), storage.ErrNotFound)
	assertErr(t, s.Projects().Delete(ctx, "projects/missing"), storage.ErrNotFound)
}

func testProjectList(t *testing.T, s storage.Store) {
	ctx := t.Context()
	// Insert out of order to check that List sorts.
	for _, n := range []int{3, 1, 5, 2, 4} {
		mustCreate(t, s, project(n))
	}

	names := func(ps []*pmv1.Project) []string {
		out := make([]string, len(ps))
		for i, p := range ps {
			out[i] = p.GetName()
		}
		return out
	}

	tests := []struct {
		after string
		limit int
		want  []string
	}{
		{"", 10, []string{"projects/001", "projects/002", "projects/003", "projects/004", "projects/005"}},
		{"", 2, []string{"projects/001", "projects/002"}},
		{"projects/002", 2, []string{"projects/003", "projects/004"}},
		{"projects/005", 2, []string{}},
	}
	for _, tt := range tests {
		got, err := s.Projects().List(ctx, tt.after, tt.limit)
		if err != nil {
			t.Fatalf("List(%q, %d): %v", tt.after, tt.limit, err)
		}
		if diff := cmp.Diff(tt.want, names(got)); diff != "" {
			t.Errorf("List(%q, %d) mismatch (-want +got):\n%s", tt.after, tt.limit, diff)
		}
	}

	all, _ := s.Projects().List(ctx, "", 1)
	assertEqual(t, all[0], project(1))
}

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
	if err := s.Projects().Delete(t.Context(), "projects/001"); err != nil {
		t.Fatal(err)
	}
	_, err := s.Projects().Get(t.Context(), "projects/001")
	assertErr(t, err, storage.ErrNotFound)
	mustGet(t, s, "projects/002")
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
	err := s.Atomic(t.Context(), func(tx storage.Store) error {
		mustCreate(t, tx, project(1))
		// Reads inside the unit of work see its own writes.
		mustGet(t, tx, "projects/001")
		// Nested Atomic joins the same unit of work.
		return tx.Atomic(t.Context(), func(tx storage.Store) error {
			return tx.Projects().Create(t.Context(), project(2))
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	mustGet(t, s, "projects/001")
	mustGet(t, s, "projects/002")
}

func testAtomicRollback(t *testing.T, s storage.Store) {
	mustCreate(t, s, project(1))

	err := s.Atomic(t.Context(), func(tx storage.Store) error {
		mustCreate(t, tx, project(2))
		changed := project(1)
		changed.DisplayName = "changed"
		if err := tx.Projects().Update(t.Context(), changed); err != nil {
			t.Fatal(err)
		}
		if err := tx.Projects().Delete(t.Context(), "projects/001"); err != nil {
			t.Fatal(err)
		}
		return errBoom
	})
	assertErr(t, err, errBoom)

	assertEqual(t, mustGet(t, s, "projects/001"), project(1))
	_, err = s.Projects().Get(t.Context(), "projects/002")
	assertErr(t, err, storage.ErrNotFound)
}
