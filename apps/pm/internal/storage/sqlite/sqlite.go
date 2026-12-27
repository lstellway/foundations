// Package sqlite is a storage.Store in a SQLite database that it shares with
// the accounts store.
package sqlite

import (
	"context"
	"embed"
	"fmt"
	"io/fs"

	"github.com/lstellway/foundations/apps/pm/internal/storage"
	"github.com/lstellway/foundations/platform/sqlitedb"
)

//go:embed migrations/*.sql
var migrations embed.FS

// module names pm's tables in the database's migration records.
const module = "pm"

// Store is a SQLite storage.Store.
type Store struct {
	db *sqlitedb.DB
}

// New brings pm's tables in db up to date and returns a store on them.
func New(ctx context.Context, db *sqlitedb.DB) (*Store, error) {
	if err := projectColumnsByField.Check(storage.ProjectSchema); err != nil {
		return nil, err
	}
	if err := issueColumnsByField.Check(storage.IssueSchema); err != nil {
		return nil, err
	}
	if err := adoptUserVersion(ctx, db); err != nil {
		return nil, err
	}
	files, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return nil, err
	}
	if err := db.Migrate(ctx, module, files); err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

// adoptUserVersion moves pm's migration count from where databases created
// before modules shared them kept it, SQLite's user_version, into the
// database's migration records.
func adoptUserVersion(ctx context.Context, db *sqlitedb.DB) error {
	return db.Atomic(ctx, func(ctx context.Context) error {
		var version int
		if err := db.Q(ctx).QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return fmt.Errorf("read user_version: %w", err)
		}
		if version == 0 {
			return nil
		}
		if err := db.SetVersion(ctx, module, version); err != nil {
			return err
		}
		if _, err := db.Q(ctx).ExecContext(ctx, "PRAGMA user_version = 0"); err != nil {
			return fmt.Errorf("reset user_version: %w", err)
		}
		return nil
	})
}

func (s *Store) Projects() storage.Projects { return projects{s.db} }
func (s *Store) Issues() storage.Issues     { return issues{s.db} }

func (s *Store) Atomic(ctx context.Context, fn func(ctx context.Context) error) error {
	return s.db.Atomic(ctx, fn)
}

// CountLegacyProjects returns how many projects date from before
// workspaces, and so are out of the API's reach until AdoptLegacyProjects
// moves them into one.
func (s *Store) CountLegacyProjects(ctx context.Context) (int, error) {
	var n int
	err := s.db.Q(ctx).QueryRowContext(ctx, `SELECT count(*) FROM projects WHERE workspace = ''`).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count legacy projects: %w", err)
	}
	return n, nil
}

// AdoptLegacyProjects moves every project from before workspaces into
// workspace, together with its issues, and returns how many it moved. Their
// names change from "projects/{project}" to
// "{workspace}/projects/{project}". Checking that workspace exists is up to
// the caller.
func (s *Store) AdoptLegacyProjects(ctx context.Context, workspace string) (int, error) {
	var n int
	err := s.db.Atomic(ctx, func(ctx context.Context) error {
		q := s.db.Q(ctx)
		// Issues point at their project's old name until both are renamed.
		// Checking at commit lets the renames happen one table at a time.
		if _, err := q.ExecContext(ctx, `PRAGMA defer_foreign_keys = ON`); err != nil {
			return err
		}
		if _, err := q.ExecContext(ctx,
			`UPDATE issues SET name = ?1 || '/' || name, project = ?1 || '/' || project
			 WHERE project IN (SELECT name FROM projects WHERE workspace = '')`, workspace); err != nil {
			return fmt.Errorf("rename issues: %w", err)
		}
		res, err := q.ExecContext(ctx,
			`UPDATE projects SET name = ?1 || '/' || name, workspace = ?1 WHERE workspace = ''`, workspace)
		if err != nil {
			return fmt.Errorf("rename projects: %w", err)
		}
		moved, err := res.RowsAffected()
		n = int(moved)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("adopt legacy projects: %w", err)
	}
	return n, nil
}

// writeError turns constraint violations into storage errors: a missing
// referenced row into ErrNotFound and a duplicate into ErrAlreadyExists.
// Other errors are wrapped with op.
func writeError(err error, op string) error {
	switch sqlitedb.ConstraintOf(err) {
	case sqlitedb.ForeignKey:
		return storage.ErrNotFound
	case sqlitedb.Unique:
		return storage.ErrAlreadyExists
	}
	return fmt.Errorf("%s: %w", op, err)
}
