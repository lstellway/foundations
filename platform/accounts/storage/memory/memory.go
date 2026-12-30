// Package memory is an accounts storage.Store kept in process memory. It is
// meant for tests and local experiments: data is lost when the process
// exits, and Atomic copies all data, so it does not suit large data sets.
package memory

import (
	"context"
	"maps"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/accounts/storage"
	"github.com/lstellway/foundations/platform/listing"
	"github.com/lstellway/foundations/platform/memdb"
)

// Store is an in-memory accounts storage.Store.
type Store struct {
	db *memdb.DB
	d  *data
}

// New returns an empty store on db, which it shares with the app's other
// in-memory stores.
func New(db *memdb.DB) *Store {
	s := &Store{db: db, d: &data{
		users:      map[string]*accountsv1.User{},
		workspaces: map[string]*accountsv1.Workspace{},
		members:    map[string]*accountsv1.Member{},
		keys:       map[string]*accountsv1.ApiKey{},
		keyHashes:  map[string]string{},
		passwords:  map[string]string{},
		pwLinks:    map[string]passwordLink{},
		sessions:   map[string]*accountsv1.Session{},
		sessHashes: map[string]string{},
	}}
	db.Register(func() func() {
		snapshot := s.d.clone()
		return func() { *s.d = *snapshot }
	})
	return s
}

func (s *Store) Users() storage.Users                 { return users{s} }
func (s *Store) Workspaces() storage.Workspaces       { return workspaces{s} }
func (s *Store) Members() storage.Members             { return members{s} }
func (s *Store) APIKeys() storage.APIKeys             { return apiKeys{s} }
func (s *Store) Passwords() storage.Passwords         { return passwords{s} }
func (s *Store) PasswordLinks() storage.PasswordLinks { return passwordLinks{s} }
func (s *Store) Sessions() storage.Sessions           { return sessions{s} }

func (s *Store) Atomic(ctx context.Context, fn func(ctx context.Context) error) error {
	return s.db.Atomic(ctx, fn)
}

// data holds every record. Stored messages are never modified in place:
// writes store a fresh clone, which is what lets clone copy only the maps.
type data struct {
	users      map[string]*accountsv1.User
	workspaces map[string]*accountsv1.Workspace
	members    map[string]*accountsv1.Member
	keys       map[string]*accountsv1.ApiKey
	keyHashes  map[string]string       // key name to secret hash
	passwords  map[string]string       // user name to password hash
	pwLinks    map[string]passwordLink // user name to password link
	sessions   map[string]*accountsv1.Session
	sessHashes map[string]string // session name to secret hash
}

func (d *data) clone() *data {
	return &data{
		users:      maps.Clone(d.users),
		workspaces: maps.Clone(d.workspaces),
		members:    maps.Clone(d.members),
		keys:       maps.Clone(d.keys),
		keyHashes:  maps.Clone(d.keyHashes),
		passwords:  maps.Clone(d.passwords),
		pwLinks:    maps.Clone(d.pwLinks),
		sessions:   maps.Clone(d.sessions),
		sessHashes: maps.Clone(d.sessHashes),
	}
}

// list returns clones of the values in m that pass keep and that q selects.
func list[M proto.Message](m map[string]M, q listing.Query, keep func(name string) bool) []M {
	var in []M
	for name, v := range m {
		if keep(name) {
			in = append(in, v)
		}
	}
	selected := listing.Select(q, in)
	out := make([]M, len(selected))
	for i, v := range selected {
		out[i] = proto.CloneOf(v)
	}
	return out
}

type users struct{ *Store }

func (u users) Create(ctx context.Context, user *accountsv1.User) error {
	defer u.db.Lock(ctx)()
	if _, ok := u.d.users[user.GetName()]; ok || u.emailTaken(user) {
		return storage.ErrAlreadyExists
	}
	u.d.users[user.GetName()] = proto.CloneOf(user)
	return nil
}

func (u users) Get(ctx context.Context, name string) (*accountsv1.User, error) {
	defer u.db.Lock(ctx)()
	user, ok := u.d.users[name]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return proto.CloneOf(user), nil
}

