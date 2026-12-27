package sqlite

import (
	"path/filepath"
	"testing"

	"github.com/lstellway/foundations/platform/accounts/storage"
	"github.com/lstellway/foundations/platform/accounts/storage/storagetest"
	"github.com/lstellway/foundations/platform/sqlitedb"
)

func TestStore(t *testing.T) {
	storagetest.Run(t, func(t *testing.T) storage.Store {
		db, err := sqlitedb.Open(filepath.Join(t.TempDir(), "accounts.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		s, err := New(t.Context(), db)
		if err != nil {
			t.Fatal(err)
		}
		return s
	})
}
