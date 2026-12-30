// Package storage defines how accounts are persisted: users, their
// passwords, password links and sessions, workspaces, workspace members and
// API keys.
//
// It knows nothing about the API's rules or about protocols: it saves and
// loads records, and reports ErrNotFound and ErrAlreadyExists. Records are the
// API's proto messages, keyed by resource name; each implementation converts
// them to its own storage format.
//
// Every implementation must pass the suite in package storagetest.
package storage

import (
	"context"
	"errors"
	"strings"
	"time"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/listing"
)

var (
	ErrNotFound      = errors.New("accounts storage: not found")
	ErrAlreadyExists = errors.New("accounts storage: already exists")
)

// Store is the entry point to accounts storage. It shares its database with
// the app's own storage, so units of work span both.
//
// Methods never retain or modify the messages passed to them, and return
// messages the caller may modify freely.
type Store interface {
	Users() Users
	Workspaces() Workspaces
	Members() Members
	APIKeys() APIKeys
	Passwords() Passwords
	PasswordLinks() PasswordLinks
	Sessions() Sessions

	// Atomic runs fn as one unit of work: its changes are all kept if fn
	// returns nil and all discarded otherwise, and reads inside it see a
	// consistent view. Store methods take part when called with the
	// context passed to fn, as do the methods of every other store on the
	// same database. Calling Atomic with that context joins the same unit
	// of work.
	Atomic(ctx context.Context, fn func(ctx context.Context) error) error
}

// Users stores users.
type Users interface {
	// Create stores a new user. It returns ErrAlreadyExists if a user with
	// the same name or email exists.
	Create(ctx context.Context, u *accountsv1.User) error
	// Get returns the user with the given name, or ErrNotFound.
	Get(ctx context.Context, name string) (*accountsv1.User, error)
	// List returns the users q selects. q is parsed against UserSchema.
	List(ctx context.Context, q listing.Query) ([]*accountsv1.User, error)
	// Update replaces a stored user, matched by name, keeping its
	// create_time. It returns ErrNotFound if no such user exists, and
	// ErrAlreadyExists if another user has the same email.
	Update(ctx context.Context, u *accountsv1.User) error
	// CountActiveAdmins returns how many users are admins in STATE_ACTIVE.
	CountActiveAdmins(ctx context.Context) (int, error)
}

// Workspaces stores workspaces.
type Workspaces interface {
	// Create stores a new workspace. It returns ErrAlreadyExists if one
	// with the same name exists.
	Create(ctx context.Context, w *accountsv1.Workspace) error
	// Get returns the workspace with the given name, or ErrNotFound.
	Get(ctx context.Context, name string) (*accountsv1.Workspace, error)
	// ListByMember returns the workspaces that user is a member of and
	// that q selects. q is parsed against WorkspaceSchema.
	ListByMember(ctx context.Context, user string, q listing.Query) ([]*accountsv1.Workspace, error)
	// Update replaces a stored workspace, matched by name, keeping its
	// create_time. It returns ErrNotFound if no such workspace exists.
	Update(ctx context.Context, w *accountsv1.Workspace) error
	// Delete removes a workspace together with its members, or returns
	// ErrNotFound.
	Delete(ctx context.Context, name string) error
}

// Members stores workspace members. A member's name has the form
// "{workspace}/members/{user ID}", where {workspace} is the workspace's name.
type Members interface {
	// Create stores a new member. It returns ErrNotFound if the member's
	// workspace or user does not exist, and ErrAlreadyExists if a member
	// with the same name exists.
	Create(ctx context.Context, m *accountsv1.Member) error
	// Get returns the member with the given name, or ErrNotFound.
	Get(ctx context.Context, name string) (*accountsv1.Member, error)
	// List returns the members of workspace that q selects. q is parsed
	// against MemberSchema.
	List(ctx context.Context, workspace string, q listing.Query) ([]*accountsv1.Member, error)
	// Update replaces a stored member, matched by name, keeping its user
	// and create_time. It returns ErrNotFound if no such member exists.
	Update(ctx context.Context, m *accountsv1.Member) error
	// Delete removes a member, or returns ErrNotFound.
	Delete(ctx context.Context, name string) error
	// CountOwners returns how many members of workspace are owners.
	CountOwners(ctx context.Context, workspace string) (int, error)
}

// APIKeys stores API keys. A key's name has the form
// "{user}/apiKeys/{key ID}", where {user} is the owner's name. The secret
// itself is never stored, only a hash of it.
type APIKeys interface {
	// Create stores a new key with the hash of its secret. It returns
	// ErrNotFound if the key's user does not exist, and ErrAlreadyExists if
	// a key with the same name or secret hash exists.
	Create(ctx context.Context, key *accountsv1.ApiKey, secretHash string) error
	// Get returns the key with the given name, or ErrNotFound.
	Get(ctx context.Context, name string) (*accountsv1.ApiKey, error)
	// GetBySecretHash returns the key whose secret has this hash, or
	// ErrNotFound.
	GetBySecretHash(ctx context.Context, secretHash string) (*accountsv1.ApiKey, error)
	// List returns the keys of user that q selects. q is parsed against
	// APIKeySchema.
	List(ctx context.Context, user string, q listing.Query) ([]*accountsv1.ApiKey, error)
	// SetLastUseTime records when a key was last used, leaving everything
	// else, etag included, as it is. It returns ErrNotFound if no such key
	// exists.
	SetLastUseTime(ctx context.Context, name string, t time.Time) error
	// Delete removes a key, or returns ErrNotFound.
	Delete(ctx context.Context, name string) error
}