func (u users) List(ctx context.Context, q listing.Query) ([]*accountsv1.User, error) {
	defer u.db.Lock(ctx)()
	return list(u.d.users, q, func(string) bool { return true }), nil
}

func (u users) Update(ctx context.Context, user *accountsv1.User) error {
	defer u.db.Lock(ctx)()
	existing, ok := u.d.users[user.GetName()]
	if !ok {
		return storage.ErrNotFound
	}
	if u.emailTaken(user) {
		return storage.ErrAlreadyExists
	}
	updated := proto.CloneOf(user)
	updated.CreateTime = existing.GetCreateTime()
	u.d.users[user.GetName()] = updated
	return nil
}

func (u users) CountActiveAdmins(ctx context.Context) (int, error) {
	defer u.db.Lock(ctx)()
	n := 0
	for _, user := range u.d.users {
		if user.GetAdmin() && user.GetState() == accountsv1.User_STATE_ACTIVE {
			n++
		}
	}
	return n, nil
}

// emailTaken reports whether another user has user's email.
func (u users) emailTaken(user *accountsv1.User) bool {
	for name, other := range u.d.users {
		if name != user.GetName() && other.GetEmail() == user.GetEmail() {
			return true
		}
	}
	return false
}

type workspaces struct{ *Store }

func (w workspaces) Create(ctx context.Context, ws *accountsv1.Workspace) error {
	defer w.db.Lock(ctx)()
	if _, ok := w.d.workspaces[ws.GetName()]; ok {
		return storage.ErrAlreadyExists
	}
	w.d.workspaces[ws.GetName()] = proto.CloneOf(ws)
	return nil
}

func (w workspaces) Get(ctx context.Context, name string) (*accountsv1.Workspace, error) {
	defer w.db.Lock(ctx)()
	ws, ok := w.d.workspaces[name]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return proto.CloneOf(ws), nil
}

func (w workspaces) ListByMember(ctx context.Context, user string, q listing.Query) ([]*accountsv1.Workspace, error) {
	defer w.db.Lock(ctx)()
	id := strings.TrimPrefix(user, "users/")
	return list(w.d.workspaces, q, func(name string) bool {
		_, ok := w.d.members[name+"/members/"+id]
		return ok
	}), nil
}

func (w workspaces) Update(ctx context.Context, ws *accountsv1.Workspace) error {
	defer w.db.Lock(ctx)()
	existing, ok := w.d.workspaces[ws.GetName()]
	if !ok {
		return storage.ErrNotFound
	}
	updated := proto.CloneOf(ws)
	updated.CreateTime = existing.GetCreateTime()
	w.d.workspaces[ws.GetName()] = updated
	return nil
}

func (w workspaces) Delete(ctx context.Context, name string) error {
	defer w.db.Lock(ctx)()
	if _, ok := w.d.workspaces[name]; !ok {
		return storage.ErrNotFound
	}
	delete(w.d.workspaces, name)
	maps.DeleteFunc(w.d.members, func(member string, _ *accountsv1.Member) bool {
		return storage.Parent(member, "members") == name
	})
	return nil
}

type members struct{ *Store }

func (m members) Create(ctx context.Context, member *accountsv1.Member) error {
	defer m.db.Lock(ctx)()
	if _, ok := m.d.workspaces[storage.Parent(member.GetName(), "members")]; !ok {
		return storage.ErrNotFound
	}
	if _, ok := m.d.users[member.GetUser()]; !ok {
		return storage.ErrNotFound
	}
	if _, ok := m.d.members[member.GetName()]; ok {
		return storage.ErrAlreadyExists
	}
	m.d.members[member.GetName()] = proto.CloneOf(member)
	return nil
}

func (m members) Get(ctx context.Context, name string) (*accountsv1.Member, error) {
	defer m.db.Lock(ctx)()
	member, ok := m.d.members[name]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return proto.CloneOf(member), nil
}

func (m members) List(ctx context.Context, workspace string, q listing.Query) ([]*accountsv1.Member, error) {
	defer m.db.Lock(ctx)()
	return list(m.d.members, q, func(name string) bool {
		return storage.Parent(name, "members") == workspace
	}), nil
}

