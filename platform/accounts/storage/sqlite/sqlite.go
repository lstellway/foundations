// Package sqlite is an accounts storage.Store in a SQLite database that it
// shares with the app's own storage.
package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/accounts/storage"
	"github.com/lstellway/foundations/platform/listing"
	"github.com/lstellway/foundations/platform/sqlitedb"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Store is a SQLite accounts storage.Store.
type Store struct {
	db *sqlitedb.DB
}

// New brings the accounts tables in db up to date and returns a store on
// them.
func New(ctx context.Context, db *sqlitedb.DB) (*Store, error) {
	for _, c := range []struct {
		cols   sqlitedb.Columns
		schema *listing.Schema
	}{
		{userColumnsByField, storage.UserSchema},
		{workspaceColumnsByField, storage.WorkspaceSchema},
		{memberColumnsByField, storage.MemberSchema},
		{apiKeyColumnsByField, storage.APIKeySchema},
		{sessionColumnsByField, storage.SessionSchema},
	} {
		if err := c.cols.Check(c.schema); err != nil {
			return nil, err
		}
	}
	files, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return nil, err
	}
	if err := db.Migrate(ctx, "accounts", files); err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Users() storage.Users                 { return users{s.db} }
func (s *Store) Workspaces() storage.Workspaces       { return workspaces{s.db} }
func (s *Store) Members() storage.Members             { return members{s.db} }
func (s *Store) APIKeys() storage.APIKeys             { return apiKeys{s.db} }
func (s *Store) Passwords() storage.Passwords         { return passwords{s.db} }
func (s *Store) PasswordLinks() storage.PasswordLinks { return passwordLinks{s.db} }
func (s *Store) Sessions() storage.Sessions           { return sessions{s.db} }

func (s *Store) Atomic(ctx context.Context, fn func(ctx context.Context) error) error {
	return s.db.Atomic(ctx, fn)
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

// getOne scans the single row a query returns, mapping no rows to
// ErrNotFound.
func getOne[T any](row *sql.Row, scan func(func(...any) error) (T, error), op string) (T, error) {
	v, err := scan(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return v, storage.ErrNotFound
	}
	if err != nil {
		return v, fmt.Errorf("%s: %w", op, err)
	}
	return v, nil
}

// getAll scans every row a query returns.
func getAll[T any](rows *sql.Rows, err error, scan func(func(...any) error) (T, error), op string) ([]T, error) {
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows.Scan)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return out, nil
}

func count(ctx context.Context, q sqlitedb.Querier, op, query string, args ...any) (int, error) {
	var n int
	if err := q.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	return n, nil
}

// Times are stored as Unix nanoseconds; an unset optional time is NULL.

func nanos(ts *timestamppb.Timestamp) int64 { return ts.AsTime().UnixNano() }

func fromNanos(n int64) *timestamppb.Timestamp { return timestamppb.New(time.Unix(0, n)) }

func optionalNanos(ts *timestamppb.Timestamp) sql.NullInt64 {
	if ts == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: nanos(ts), Valid: true}
}

func fromOptionalNanos(n sql.NullInt64) *timestamppb.Timestamp {
	if !n.Valid {
		return nil
	}
	return fromNanos(n.Int64)
}

type users struct{ db *sqlitedb.DB }

const userColumns = "name, display_name, email, admin, state, create_time, update_time, etag"

func scanUser(scan func(...any) error) (*accountsv1.User, error) {
	var u accountsv1.User
	var state int32
	var createTime, updateTime int64
	if err := scan(&u.Name, &u.DisplayName, &u.Email, &u.Admin, &state, &createTime, &updateTime, &u.Etag); err != nil {
		return nil, err
	}
	u.State = accountsv1.User_State(state)
	u.CreateTime, u.UpdateTime = fromNanos(createTime), fromNanos(updateTime)
	return &u, nil
}

func (u users) Create(ctx context.Context, user *accountsv1.User) error {
	_, err := u.db.Q(ctx).ExecContext(ctx,
		`INSERT INTO users (`+userColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		user.GetName(), user.GetDisplayName(), user.GetEmail(), user.GetAdmin(), int32(user.GetState()),
		nanos(user.GetCreateTime()), nanos(user.GetUpdateTime()), user.GetEtag())
	if err != nil {
		return writeError(err, "create user")
	}
	return nil
}

