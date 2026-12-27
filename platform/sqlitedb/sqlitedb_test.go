package sqlitedb

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func open(t *testing.T) *DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func count(t *testing.T, db *DB, table string) int {
	t.Helper()
	var n int
	if err := db.Q(t.Context()).QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestModulesMigrateSeparately(t *testing.T) {
	ctx := t.Context()
	db := open(t)
	a := fstest.MapFS{
		"0001.sql": {Data: []byte("CREATE TABLE a (x INTEGER) STRICT;")},
		"0002.sql": {Data: []byte("ALTER TABLE a ADD COLUMN y INTEGER;")},
	}
	b := fstest.MapFS{"0001.sql": {Data: []byte("CREATE TABLE b (x INTEGER) STRICT;")}}
	for i := 0; i < 2; i++ { // The second round has nothing to do.
		if err := db.Migrate(ctx, "a", a); err != nil {
			t.Fatal(err)
		}
		if err := db.Migrate(ctx, "b", b); err != nil {
			t.Fatal(err)
		}
	}
	for module, want := range map[string]int{"a": 2, "b": 1} {
		if v, err := db.Version(ctx, module); err != nil || v != want {
			t.Errorf("Version(%s) = %d, %v; want %d", module, v, err, want)
		}
	}
	if err := db.Migrate(ctx, "b", fstest.MapFS{}); err == nil {
		t.Error("migrating to fewer migrations than applied succeeded")
	}
	broken := fstest.MapFS{"0001.sql": {Data: []byte("CREATE TABLE c (x INTEGER) STRICT;")}, "0002.sql": {Data: []byte("nonsense")}}
	if err := db.Migrate(ctx, "c", broken); err == nil {
		t.Error("a broken migration succeeded")
	}
	if v, _ := db.Version(ctx, "c"); v != 0 {
		t.Errorf("a broken migration left version %d, want 0", v)
	}
}

func TestAtomicSpansModules(t *testing.T) {
	ctx := t.Context()
	db := open(t)
	for _, table := range []string{"a", "b"} {
		if err := db.Migrate(ctx, table, fstest.MapFS{"0001.sql": {Data: []byte("CREATE TABLE " + table + " (x INTEGER PRIMARY KEY) STRICT;")}}); err != nil {
			t.Fatal(err)
		}
	}
	insert := func(ctx context.Context, table string) error {
		_, err := db.Q(ctx).ExecContext(ctx, "INSERT INTO "+table+" (x) VALUES (1)")
		return err
	}
	boom := errors.New("boom")

	err := db.Atomic(ctx, func(ctx context.Context) error {
		if err := insert(ctx, "a"); err != nil {
			return err
		}
		return db.Atomic(ctx, func(ctx context.Context) error { // Joins.
			if err := insert(ctx, "b"); err != nil {
				return err
			}
			return boom
		})
	})
	if !errors.Is(err, boom) || count(t, db, "a") != 0 || count(t, db, "b") != 0 {
		t.Errorf("after a failed unit of work: err = %v, rows = %d, %d; want boom, 0, 0", err, count(t, db, "a"), count(t, db, "b"))
	}

	if err := db.Atomic(ctx, func(ctx context.Context) error {
		if err := insert(ctx, "a"); err != nil {
			return err
		}
		return insert(ctx, "b")
	}); err != nil {
		t.Fatal(err)
	}
	if count(t, db, "a") != 1 || count(t, db, "b") != 1 {
		t.Error("a successful unit of work did not keep its rows")
	}
	if c := ConstraintOf(insert(ctx, "a")); c != Unique {
		t.Errorf("ConstraintOf(duplicate) = %v, want Unique", c)
	}
}

func TestSecret(t *testing.T) {
	ctx := t.Context()
	db := open(t)
	a, err := db.Secret(ctx, "a", 32)
	if err != nil {
		t.Fatal(err)
	}
	again, err := db.Secret(ctx, "a", 32)
	if err != nil || !bytes.Equal(a, again) {
		t.Errorf("second read = %x, %v; want %x", again, err, a)
	}
	b, err := db.Secret(ctx, "b", 32)
	if err != nil || bytes.Equal(a, b) {
		t.Errorf("another name = %x, %v; want a different secret", b, err)
	}
	if _, err := db.Secret(ctx, "a", 16); err == nil {
		t.Error("Secret accepted a stored secret of the wrong size")
	}
}
