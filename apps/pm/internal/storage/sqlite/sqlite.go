// Package sqlite is a storage.Store backed by a SQLite database file.
package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"slices"

	"modernc.org/sqlite" // Registers the "sqlite" driver; pure Go, no cgo.
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/lstellway/foundations/apps/pm/internal/storage"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Store is a SQLite storage.Store.
type Store struct {
	db *sql.DB
}

// Open opens (creating if needed) the database at path and brings its schema
// up to date.
func Open(ctx context.Context, path string) (*Store, error) {
	query := url.Values{}
	query.Add("_pragma", "foreign_keys(1)")
	query.Add("_pragma", "journal_mode(WAL)")
	query.Add("_pragma", "busy_timeout(5000)")
	// Take the write lock when a transaction starts, so read-check-write
	// sequences in Atomic cannot interleave with another writer.
	query.Add("_txlock", "immediate")

	db, err := sql.Open("sqlite", "file:"+path+"?"+query.Encode())
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	if err := migrate(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Projects() storage.Projects { return projects{s.db} }
func (s *Store) Issues() storage.Issues     { return issues{s.db} }

func (s *Store) Atomic(ctx context.Context, fn func(storage.Store) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	if err := fn(txStore{tx}); err != nil {
		tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// txStore is the Store seen inside Atomic.
type txStore struct{ tx *sql.Tx }

func (t txStore) Projects() storage.Projects { return projects{t.tx} }
func (t txStore) Issues() storage.Issues     { return issues{t.tx} }

func (t txStore) Atomic(ctx context.Context, fn func(storage.Store) error) error {
	return fn(t)
}

// querier is what *sql.DB and *sql.Tx have in common.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// constraintError turns constraint violations into storage errors: a
// missing referenced row into ErrNotFound and a duplicate into
// ErrAlreadyExists. Other errors are wrapped with op.
func constraintError(err error, op string) error {
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() {
		case sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY:
			return storage.ErrNotFound
		case sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY, sqlite3.SQLITE_CONSTRAINT_UNIQUE:
			return storage.ErrAlreadyExists
		}
	}
	return fmt.Errorf("%s: %w", op, err)
}

// migrate applies, in order, each migration file newer than the database's
// user_version, and records the new version in the same transaction.
func migrate(ctx context.Context, db *sql.DB) error {
	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	slices.Sort(files)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("migrate: begin: %w", err)
	}
	defer tx.Rollback()

	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("migrate: read version: %w", err)
	}
	if version > len(files) {
		return fmt.Errorf("migrate: database is at version %d, newer than this program (%d)", version, len(files))
	}
	for i := version; i < len(files); i++ {
		script, err := migrations.ReadFile(files[i])
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, string(script)); err != nil {
			return fmt.Errorf("migrate: %s: %w", files[i], err)
		}
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", len(files))); err != nil {
		return fmt.Errorf("migrate: set version: %w", err)
	}
	return tx.Commit()
}