func (u users) Get(ctx context.Context, name string) (*accountsv1.User, error) {
	row := u.db.Q(ctx).QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE name = ?`, name)
	return getOne(row, scanUser, "get user")
}

// userColumnsByField stores the fields of storage.UserSchema.
var userColumnsByField = sqlitedb.Columns{
	"name": "name", "display_name": "display_name", "email": "email", "admin": "admin",
	"state": "state", "create_time": "create_time", "update_time": "update_time",
}

func (u users) List(ctx context.Context, q listing.Query) ([]*accountsv1.User, error) {
	rows, err := userColumnsByField.Query(ctx, u.db.Q(ctx), `SELECT `+userColumns+` FROM users WHERE TRUE`, nil, q)
	return getAll(rows, err, scanUser, "list users")
}

func (u users) Update(ctx context.Context, user *accountsv1.User) error {
	res, err := u.db.Q(ctx).ExecContext(ctx,
		`UPDATE users SET display_name = ?, email = ?, admin = ?, state = ?, update_time = ?, etag = ?
		 WHERE name = ?`,
		user.GetDisplayName(), user.GetEmail(), user.GetAdmin(), int32(user.GetState()),
		nanos(user.GetUpdateTime()), user.GetEtag(), user.GetName())
	if err != nil {
		return writeError(err, "update user")
	}
	return sqlitedb.ExpectOneRow(res, storage.ErrNotFound)
}

func (u users) CountActiveAdmins(ctx context.Context) (int, error) {
	return count(ctx, u.db.Q(ctx), "count admins",
		`SELECT count(*) FROM users WHERE admin AND state = ?`, int32(accountsv1.User_STATE_ACTIVE))
}

type workspaces struct{ db *sqlitedb.DB }

const workspaceColumns = "name, display_name, create_time, update_time, etag"

func scanWorkspace(scan func(...any) error) (*accountsv1.Workspace, error) {
	var w accountsv1.Workspace
	var createTime, updateTime int64
	if err := scan(&w.Name, &w.DisplayName, &createTime, &updateTime, &w.Etag); err != nil {
		return nil, err
	}
	w.CreateTime, w.UpdateTime = fromNanos(createTime), fromNanos(updateTime)
	return &w, nil
}

func (w workspaces) Create(ctx context.Context, ws *accountsv1.Workspace) error {
	_, err := w.db.Q(ctx).ExecContext(ctx,
		`INSERT INTO workspaces (`+workspaceColumns+`) VALUES (?, ?, ?, ?, ?)`,
		ws.GetName(), ws.GetDisplayName(), nanos(ws.GetCreateTime()), nanos(ws.GetUpdateTime()), ws.GetEtag())
	if err != nil {
		return writeError(err, "create workspace")
	}
	return nil
}

func (w workspaces) Get(ctx context.Context, name string) (*accountsv1.Workspace, error) {
	row := w.db.Q(ctx).QueryRowContext(ctx, `SELECT `+workspaceColumns+` FROM workspaces WHERE name = ?`, name)
	return getOne(row, scanWorkspace, "get workspace")
}

// workspaceColumnsByField stores the fields of storage.WorkspaceSchema.
var workspaceColumnsByField = sqlitedb.Columns{
	"name": "name", "display_name": "display_name", "create_time": "create_time", "update_time": "update_time",
}

func (w workspaces) ListByMember(ctx context.Context, user string, q listing.Query) ([]*accountsv1.Workspace, error) {
	rows, err := workspaceColumnsByField.Query(ctx, w.db.Q(ctx),
		`SELECT `+workspaceColumns+` FROM workspaces
		 WHERE name IN (SELECT workspace FROM members WHERE user_name = ?)`, []any{user}, q)
	return getAll(rows, err, scanWorkspace, "list workspaces")
}

func (w workspaces) Update(ctx context.Context, ws *accountsv1.Workspace) error {
	res, err := w.db.Q(ctx).ExecContext(ctx,
		`UPDATE workspaces SET display_name = ?, update_time = ?, etag = ? WHERE name = ?`,
		ws.GetDisplayName(), nanos(ws.GetUpdateTime()), ws.GetEtag(), ws.GetName())
	if err != nil {
		return fmt.Errorf("update workspace: %w", err)
	}
	return sqlitedb.ExpectOneRow(res, storage.ErrNotFound)
}

func (w workspaces) Delete(ctx context.Context, name string) error {
	res, err := w.db.Q(ctx).ExecContext(ctx, `DELETE FROM workspaces WHERE name = ?`, name)
	if err != nil {
		return fmt.Errorf("delete workspace: %w", err)
	}
	return sqlitedb.ExpectOneRow(res, storage.ErrNotFound)
}

type members struct{ db *sqlitedb.DB }

const memberColumns = "name, user_name, role, create_time, update_time, etag"

func scanMember(scan func(...any) error) (*accountsv1.Member, error) {
	var m accountsv1.Member
	var role int32
	var createTime, updateTime int64
	if err := scan(&m.Name, &m.User, &role, &createTime, &updateTime, &m.Etag); err != nil {
		return nil, err
	}
	m.Role = accountsv1.Member_Role(role)
	m.CreateTime, m.UpdateTime = fromNanos(createTime), fromNanos(updateTime)
	return &m, nil
}

func (m members) Create(ctx context.Context, member *accountsv1.Member) error {
	_, err := m.db.Q(ctx).ExecContext(ctx,
		`INSERT INTO members (workspace, `+memberColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		storage.Parent(member.GetName(), "members"), member.GetName(), member.GetUser(), int32(member.GetRole()),
		nanos(member.GetCreateTime()), nanos(member.GetUpdateTime()), member.GetEtag())
	if err != nil {
		return writeError(err, "create member")
	}
	return nil
}

func (m members) Get(ctx context.Context, name string) (*accountsv1.Member, error) {
	row := m.db.Q(ctx).QueryRowContext(ctx, `SELECT `+memberColumns+` FROM members WHERE name = ?`, name)
	return getOne(row, scanMember, "get member")
}

// memberColumnsByField stores the fields of storage.MemberSchema.
var memberColumnsByField = sqlitedb.Columns{
	"name": "name", "user": "user_name", "role": "role", "create_time": "create_time", "update_time": "update_time",
}

func (m members) List(ctx context.Context, workspace string, q listing.Query) ([]*accountsv1.Member, error) {
	rows, err := memberColumnsByField.Query(ctx, m.db.Q(ctx),
		`SELECT `+memberColumns+` FROM members WHERE workspace = ?`, []any{workspace}, q)
	return getAll(rows, err, scanMember, "list members")
}

func (m members) Update(ctx context.Context, member *accountsv1.Member) error {
	res, err := m.db.Q(ctx).ExecContext(ctx,
		`UPDATE members SET role = ?, update_time = ?, etag = ? WHERE name = ?`,
		int32(member.GetRole()), nanos(member.GetUpdateTime()), member.GetEtag(), member.GetName())
	if err != nil {
		return fmt.Errorf("update member: %w", err)
	}
	return sqlitedb.ExpectOneRow(res, storage.ErrNotFound)
}

func (m members) Delete(ctx context.Context, name string) error {
	res, err := m.db.Q(ctx).ExecContext(ctx, `DELETE FROM members WHERE name = ?`, name)
	if err != nil {
		return fmt.Errorf("delete member: %w", err)
	}
	return sqlitedb.ExpectOneRow(res, storage.ErrNotFound)
}

func (m members) CountOwners(ctx context.Context, workspace string) (int, error) {
	return count(ctx, m.db.Q(ctx), "count owners",
		`SELECT count(*) FROM members WHERE workspace = ? AND role = ?`,
		workspace, int32(accountsv1.Member_ROLE_OWNER))
}

type apiKeys struct{ db *sqlitedb.DB }

const apiKeyColumns = "name, display_name, read_only, expire_time, last_use_time, create_time, etag"

func scanAPIKey(scan func(...any) error) (*accountsv1.ApiKey, error) {
	var k accountsv1.ApiKey
	var expireTime, lastUseTime sql.NullInt64
	var createTime int64
	if err := scan(&k.Name, &k.DisplayName, &k.ReadOnly, &expireTime, &lastUseTime, &createTime, &k.Etag); err != nil {
		return nil, err
	}
	k.ExpireTime, k.LastUseTime = fromOptionalNanos(expireTime), fromOptionalNanos(lastUseTime)
	k.CreateTime = fromNanos(createTime)
	return &k, nil
}

func (k apiKeys) Create(ctx context.Context, key *accountsv1.ApiKey, secretHash string) error {
	_, err := k.db.Q(ctx).ExecContext(ctx,
		`INSERT INTO api_keys (user_name, secret_hash, `+apiKeyColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		storage.Parent(key.GetName(), "apiKeys"), secretHash,
		key.GetName(), key.GetDisplayName(), key.GetReadOnly(),
		optionalNanos(key.GetExpireTime()), optionalNanos(key.GetLastUseTime()),
		nanos(key.GetCreateTime()), key.GetEtag())
	if err != nil {
		return writeError(err, "create API key")
	}
	return nil
}

func (k apiKeys) Get(ctx context.Context, name string) (*accountsv1.ApiKey, error) {
	row := k.db.Q(ctx).QueryRowContext(ctx, `SELECT `+apiKeyColumns+` FROM api_keys WHERE name = ?`, name)
	return getOne(row, scanAPIKey, "get API key")
}

func (k apiKeys) GetBySecretHash(ctx context.Context, secretHash string) (*accountsv1.ApiKey, error) {
	row := k.db.Q(ctx).QueryRowContext(ctx, `SELECT `+apiKeyColumns+` FROM api_keys WHERE secret_hash = ?`, secretHash)
	return getOne(row, scanAPIKey, "get API key by secret")
}

// apiKeyColumnsByField stores the fields of storage.APIKeySchema. The
// schema leaves out expire_time and last_use_time, which can be NULL.
var apiKeyColumnsByField = sqlitedb.Columns{
	"name": "name", "display_name": "display_name", "read_only": "read_only", "create_time": "create_time",
}

func (k apiKeys) List(ctx context.Context, user string, q listing.Query) ([]*accountsv1.ApiKey, error) {
	rows, err := apiKeyColumnsByField.Query(ctx, k.db.Q(ctx),
		`SELECT `+apiKeyColumns+` FROM api_keys WHERE user_name = ?`, []any{user}, q)
	return getAll(rows, err, scanAPIKey, "list API keys")
}

func (k apiKeys) SetLastUseTime(ctx context.Context, name string, t time.Time) error {
	res, err := k.db.Q(ctx).ExecContext(ctx,
		`UPDATE api_keys SET last_use_time = ? WHERE name = ?`, t.UnixNano(), name)
	if err != nil {
		return fmt.Errorf("set API key last use time: %w", err)
	}
	return sqlitedb.ExpectOneRow(res, storage.ErrNotFound)
}

func (k apiKeys) Delete(ctx context.Context, name string) error {
	res, err := k.db.Q(ctx).ExecContext(ctx, `DELETE FROM api_keys WHERE name = ?`, name)
	if err != nil {
		return fmt.Errorf("delete API key: %w", err)
	}
	return sqlitedb.ExpectOneRow(res, storage.ErrNotFound)
}

type passwords struct{ db *sqlitedb.DB }

func (p passwords) Set(ctx context.Context, user, hash string) error {
	_, err := p.db.Q(ctx).ExecContext(ctx,
		`INSERT INTO passwords (user_name, hash) VALUES (?, ?)
		 ON CONFLICT (user_name) DO UPDATE SET hash = excluded.hash`, user, hash)
	if err != nil {
		return writeError(err, "set password")
	}
	return nil
}

func (p passwords) Get(ctx context.Context, user string) (string, error) {
	row := p.db.Q(ctx).QueryRowContext(ctx, `SELECT hash FROM passwords WHERE user_name = ?`, user)
	return getOne(row, func(scan func(...any) error) (string, error) {
		var hash string
		err := scan(&hash)
		return hash, err
	}, "get password")
}

type passwordLinks struct{ db *sqlitedb.DB }

func (p passwordLinks) Set(ctx context.Context, link storage.PasswordLink, secretHash string) error {
	_, err := p.db.Q(ctx).ExecContext(ctx,
		`INSERT INTO password_links (user_name, secret_hash, expire_time) VALUES (?, ?, ?)
		 ON CONFLICT (user_name) DO UPDATE SET secret_hash = excluded.secret_hash, expire_time = excluded.expire_time`,
		link.User, secretHash, link.ExpireTime.UnixNano())
	if err != nil {
		return writeError(err, "set password link")
	}
	return nil
}

func (p passwordLinks) GetBySecretHash(ctx context.Context, secretHash string) (storage.PasswordLink, error) {
	row := p.db.Q(ctx).QueryRowContext(ctx,
		`SELECT user_name, expire_time FROM password_links WHERE secret_hash = ?`, secretHash)
	return getOne(row, func(scan func(...any) error) (storage.PasswordLink, error) {
		var link storage.PasswordLink
		var expire int64
		err := scan(&link.User, &expire)
		link.ExpireTime = time.Unix(0, expire)
		return link, err
	}, "get password link")
}

func (p passwordLinks) Delete(ctx context.Context, user string) error {
	res, err := p.db.Q(ctx).ExecContext(ctx, `DELETE FROM password_links WHERE user_name = ?`, user)
	if err != nil {
		return fmt.Errorf("delete password link: %w", err)
	}
	return sqlitedb.ExpectOneRow(res, storage.ErrNotFound)
}

type sessions struct{ db *sqlitedb.DB }

const sessionColumns = "name, user_agent, create_time, last_use_time, expire_time, etag"

func scanSession(scan func(...any) error) (*accountsv1.Session, error) {
	var s accountsv1.Session
	var createTime, lastUseTime, expireTime int64
	if err := scan(&s.Name, &s.UserAgent, &createTime, &lastUseTime, &expireTime, &s.Etag); err != nil {
		return nil, err
	}
	s.CreateTime, s.LastUseTime, s.ExpireTime = fromNanos(createTime), fromNanos(lastUseTime), fromNanos(expireTime)
	return &s, nil
}

func (s sessions) Create(ctx context.Context, session *accountsv1.Session, secretHash string) error {
	_, err := s.db.Q(ctx).ExecContext(ctx,
		`INSERT INTO sessions (user_name, secret_hash, `+sessionColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		storage.Parent(session.GetName(), "sessions"), secretHash,
		session.GetName(), session.GetUserAgent(), nanos(session.GetCreateTime()),
		nanos(session.GetLastUseTime()), nanos(session.GetExpireTime()), session.GetEtag())
	if err != nil {
		return writeError(err, "create session")
	}
	return nil
}

func (s sessions) Get(ctx context.Context, name string) (*accountsv1.Session, error) {
	row := s.db.Q(ctx).QueryRowContext(ctx, `SELECT `+sessionColumns+` FROM sessions WHERE name = ?`, name)
	return getOne(row, scanSession, "get session")
}

func (s sessions) GetBySecretHash(ctx context.Context, secretHash string) (*accountsv1.Session, error) {
	row := s.db.Q(ctx).QueryRowContext(ctx, `SELECT `+sessionColumns+` FROM sessions WHERE secret_hash = ?`, secretHash)
	return getOne(row, scanSession, "get session by secret")
}

// sessionColumnsByField stores the fields of storage.SessionSchema.
var sessionColumnsByField = sqlitedb.Columns{
	"name": "name", "user_agent": "user_agent", "create_time": "create_time",
	"last_use_time": "last_use_time", "expire_time": "expire_time",
}

func (s sessions) List(ctx context.Context, user string, q listing.Query) ([]*accountsv1.Session, error) {
	rows, err := sessionColumnsByField.Query(ctx, s.db.Q(ctx),
		`SELECT `+sessionColumns+` FROM sessions WHERE user_name = ?`, []any{user}, q)
	return getAll(rows, err, scanSession, "list sessions")
}

func (s sessions) Touch(ctx context.Context, name string, lastUse, expire time.Time) error {
	res, err := s.db.Q(ctx).ExecContext(ctx,
		`UPDATE sessions SET last_use_time = ?, expire_time = ? WHERE name = ?`,
		lastUse.UnixNano(), expire.UnixNano(), name)
	if err != nil {
		return fmt.Errorf("touch session: %w", err)
	}
	return sqlitedb.ExpectOneRow(res, storage.ErrNotFound)
}

func (s sessions) Delete(ctx context.Context, name string) error {
	res, err := s.db.Q(ctx).ExecContext(ctx, `DELETE FROM sessions WHERE name = ?`, name)
	if err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return sqlitedb.ExpectOneRow(res, storage.ErrNotFound)
}

func (s sessions) DeleteForUser(ctx context.Context, user, except string) (int, error) {
	res, err := s.db.Q(ctx).ExecContext(ctx, `DELETE FROM sessions WHERE user_name = ? AND name != ?`, user, except)
	if err != nil {
		return 0, fmt.Errorf("delete user's sessions: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("delete user's sessions: %w", err)
	}
	return int(n), nil
}

func (s sessions) DeleteExpired(ctx context.Context, t time.Time) (int, error) {
	res, err := s.db.Q(ctx).ExecContext(ctx, `DELETE FROM sessions WHERE expire_time <= ?`, t.UnixNano())
	if err != nil {
		return 0, fmt.Errorf("delete expired sessions: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("delete expired sessions: %w", err)
	}
	return int(n), nil
}
