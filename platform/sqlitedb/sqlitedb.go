// Package sqlitedb is the SQLite database that an app's storage modules
// share. Each module (an app's own storage, platform/accounts, ...) keeps its
// own tables and migrations in the same file, and units of work started with
// Atomic span every module.
//
// A unit of work travels in the context: store methods called with the
// context that Atomic passes to its callback run in its transaction. Use
// that context, not the outer one, inside the callback.
package sqlitedb

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"slices"

	"modernc.org/sqlite" // Registers the "sqlite" driver; pure Go, no cgo.
	sqlite3 "modernc.org/sqlite/lib"
)

// DB is a SQLite database shared by storage modules.
type DB struct {
	db *sql.DB
}

// Open opens (creating if needed) the database at path. Each module brings
// its own tables up to date with Migrate.
func Open(path string) (*DB, error) {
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
	return &DB{db: db}, nil
}

func (d *DB) Close() error { return d.db.Close() }

// Querier is what *sql.DB and *sql.Tx have in common.
type Querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type txKey struct{}

type txState struct {
	db *DB
	tx *sql.Tx
}

// Q returns the transaction ctx carries for this database, or the database
// itself outside of Atomic.
func (d *DB) Q(ctx context.Context) Querier {
	if t, ok := ctx.Value(txKey{}).(*txState); ok && t.db == d {
		return t.tx
	}
	return d.db
}

// Atomic runs fn in a transaction, committed if fn returns nil and rolled
// back otherwise. Store methods called with the context passed to fn take
// part in it. Calling Atomic with that context joins the same transaction.
func (d *DB) Atomic(ctx context.Context, fn func(ctx context.Context) error) error {
	if t, ok := ctx.Value(txKey{}).(*txState); ok && t.db == d {
		return fn(ctx)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback() // No effect once committed.
	if err := fn(context.WithValue(ctx, txKey{}, &txState{db: d, tx: tx})); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// Migrate applies, in name order, each *.sql file in migrations that module
// has not applied yet, and records how many it has applied, all in one
// transaction. Never edit or remove a migration once it has been released;
// add a new one.
func (d *DB) Migrate(ctx context.Context, module string, migrations fs.FS) error {
	files, err := fs.Glob(migrations, "*.sql")
	if err != nil {
		return err
	}
	slices.Sort(files)

	return d.Atomic(ctx, func(ctx context.Context) error {
		q := d.Q(ctx)
		version, err := d.Version(ctx, module)
		if err != nil {
			return err
		}
		if version > len(files) {
			return fmt.Errorf("migrate %s: database is at version %d, newer than this program (%d)", module, version, len(files))
		}
		for _, file := range files[version:] {
			script, err := fs.ReadFile(migrations, file)
			if err != nil {
				return err
			}
			if _, err := q.ExecContext(ctx, string(script)); err != nil {
				return fmt.Errorf("migrate %s: %s: %w", module, file, err)
			}
		}
		return d.SetVersion(ctx, module, len(files))
	})
}

// Version reports how many migrations module has applied.
func (d *DB) Version(ctx context.Context, module string) (int, error) {
	if err := d.createVersionTable(ctx); err != nil {
		return 0, err
	}
	var version int
	err := d.Q(ctx).QueryRowContext(ctx,
		`SELECT version FROM schema_migrations WHERE module = ?`, module).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("migrate %s: read version: %w", module, err)
	}
	return version, nil
}

// SetVersion records that module has applied version migrations. Migrate
// calls it; a module calls it directly only to adopt a database whose
// version was recorded some other way.
func (d *DB) SetVersion(ctx context.Context, module string, version int) error {
	if err := d.createVersionTable(ctx); err != nil {
		return err
	}
	_, err := d.Q(ctx).ExecContext(ctx,
		`INSERT INTO schema_migrations (module, version) VALUES (?, ?)
		 ON CONFLICT (module) DO UPDATE SET version = excluded.version`, module, version)
	if err != nil {
		return fmt.Errorf("migrate %s: set version: %w", module, err)
	}
	return nil
}

func (d *DB) createVersionTable(ctx context.Context) error {
	_, err := d.Q(ctx).ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		module  TEXT PRIMARY KEY,
		version INTEGER NOT NULL -- number of migrations applied
	) STRICT`)
	if err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}
	return nil
}

// Secret returns the random secret stored under name, creating one of size
// bytes the first time. Use it for keys that must outlive a restart, such as
// the one that seals page tokens.
func (d *DB) Secret(ctx context.Context, name string, size int) ([]byte, error) {
	var secret []byte
	err := d.Atomic(ctx, func(ctx context.Context) error {
		q := d.Q(ctx)
		_, err := q.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS secrets (
			name  TEXT PRIMARY KEY,
			value BLOB NOT NULL
		) STRICT`)
		if err != nil {
			return err
		}
		err = q.QueryRowContext(ctx, `SELECT value FROM secrets WHERE name = ?`, name).Scan(&secret)
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		secret = make([]byte, size)
		rand.Read(secret) // Never fails.
		_, err = q.ExecContext(ctx, `INSERT INTO secrets (name, value) VALUES (?, ?)`, name, secret)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("secret %s: %w", name, err)
	}
	if len(secret) != size {
		return nil, fmt.Errorf("secret %s: stored secret is %d bytes, want %d", name, len(secret), size)
	}
	return secret, nil
}

// Constraint is the kind of constraint a statement violated.
type Constraint int

const (
	NoConstraint Constraint = iota
	// ForeignKey: a referenced row does not exist.
	ForeignKey
	// Unique: another row has the same key.
	Unique
)

// ConstraintOf reports which kind of constraint err is a violation of.
func ConstraintOf(err error) Constraint {
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() {
		case sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY:
			return ForeignKey
		case sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY, sqlite3.SQLITE_CONSTRAINT_UNIQUE:
			return Unique
		}
	}
	return NoConstraint
}

// ExpectOneRow returns errNone if a statement changed no rows.
func ExpectOneRow(res sql.Result, errNone error) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errNone
	}
	return nil
}
