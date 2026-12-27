package sqlite

import (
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
		`INSERT INTO projects VALUES ('projects/1', 'One', '', 0, 0, 'e')`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	if _, err := open(t, path).Projects().Get(t.Context(), "projects/1"); err != nil {
		t.Fatalf("data lost after reopen: %v", err)
	}
}
