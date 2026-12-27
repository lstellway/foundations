package sqlite

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/lstellway/foundations/apps/pm/internal/storage"
	"github.com/lstellway/foundations/apps/pm/internal/storage/storagetest"
	"github.com/lstellway/foundations/platform/listing"
	"github.com/lstellway/foundations/platform/sqlitedb"
)

func open(t *testing.T, path string) *Store {
	t.Helper()
	db, err := sqlitedb.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s, err := New(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestStore(t *testing.T) {
	storagetest.Run(t, func(t *testing.T) storage.Store {
		return open(t, filepath.Join(t.TempDir(), "pm.db"))
	})
}

func TestReopenKeepsDataAndSkipsMigrations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pm.db")
	s := open(t, path)
	if _, err := s.db.Q(t.Context()).ExecContext(t.Context(),
		`INSERT INTO projects (workspace, name, display_name, description, create_time, update_time, etag)
		 VALUES ('workspaces/w', 'workspaces/w/projects/1', 'One', '', 0, 0, 'e')`); err != nil {
		t.Fatal(err)
	}
	s.db.Close()

	if _, err := open(t, path).Projects().Get(t.Context(), "workspaces/w/projects/1"); err != nil {
		t.Fatalf("data lost after reopen: %v", err)
	}
}

// createVersion1 creates a database the way pm did before issues and
// workspaces existed, with one project.
func createVersion1(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v1, err := migrations.ReadFile("migrations/0001_projects.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		string(v1),
		`INSERT INTO projects VALUES ('projects/1', 'One', '', 0, 0, 'e')`,
		`PRAGMA user_version = 1`,
	} {
		if _, err := db.ExecContext(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
}

// TestUpgradeFromVersion1 opens a database created before issues existed,
// and moves its project into a workspace.
func TestUpgradeFromVersion1(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "pm.db")
	createVersion1(t, path)
	s := open(t, path)

	if v, err := s.db.Version(ctx, module); err != nil || v != 3 {
		t.Fatalf("pm version after upgrade = %d, %v; want 3", v, err)
	}
	// The old project is out of the API's reach until adopted.
	if n, err := s.CountLegacyProjects(ctx); err != nil || n != 1 {
		t.Fatalf("CountLegacyProjects = %d, %v; want 1", n, err)
	}
	if n, err := s.Issues().NextNumber(ctx, "projects/1"); err != nil || n != 1 {
		t.Fatalf("NextNumber = %d, %v; want 1", n, err)
	}
	if _, err := s.db.Q(ctx).ExecContext(ctx,
		`INSERT INTO issues (name, project, title, description, status, priority, due_date, labels, rank, create_time, update_time, etag)
		 VALUES ('projects/1/issues/1', 'projects/1', 'Old', '', 1, 0, '', '[]', 'a0', 0, 0, 'e')`); err != nil {
		t.Fatal(err)
	}

	n, err := s.AdoptLegacyProjects(ctx, "workspaces/w")
	if err != nil || n != 1 {
		t.Fatalf("AdoptLegacyProjects = %d, %v; want 1", n, err)
	}
	projects, err := s.Projects().List(ctx, "workspaces/w", listing.Query{
		Order: storage.ProjectSchema.MustParseOrderBy(""), Limit: 10,
	})
	if err != nil || len(projects) != 1 || projects[0].GetName() != "workspaces/w/projects/1" {
		t.Fatalf("projects in workspace = %v, %v; want the adopted project", projects, err)
	}
	if _, err := s.Issues().Get(ctx, "workspaces/w/projects/1/issues/1"); err != nil {
		t.Errorf("adopted project's issue: %v", err)
	}
	// Its issue counter came along.
	if n, err := s.Issues().NextNumber(ctx, "workspaces/w/projects/1"); err != nil || n != 2 {
		t.Errorf("NextNumber after adopting = %d, %v; want 2", n, err)
	}
	// Deleting the project still deletes its issues.
	if err := s.Projects().Delete(ctx, "workspaces/w/projects/1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Issues().Get(ctx, "workspaces/w/projects/1/issues/1"); err != storage.ErrNotFound {
		t.Errorf("issue after deleting its project: %v, want ErrNotFound", err)
	}
}