func (m members) Update(ctx context.Context, member *accountsv1.Member) error {
	defer m.db.Lock(ctx)()
	existing, ok := m.d.members[member.GetName()]
	if !ok {
		return storage.ErrNotFound
	}
	updated := proto.CloneOf(member)
	updated.User = existing.GetUser()
	updated.CreateTime = existing.GetCreateTime()
	m.d.members[member.GetName()] = updated
	return nil
}

func (m members) Delete(ctx context.Context, name string) error {
	defer m.db.Lock(ctx)()
	if _, ok := m.d.members[name]; !ok {
		return storage.ErrNotFound
	}
	delete(m.d.members, name)
	return nil
}

func (m members) CountOwners(ctx context.Context, workspace string) (int, error) {
	defer m.db.Lock(ctx)()
	n := 0
	for name, member := range m.d.members {
		if storage.Parent(name, "members") == workspace && member.GetRole() == accountsv1.Member_ROLE_OWNER {
			n++
		}
	}
	return n, nil
}

type apiKeys struct{ *Store }

func (k apiKeys) Create(ctx context.Context, key *accountsv1.ApiKey, secretHash string) error {
	defer k.db.Lock(ctx)()
	if _, ok := k.d.users[storage.Parent(key.GetName(), "apiKeys")]; !ok {
		return storage.ErrNotFound
	}
	if _, ok := k.d.keys[key.GetName()]; ok {
		return storage.ErrAlreadyExists
	}
	for _, hash := range k.d.keyHashes {
		if hash == secretHash {
			return storage.ErrAlreadyExists
		}
	}
	k.d.keys[key.GetName()] = proto.CloneOf(key)
	k.d.keyHashes[key.GetName()] = secretHash
	return nil
}

func (k apiKeys) Get(ctx context.Context, name string) (*accountsv1.ApiKey, error) {
	defer k.db.Lock(ctx)()
	key, ok := k.d.keys[name]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return proto.CloneOf(key), nil
}

func (k apiKeys) GetBySecretHash(ctx context.Context, secretHash string) (*accountsv1.ApiKey, error) {
	defer k.db.Lock(ctx)()
	for name, hash := range k.d.keyHashes {
		if hash == secretHash {
			return proto.CloneOf(k.d.keys[name]), nil
		}
	}
	return nil, storage.ErrNotFound
}

func (k apiKeys) List(ctx context.Context, user string, q listing.Query) ([]*accountsv1.ApiKey, error) {
	defer k.db.Lock(ctx)()
	return list(k.d.keys, q, func(name string) bool {
		return storage.Parent(name, "apiKeys") == user
	}), nil
}

func (k apiKeys) SetLastUseTime(ctx context.Context, name string, t time.Time) error {
	defer k.db.Lock(ctx)()
	key, ok := k.d.keys[name]
	if !ok {
		return storage.ErrNotFound
	}
	updated := proto.CloneOf(key)
	updated.LastUseTime = timestamppb.New(t)
	k.d.keys[name] = updated
	return nil
}

func (k apiKeys) Delete(ctx context.Context, name string) error {
	defer k.db.Lock(ctx)()
	if _, ok := k.d.keys[name]; !ok {
		return storage.ErrNotFound
	}
	delete(k.d.keys, name)
	delete(k.d.keyHashes, name)
	return nil
}

type passwords struct{ *Store }

func (p passwords) Set(ctx context.Context, user, hash string) error {
	defer p.db.Lock(ctx)()
	if _, ok := p.d.users[user]; !ok {
		return storage.ErrNotFound
	}
	p.d.passwords[user] = hash
	return nil
}

func (p passwords) Get(ctx context.Context, user string) (string, error) {
	defer p.db.Lock(ctx)()
	hash, ok := p.d.passwords[user]
	if !ok {
		return "", storage.ErrNotFound
	}
	return hash, nil
}

type passwordLink struct {
	expire     time.Time
	secretHash string
}

type passwordLinks struct{ *Store }