// Passwords stores password hashes, at most one per user. A hash is an
// opaque string to storage.
type Passwords interface {
	// Set stores user's password hash, replacing any earlier one. It
	// returns ErrNotFound if the user does not exist.
	Set(ctx context.Context, user, hash string) error
	// Get returns user's password hash, or ErrNotFound if they have none.
	Get(ctx context.Context, user string) (string, error)
}

// PasswordLink is a link that lets whoever opens it set a user's password.
type PasswordLink struct {
	// User is the name of the user whose password it sets.
	User string
	// ExpireTime is when it stops working.
	ExpireTime time.Time
}

// PasswordLinks stores password links, at most one per user. The secret in
// the link is never stored, only a hash of it.
type PasswordLinks interface {
	// Set stores user's link, replacing any earlier one. It returns
	// ErrAlreadyExists if another user's link has the same secret hash,
	// and otherwise ErrNotFound if the user does not exist.
	Set(ctx context.Context, link PasswordLink, secretHash string) error
	// GetBySecretHash returns the link whose secret has this hash, or
	// ErrNotFound.
	GetBySecretHash(ctx context.Context, secretHash string) (PasswordLink, error)
	// Delete removes user's link, or returns ErrNotFound if they have none.
	Delete(ctx context.Context, user string) error
}

// Sessions stores sessions. A session's name has the form
// "{user}/sessions/{session ID}", where {user} is the owner's name. The
// secret itself is never stored, only a hash of it.
type Sessions interface {
	// Create stores a new session with the hash of its secret. It returns
	// ErrNotFound if the session's user does not exist, and
	// ErrAlreadyExists if a session with the same name or secret hash
	// exists.
	Create(ctx context.Context, s *accountsv1.Session, secretHash string) error
	// Get returns the session with the given name, or ErrNotFound.
	Get(ctx context.Context, name string) (*accountsv1.Session, error)
	// GetBySecretHash returns the session whose secret has this hash, or
	// ErrNotFound.
	GetBySecretHash(ctx context.Context, secretHash string) (*accountsv1.Session, error)
	// List returns the sessions of user that q selects. q is parsed
	// against SessionSchema.
	List(ctx context.Context, user string, q listing.Query) ([]*accountsv1.Session, error)
	// Touch records a use of a session: its last_use_time and new
	// expire_time. Everything else, etag included, stays as it is. It
	// returns ErrNotFound if no such session exists.
	Touch(ctx context.Context, name string, lastUse, expire time.Time) error
	// Delete removes a session, or returns ErrNotFound.
	Delete(ctx context.Context, name string) error
	// DeleteExpired removes every session whose expire_time is not after
	// t, and returns how many it removed.
	DeleteExpired(ctx context.Context, t time.Time) (int, error)
	// DeleteForUser removes every session of user except the one named
	// except, which may be empty, and returns how many it removed.
	DeleteForUser(ctx context.Context, user, except string) (int, error)
}

// What List can filter and sort on. The service may allow less; every
// store must support all of it.
var (
	UserSchema = listing.NewSchema(&accountsv1.User{}, listing.Options{
		Filter: []string{"name", "email", "display_name", "admin", "state", "create_time", "update_time"},
		Sort:   []string{"display_name", "email", "create_time", "update_time"},
	})
	WorkspaceSchema = listing.NewSchema(&accountsv1.Workspace{}, listing.Options{
		Filter: []string{"display_name", "create_time", "update_time"},
		Sort:   []string{"display_name", "create_time", "update_time"},
	})
	MemberSchema = listing.NewSchema(&accountsv1.Member{}, listing.Options{
		Filter: []string{"user", "role", "create_time", "update_time"},
		Sort:   []string{"role", "create_time", "update_time"},
	})
	APIKeySchema = listing.NewSchema(&accountsv1.ApiKey{}, listing.Options{
		Filter: []string{"display_name", "read_only", "create_time"},
		Sort:   []string{"display_name", "create_time"},
	})
	SessionSchema = listing.NewSchema(&accountsv1.Session{}, listing.Options{
		Filter: []string{"user_agent", "create_time", "last_use_time", "expire_time"},
		Sort:   []string{"create_time", "last_use_time"},
	})
)

// Parent returns the part of a child resource's name before
// "/{collection}/", such as the workspace in a member's name, or "" if name
// has no such part.
func Parent(name, collection string) string {
	parent, _, ok := strings.Cut(name, "/"+collection+"/")
	if !ok {
		return ""
	}
	return parent
}
