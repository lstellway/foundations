package sqlite

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/lstellway/foundations/apps/pm/internal/storage"
	"github.com/lstellway/foundations/apps/pm/internal/storage/storagetest"
)

func open(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestStore(t *testing.T) {
	storagetest.Run(t, func(t *testing.T) storage.Store {
		return open(t, filepath.Join(t.TempDir(), "pm.db"))
	})
}

func TestReopenKeepsDataAndSkipsMigrations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pm.db")
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(t.Context(),
		`INSERT INTO projects (name, display_name, description, create_time, update_time, etag)
		 VALUES ('projects/1', 'One', '', 0, 0, 'e')`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	if _, err := open(t, path).Projects().Get(t.Context(), "projects/1"); err != nil {
		t.Fatalf("data lost after reopen: %v", err)
	}
}

// TestUpgradeFromVersion1 opens a database created before issues existed.
func TestUpgradeFromVersion1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pm.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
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
	db.Close()

	n, err := open(t, path).Issues().NextNumber(t.Context(), "projects/1")
	if err != nil || n != 1 {
		t.Fatalf("NextNumber after upgrade = %d, %v; want 1", n, err)
	}
}