func (p passwordLinks) Set(ctx context.Context, link storage.PasswordLink, secretHash string) error {
	defer p.db.Lock(ctx)()
	// In SQLite's order: a used hash fails before a missing user.
	for user, l := range p.d.pwLinks {
		if user != link.User && l.secretHash == secretHash {
			return storage.ErrAlreadyExists
		}
	}
	if _, ok := p.d.users[link.User]; !ok {
		return storage.ErrNotFound
	}
	p.d.pwLinks[link.User] = passwordLink{expire: link.ExpireTime, secretHash: secretHash}
	return nil
}

func (p passwordLinks) GetBySecretHash(ctx context.Context, secretHash string) (storage.PasswordLink, error) {
	defer p.db.Lock(ctx)()
	for user, l := range p.d.pwLinks {
		if l.secretHash == secretHash {
			return storage.PasswordLink{User: user, ExpireTime: l.expire}, nil
		}
	}
	return storage.PasswordLink{}, storage.ErrNotFound
}

func (p passwordLinks) Delete(ctx context.Context, user string) error {
	defer p.db.Lock(ctx)()
	if _, ok := p.d.pwLinks[user]; !ok {
		return storage.ErrNotFound
	}
	delete(p.d.pwLinks, user)
	return nil
}

type sessions struct{ *Store }

func (s sessions) Create(ctx context.Context, session *accountsv1.Session, secretHash string) error {
	defer s.db.Lock(ctx)()
	if _, ok := s.d.users[storage.Parent(session.GetName(), "sessions")]; !ok {
		return storage.ErrNotFound
	}
	if _, ok := s.d.sessions[session.GetName()]; ok {
		return storage.ErrAlreadyExists
	}
	for _, hash := range s.d.sessHashes {
		if hash == secretHash {
			return storage.ErrAlreadyExists
		}
	}
	s.d.sessions[session.GetName()] = proto.CloneOf(session)
	s.d.sessHashes[session.GetName()] = secretHash
	return nil
}

func (s sessions) Get(ctx context.Context, name string) (*accountsv1.Session, error) {
	defer s.db.Lock(ctx)()
	session, ok := s.d.sessions[name]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return proto.CloneOf(session), nil
}

func (s sessions) GetBySecretHash(ctx context.Context, secretHash string) (*accountsv1.Session, error) {
	defer s.db.Lock(ctx)()
	for name, hash := range s.d.sessHashes {
		if hash == secretHash {
			return proto.CloneOf(s.d.sessions[name]), nil
		}
	}
	return nil, storage.ErrNotFound
}

func (s sessions) List(ctx context.Context, user string, q listing.Query) ([]*accountsv1.Session, error) {
	defer s.db.Lock(ctx)()
	return list(s.d.sessions, q, func(name string) bool {
		return storage.Parent(name, "sessions") == user
	}), nil
}

func (s sessions) Touch(ctx context.Context, name string, lastUse, expire time.Time) error {
	defer s.db.Lock(ctx)()
	session, ok := s.d.sessions[name]
	if !ok {
		return storage.ErrNotFound
	}
	updated := proto.CloneOf(session)
	updated.LastUseTime = timestamppb.New(lastUse)
	updated.ExpireTime = timestamppb.New(expire)
	s.d.sessions[name] = updated
	return nil
}

func (s sessions) Delete(ctx context.Context, name string) error {
	defer s.db.Lock(ctx)()
	if _, ok := s.d.sessions[name]; !ok {
		return storage.ErrNotFound
	}
	delete(s.d.sessions, name)
	delete(s.d.sessHashes, name)
	return nil
}

func (s sessions) DeleteExpired(ctx context.Context, t time.Time) (int, error) {
	defer s.db.Lock(ctx)()
	n := 0
	for name, session := range s.d.sessions {
		if !session.GetExpireTime().AsTime().After(t) {
			delete(s.d.sessions, name)
			delete(s.d.sessHashes, name)
			n++
		}
	}
	return n, nil
}

func (s sessions) DeleteForUser(ctx context.Context, user, except string) (int, error) {
	defer s.db.Lock(ctx)()
	n := 0
	for name := range s.d.sessions {
		if name != except && storage.Parent(name, "sessions") == user {
			delete(s.d.sessions, name)
			delete(s.d.sessHashes, name)
			n++
		}
	}
	return n, nil
}
