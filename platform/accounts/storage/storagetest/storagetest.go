// Package storagetest is the behavior every accounts storage.Store
// implementation must have. Each implementation runs it from its own tests:
//
//	func TestStore(t *testing.T) {
//		storagetest.Run(t, func(t *testing.T) storage.Store { return newStore(t) })
//	}
package storagetest

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/testing/protocmp"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/accounts/storage"
	"github.com/lstellway/foundations/platform/listing"
	"github.com/lstellway/foundations/platform/listing/listingtest"
)

// Run runs the suite. newStore must return an empty store.
func Run(t *testing.T, newStore func(t *testing.T) storage.Store) {
	tests := map[string]func(*testing.T, storage.Store){
		"Users":                testUsers,
		"UserEmailUnique":      testUserEmailUnique,
		"UserList":             testUserList,
		"CountActiveAdmins":    testCountActiveAdmins,
		"Workspaces":           testWorkspaces,
		"Members":              testMembers,
		"MemberList":           testMemberList,
		"MemberReferences":     testMemberReferences,
		"ListByMember":         testListByMember,
		"WorkspaceDelete":      testWorkspaceDelete,
		"APIKeys":              testAPIKeys,
		"APIKeyList":           testAPIKeyList,
		"APIKeyReferences":     testAPIKeyReferences,
		"APIKeySetLastUse":     testAPIKeySetLastUse,
		"Passwords":            testPasswords,
		"PasswordLinks":        testPasswordLinks,
		"Sessions":             testSessions,
		"SessionList":          testSessionList,
		"SessionTouch":         testSessionTouch,
		"SessionDeleteExpired": testSessionDeleteExpired,
		"SessionDeleteForUser": testSessionDeleteForUser,
		"NotFound":             testNotFound,
		"NoAliasing":           testNoAliasing,
		"AtomicCommit":         testAtomicCommit,
		"AtomicRollback":       testAtomicRollback,
		"AtomicRollbackPanic":  testAtomicRollbackPanic,
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) { test(t, newStore(t)) })
	}
}

var errBoom = errors.New("boom")

var epoch = time.Date(2026, 1, 2, 3, 4, 5, 123456789, time.UTC)

func ts(n int) *timestamppb.Timestamp {
	return timestamppb.New(epoch.Add(time.Duration(n) * time.Second))
}

func user(n int) *accountsv1.User {
	return &accountsv1.User{
		Name:        fmt.Sprintf("users/%03d", n),
		DisplayName: fmt.Sprintf("User %d", n),
		Email:       fmt.Sprintf("user%d@example.com", n),
		State:       accountsv1.User_STATE_ACTIVE,
		CreateTime:  ts(n),
		UpdateTime:  ts(n),
		Etag:        fmt.Sprintf("etag-%d", n),
	}
}

func workspace(n int) *accountsv1.Workspace {
	return &accountsv1.Workspace{
		Name:        fmt.Sprintf("workspaces/%03d", n),
		DisplayName: fmt.Sprintf("Workspace %d", n),
		CreateTime:  ts(n),
		UpdateTime:  ts(n),
		Etag:        fmt.Sprintf("etag-%d", n),
	}
}

// member returns user(u)'s membership in workspace(w).
func member(w, u int, role accountsv1.Member_Role) *accountsv1.Member {
	return &accountsv1.Member{
		Name:       fmt.Sprintf("%s/members/%03d", workspace(w).GetName(), u),
		User:       user(u).GetName(),
		Role:       role,
		CreateTime: ts(u),
		UpdateTime: ts(u),
		Etag:       fmt.Sprintf("etag-%d-%d", w, u),
	}
}

// apiKey returns key k of user(u).
func apiKey(u, k int) *accountsv1.ApiKey {
	return &accountsv1.ApiKey{
		Name:        fmt.Sprintf("%s/apiKeys/%03d", user(u).GetName(), k),
		DisplayName: fmt.Sprintf("Key %d", k),
		ReadOnly:    k%2 == 0,
		ExpireTime:  ts(1000 + k),
		CreateTime:  ts(k),
		Etag:        fmt.Sprintf("etag-%d-%d", u, k),
	}
}

func hash(u, k int) string { return fmt.Sprintf("hash-%d-%d", u, k) }

// session returns session n of user(u).
func session(u, n int) *accountsv1.Session {
	return &accountsv1.Session{
		Name:        fmt.Sprintf("%s/sessions/%03d", user(u).GetName(), n),
		UserAgent:   fmt.Sprintf("Browser %d", n),
		CreateTime:  ts(n),
		LastUseTime: ts(100 + n),
		ExpireTime:  ts(1000 + n),
		Etag:        fmt.Sprintf("etag-%d-%d", u, n),
	}
}

func sessionHash(u, n int) string { return fmt.Sprintf("session-hash-%d-%d", u, n) }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func get[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func assertEqual(t *testing.T, got, want any) {
	t.Helper()
	if diff := cmp.Diff(want, got, protocmp.Transform()); diff != "" {
		t.Errorf("mismatch (-want +got):\n%s", diff)
	}
}

func assertErr(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("error = %v, want %v", err, want)
	}
}

func names[M interface{ GetName() string }](ms []M) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.GetName()
	}
	return out
}

// setup creates users 1-3 and workspaces 1-2.
func setup(t *testing.T, s storage.Store) {
	t.Helper()
	ctx := t.Context()
	for n := 1; n <= 3; n++ {
		must(t, s.Users().Create(ctx, user(n)))
	}
	for n := 1; n <= 2; n++ {
		must(t, s.Workspaces().Create(ctx, workspace(n)))
	}
}

func testUsers(t *testing.T, s storage.Store) {
	ctx := t.Context()
	u := user(1)
	u.Admin = true
	must(t, s.Users().Create(ctx, u))
	assertErr(t, s.Users().Create(ctx, u), storage.ErrAlreadyExists)
	assertEqual(t, get[*accountsv1.User](t)(s.Users().Get(ctx, u.Name)), u)

	changed := proto.CloneOf(u)
	changed.DisplayName = "Renamed"
	changed.Email = "new@example.com"
	changed.Admin = false
	changed.State = accountsv1.User_STATE_DISABLED
	changed.UpdateTime = ts(100)
	changed.Etag = "etag-new"
	changed.CreateTime = ts(-100) // must be ignored
	must(t, s.Users().Update(ctx, changed))
	want := proto.CloneOf(changed)
	want.CreateTime = u.CreateTime
	assertEqual(t, get[*accountsv1.User](t)(s.Users().Get(ctx, u.Name)), want)
}

func testUserEmailUnique(t *testing.T, s storage.Store) {
	ctx := t.Context()
	must(t, s.Users().Create(ctx, user(1)))
	must(t, s.Users().Create(ctx, user(2)))

	sameEmail := user(3)
	sameEmail.Email = user(1).Email
	assertErr(t, s.Users().Create(ctx, sameEmail), storage.ErrAlreadyExists)

	taken := user(2)
	taken.Email = user(1).Email
	assertErr(t, s.Users().Update(ctx, taken), storage.ErrAlreadyExists)
	must(t, s.Users().Update(ctx, user(1))) // Keeping its own email is fine.
}

func testUserList(t *testing.T, s storage.Store) {
	ctx := t.Context()
	var users []*accountsv1.User
	for n := range 8 {
		u := user(n + 1)
		u.DisplayName = []string{"Ana", "Bo", "ana", ""}[n%4]
		u.Admin = n%3 == 0
		u.State = []accountsv1.User_State{accountsv1.User_STATE_ACTIVE, accountsv1.User_STATE_DISABLED}[n%2]
		u.CreateTime = ts(n / 2)
		u.UpdateTime = ts(n % 3)
		users = append(users, u)
	}
	for _, i := range []int{3, 0, 5, 7, 1, 6, 2, 4} {
		must(t, s.Users().Create(ctx, users[i]))
	}
	listingtest.Check(t, storage.UserSchema, users, func(q listing.Query) ([]*accountsv1.User, error) {
		return s.Users().List(ctx, q)
	})
}

func testCountActiveAdmins(t *testing.T, s storage.Store) {
	ctx := t.Context()
	for n, tweak := range []func(*accountsv1.User){
		func(u *accountsv1.User) { u.Admin = true },
		func(u *accountsv1.User) { u.Admin = true },
		func(u *accountsv1.User) { u.Admin, u.State = true, accountsv1.User_STATE_DISABLED },
		func(u *accountsv1.User) {},
	} {
		u := user(n + 1)
		tweak(u)
		must(t, s.Users().Create(ctx, u))
	}
	if n := get[int](t)(s.Users().CountActiveAdmins(ctx)); n != 2 {
		t.Errorf("CountActiveAdmins = %d, want 2", n)
	}
}

func testWorkspaces(t *testing.T, s storage.Store) {
	ctx := t.Context()
	w := workspace(1)
	must(t, s.Workspaces().Create(ctx, w))
	assertErr(t, s.Workspaces().Create(ctx, w), storage.ErrAlreadyExists)
	assertEqual(t, get[*accountsv1.Workspace](t)(s.Workspaces().Get(ctx, w.Name)), w)

	changed := proto.CloneOf(w)
	changed.DisplayName = "Renamed"
	changed.UpdateTime = ts(100)
	changed.Etag = "etag-new"
	changed.CreateTime = ts(-100) // must be ignored
	must(t, s.Workspaces().Update(ctx, changed))
	want := proto.CloneOf(changed)
	want.CreateTime = w.CreateTime
	assertEqual(t, get[*accountsv1.Workspace](t)(s.Workspaces().Get(ctx, w.Name)), want)
}

func testMembers(t *testing.T, s storage.Store) {
	ctx := t.Context()
	setup(t, s)
	owner := member(1, 1, accountsv1.Member_ROLE_OWNER)
	for _, m := range []*accountsv1.Member{
		member(1, 3, accountsv1.Member_ROLE_VIEWER),
		owner,
		member(1, 2, accountsv1.Member_ROLE_OWNER),
		member(2, 1, accountsv1.Member_ROLE_EDITOR),
	} {
		must(t, s.Members().Create(ctx, m))
	}
	assertErr(t, s.Members().Create(ctx, owner), storage.ErrAlreadyExists)
	assertEqual(t, get[*accountsv1.Member](t)(s.Members().Get(ctx, owner.Name)), owner)

	w1 := workspace(1).GetName()
	if n := get[int](t)(s.Members().CountOwners(ctx, w1)); n != 2 {
		t.Errorf("CountOwners = %d, want 2", n)
	}

	changed := proto.CloneOf(owner)
	changed.Role = accountsv1.Member_ROLE_VIEWER
	changed.UpdateTime = ts(100)
	changed.Etag = "etag-new"
	changed.User = "users/other"  // must be ignored
	changed.CreateTime = ts(-100) // must be ignored
	must(t, s.Members().Update(ctx, changed))
	want := proto.CloneOf(changed)
	want.User, want.CreateTime = owner.User, owner.CreateTime
	assertEqual(t, get[*accountsv1.Member](t)(s.Members().Get(ctx, owner.Name)), want)

	must(t, s.Members().Delete(ctx, owner.Name))
	_, err := s.Members().Get(ctx, owner.Name)
	assertErr(t, err, storage.ErrNotFound)
	if n := get[int](t)(s.Members().CountOwners(ctx, w1)); n != 1 {
		t.Errorf("CountOwners after delete = %d, want 1", n)
	}
}

func testMemberList(t *testing.T, s storage.Store) {
	ctx := t.Context()
	must(t, s.Workspaces().Create(ctx, workspace(1)))
	must(t, s.Workspaces().Create(ctx, workspace(2)))
	var members []*accountsv1.Member
	for n := range 8 {
		must(t, s.Users().Create(ctx, user(n+1)))
		m := member(1, n+1, accountsv1.Member_Role(n%3+1))
		m.CreateTime = ts(n / 2)
		m.UpdateTime = ts(n % 3)
		members = append(members, m)
	}
	for _, i := range []int{3, 0, 5, 7, 1, 6, 2, 4} {
		must(t, s.Members().Create(ctx, members[i]))
	}
	must(t, s.Members().Create(ctx, member(2, 1, accountsv1.Member_ROLE_OWNER))) // Never listed.
	listingtest.Check(t, storage.MemberSchema, members, func(q listing.Query) ([]*accountsv1.Member, error) {
		return s.Members().List(ctx, workspace(1).GetName(), q)
	})
}

func testMemberReferences(t *testing.T, s storage.Store) {
	ctx := t.Context()
	setup(t, s)
	assertErr(t, s.Members().Create(ctx, member(9, 1, accountsv1.Member_ROLE_OWNER)), storage.ErrNotFound)
	assertErr(t, s.Members().Create(ctx, member(1, 9, accountsv1.Member_ROLE_OWNER)), storage.ErrNotFound)
}

func testListByMember(t *testing.T, s storage.Store) {
	ctx := t.Context()
	setup(t, s)
	must(t, s.Workspaces().Create(ctx, workspace(3)))
	must(t, s.Members().Create(ctx, member(3, 1, accountsv1.Member_ROLE_VIEWER)))
	must(t, s.Members().Create(ctx, member(1, 1, accountsv1.Member_ROLE_OWNER)))
	must(t, s.Members().Create(ctx, member(2, 2, accountsv1.Member_ROLE_OWNER)))

	for u, want := range map[int][]string{
		1: {"workspaces/001", "workspaces/003"},
		2: {"workspaces/002"},
		3: {},
	} {
		got, err := s.Workspaces().ListByMember(ctx, user(u).GetName(), listing.Query{Order: byName(storage.WorkspaceSchema), Limit: 10})
		must(t, err)
		assertEqual(t, names(got), want)
	}

	// Filters and orders apply within the user's workspaces.
	var mine []*accountsv1.Workspace
	for n := range 8 {
		w := workspace(10 + n)
		w.DisplayName = []string{"Home", "Work", "home", ""}[n%4]
		w.CreateTime = ts(n / 2)
		w.UpdateTime = ts(n % 3)
		must(t, s.Workspaces().Create(ctx, w))
		must(t, s.Members().Create(ctx, member(10+n, 3, accountsv1.Member_ROLE_VIEWER)))
		mine = append(mine, w)
	}
	listingtest.Check(t, storage.WorkspaceSchema, mine, func(q listing.Query) ([]*accountsv1.Workspace, error) {
		return s.Workspaces().ListByMember(ctx, user(3).GetName(), q)
	})
}

// byName is the order every schema allows.
func byName(s *listing.Schema) []listing.Key { return s.MustParseOrderBy("name") }

func testWorkspaceDelete(t *testing.T, s storage.Store) {
	ctx := t.Context()
	setup(t, s)
	gone := member(1, 1, accountsv1.Member_ROLE_OWNER)
	kept := member(2, 1, accountsv1.Member_ROLE_OWNER)
	must(t, s.Members().Create(ctx, gone))
	must(t, s.Members().Create(ctx, kept))

	must(t, s.Workspaces().Delete(ctx, workspace(1).GetName()))
	_, err := s.Workspaces().Get(ctx, workspace(1).GetName())
	assertErr(t, err, storage.ErrNotFound)
	_, err = s.Members().Get(ctx, gone.Name)
	assertErr(t, err, storage.ErrNotFound)
	get[*accountsv1.Member](t)(s.Members().Get(ctx, kept.Name))

	// A new workspace with the old name starts without members.
	must(t, s.Workspaces().Create(ctx, workspace(1)))
	assertEqual(t, get[[]*accountsv1.Member](t)(s.Members().List(ctx, workspace(1).GetName(),
		listing.Query{Order: byName(storage.MemberSchema), Limit: 10})), []*accountsv1.Member{})
}

func testAPIKeys(t *testing.T, s storage.Store) {
	ctx := t.Context()
	setup(t, s)
	k := apiKey(1, 1)
	must(t, s.APIKeys().Create(ctx, k, hash(1, 1)))
	assertErr(t, s.APIKeys().Create(ctx, k, hash(1, 9)), storage.ErrAlreadyExists)
	assertErr(t, s.APIKeys().Create(ctx, apiKey(1, 2), hash(1, 1)), storage.ErrAlreadyExists)
	assertEqual(t, get[*accountsv1.ApiKey](t)(s.APIKeys().Get(ctx, k.Name)), k)
	assertEqual(t, get[*accountsv1.ApiKey](t)(s.APIKeys().GetBySecretHash(ctx, hash(1, 1))), k)

	// Unset optional times round-trip as unset.
	bare := apiKey(1, 2)
	bare.ExpireTime = nil
	must(t, s.APIKeys().Create(ctx, bare, hash(1, 2)))
	assertEqual(t, get[*accountsv1.ApiKey](t)(s.APIKeys().Get(ctx, bare.Name)), bare)

	must(t, s.APIKeys().Delete(ctx, k.Name))
	_, err := s.APIKeys().GetBySecretHash(ctx, hash(1, 1))
	assertErr(t, err, storage.ErrNotFound)
}

func testAPIKeyList(t *testing.T, s storage.Store) {
	ctx := t.Context()
	setup(t, s)
	var keys []*accountsv1.ApiKey
	for n := range 8 {
		k := apiKey(1, n+1)
		k.DisplayName = []string{"Laptop", "CI", "laptop", ""}[n%4]
		k.ReadOnly = n%3 == 0
		k.CreateTime = ts(n / 2)
		if n%2 == 0 {
			k.ExpireTime = nil
		}
		keys = append(keys, k)
	}
	for _, i := range []int{3, 0, 5, 7, 1, 6, 2, 4} {
		must(t, s.APIKeys().Create(ctx, keys[i], hash(1, i+1)))
	}
	must(t, s.APIKeys().Create(ctx, apiKey(2, 1), hash(2, 1))) // Never listed.
	listingtest.Check(t, storage.APIKeySchema, keys, func(q listing.Query) ([]*accountsv1.ApiKey, error) {
		return s.APIKeys().List(ctx, user(1).GetName(), q)
	})
}

func testAPIKeyReferences(t *testing.T, s storage.Store) {
	setup(t, s)
	assertErr(t, s.APIKeys().Create(t.Context(), apiKey(9, 1), hash(9, 1)), storage.ErrNotFound)
}

func testAPIKeySetLastUse(t *testing.T, s storage.Store) {
	ctx := t.Context()
	setup(t, s)
	k := apiKey(1, 1)
	must(t, s.APIKeys().Create(ctx, k, hash(1, 1)))
	used := epoch.Add(time.Hour)
	must(t, s.APIKeys().SetLastUseTime(ctx, k.Name, used))
	want := proto.CloneOf(k)
	want.LastUseTime = timestamppb.New(used)
	assertEqual(t, get[*accountsv1.ApiKey](t)(s.APIKeys().Get(ctx, k.Name)), want)
}

func testPasswords(t *testing.T, s storage.Store) {
	ctx := t.Context()
	setup(t, s)
	u := user(1).GetName()
	_, err := s.Passwords().Get(ctx, u)
	assertErr(t, err, storage.ErrNotFound)
	must(t, s.Passwords().Set(ctx, u, "first"))
	must(t, s.Passwords().Set(ctx, u, "second"))
	assertEqual(t, get[string](t)(s.Passwords().Get(ctx, u)), "second")
	_, err = s.Passwords().Get(ctx, user(2).GetName())
	assertErr(t, err, storage.ErrNotFound)
	assertErr(t, s.Passwords().Set(ctx, user(9).GetName(), "x"), storage.ErrNotFound)
}

func testPasswordLinks(t *testing.T, s storage.Store) {
	ctx := t.Context()
	setup(t, s)
	links := s.PasswordLinks()
	first := storage.PasswordLink{User: user(1).GetName(), ExpireTime: epoch.Add(time.Hour)}
	must(t, links.Set(ctx, first, "hash 1"))
	assertEqual(t, get[storage.PasswordLink](t)(links.GetBySecretHash(ctx, "hash 1")), first)

	// A new link replaces the old one.
	second := storage.PasswordLink{User: user(1).GetName(), ExpireTime: epoch.Add(2 * time.Hour)}
	must(t, links.Set(ctx, second, "hash 2"))
	_, err := links.GetBySecretHash(ctx, "hash 1")
	assertErr(t, err, storage.ErrNotFound)
	assertEqual(t, get[storage.PasswordLink](t)(links.GetBySecretHash(ctx, "hash 2")), second)

	other := storage.PasswordLink{User: user(2).GetName(), ExpireTime: epoch}
	assertErr(t, links.Set(ctx, other, "hash 2"), storage.ErrAlreadyExists)
	assertErr(t, links.Set(ctx, storage.PasswordLink{User: user(9).GetName(), ExpireTime: epoch}, "hash 9"), storage.ErrNotFound)
	// Both at once: the used hash is reported.
	assertErr(t, links.Set(ctx, storage.PasswordLink{User: user(9).GetName(), ExpireTime: epoch}, "hash 2"), storage.ErrAlreadyExists)
	must(t, links.Set(ctx, other, "hash 3"))

	must(t, links.Delete(ctx, user(1).GetName()))
	_, err = links.GetBySecretHash(ctx, "hash 2")
	assertErr(t, err, storage.ErrNotFound)
	assertErr(t, links.Delete(ctx, user(1).GetName()), storage.ErrNotFound)
	assertEqual(t, get[storage.PasswordLink](t)(links.GetBySecretHash(ctx, "hash 3")), other) // Others' stay.
}

func testSessions(t *testing.T, s storage.Store) {
	ctx := t.Context()
	setup(t, s)
	sess := session(1, 1)
	must(t, s.Sessions().Create(ctx, sess, sessionHash(1, 1)))
	assertErr(t, s.Sessions().Create(ctx, sess, sessionHash(1, 9)), storage.ErrAlreadyExists)
	assertErr(t, s.Sessions().Create(ctx, session(1, 2), sessionHash(1, 1)), storage.ErrAlreadyExists)
	assertErr(t, s.Sessions().Create(ctx, session(9, 1), sessionHash(9, 1)), storage.ErrNotFound)
	assertEqual(t, get[*accountsv1.Session](t)(s.Sessions().Get(ctx, sess.Name)), sess)
	assertEqual(t, get[*accountsv1.Session](t)(s.Sessions().GetBySecretHash(ctx, sessionHash(1, 1))), sess)

	must(t, s.Sessions().Delete(ctx, sess.Name))
	_, err := s.Sessions().GetBySecretHash(ctx, sessionHash(1, 1))
	assertErr(t, err, storage.ErrNotFound)
}

func testSessionList(t *testing.T, s storage.Store) {
	ctx := t.Context()
	setup(t, s)
	var sessions []*accountsv1.Session
	for n := range 8 {
		sess := session(1, n+1)
		sess.UserAgent = []string{"Firefox", "Safari", "firefox", ""}[n%4]
		sess.CreateTime = ts(n / 2)
		sess.LastUseTime = ts(10 - n/3)
		sess.ExpireTime = ts(100 + n%3)
		sessions = append(sessions, sess)
	}
	for _, i := range []int{3, 0, 5, 7, 1, 6, 2, 4} {
		must(t, s.Sessions().Create(ctx, sessions[i], sessionHash(1, i+1)))
	}
	must(t, s.Sessions().Create(ctx, session(2, 1), sessionHash(2, 1))) // Never listed.
	listingtest.Check(t, storage.SessionSchema, sessions, func(q listing.Query) ([]*accountsv1.Session, error) {
		return s.Sessions().List(ctx, user(1).GetName(), q)
	})
}

func testSessionTouch(t *testing.T, s storage.Store) {
	ctx := t.Context()
	setup(t, s)
	sess := session(1, 1)
	must(t, s.Sessions().Create(ctx, sess, sessionHash(1, 1)))
	used, expire := epoch.Add(time.Hour), epoch.Add(30*24*time.Hour)
	must(t, s.Sessions().Touch(ctx, sess.Name, used, expire))
	want := proto.CloneOf(sess)
	want.LastUseTime, want.ExpireTime = timestamppb.New(used), timestamppb.New(expire)
	assertEqual(t, get[*accountsv1.Session](t)(s.Sessions().Get(ctx, sess.Name)), want)
}

func testSessionDeleteExpired(t *testing.T, s storage.Store) {
	ctx := t.Context()
	setup(t, s)
	for n := 1; n <= 3; n++ {
		must(t, s.Sessions().Create(ctx, session(1, n), sessionHash(1, n)))
	}
	// Sessions 1 and 2 expire at or before this time; session 3 after it.
	n, err := s.Sessions().DeleteExpired(ctx, session(1, 2).GetExpireTime().AsTime())
	must(t, err)
	assertEqual(t, n, 2)
	got := get[[]*accountsv1.Session](t)(s.Sessions().List(ctx, user(1).GetName(),
		listing.Query{Order: byName(storage.SessionSchema), Limit: 10}))
	assertEqual(t, names(got), []string{session(1, 3).GetName()})
	_, err = s.Sessions().GetBySecretHash(ctx, sessionHash(1, 1))
	assertErr(t, err, storage.ErrNotFound)
}

func testSessionDeleteForUser(t *testing.T, s storage.Store) {
	ctx := t.Context()
	setup(t, s)
	for n := 1; n <= 3; n++ {
		must(t, s.Sessions().Create(ctx, session(1, n), sessionHash(1, n)))
	}
	must(t, s.Sessions().Create(ctx, session(2, 1), sessionHash(2, 1)))
	all := listing.Query{Order: byName(storage.SessionSchema), Limit: 10}

	n, err := s.Sessions().DeleteForUser(ctx, user(1).GetName(), session(1, 2).GetName())
	must(t, err)
	assertEqual(t, n, 2)
	got := get[[]*accountsv1.Session](t)(s.Sessions().List(ctx, user(1).GetName(), all))
	assertEqual(t, names(got), []string{session(1, 2).GetName()})
	_, err = s.Sessions().GetBySecretHash(ctx, sessionHash(1, 1))
	assertErr(t, err, storage.ErrNotFound)

	n, err = s.Sessions().DeleteForUser(ctx, user(1).GetName(), "")
	must(t, err)
	assertEqual(t, n, 1)
	got = get[[]*accountsv1.Session](t)(s.Sessions().List(ctx, user(2).GetName(), all))
	assertEqual(t, names(got), []string{session(2, 1).GetName()}) // Other users' stay.
}

func testNotFound(t *testing.T, s storage.Store) {
	ctx := t.Context()
	setup(t, s)
	for desc, err := range map[string]error{
		"get user":             second(s.Users().Get(ctx, "users/missing")),
		"update user":          s.Users().Update(ctx, user(9)),
		"get workspace":        second(s.Workspaces().Get(ctx, "workspaces/missing")),
		"update workspace":     s.Workspaces().Update(ctx, workspace(9)),
		"delete workspace":     s.Workspaces().Delete(ctx, "workspaces/missing"),
		"get member":           second(s.Members().Get(ctx, member(1, 1, 0).GetName())),
		"update member":        s.Members().Update(ctx, member(1, 1, accountsv1.Member_ROLE_OWNER)),
		"delete member":        s.Members().Delete(ctx, member(1, 1, 0).GetName()),
		"get key":              second(s.APIKeys().Get(ctx, apiKey(1, 1).GetName())),
		"get key by hash":      second(s.APIKeys().GetBySecretHash(ctx, hash(1, 1))),
		"set key last use":     s.APIKeys().SetLastUseTime(ctx, apiKey(1, 1).GetName(), epoch),
		"delete key":           s.APIKeys().Delete(ctx, apiKey(1, 1).GetName()),
		"get password":         second(s.Passwords().Get(ctx, user(1).GetName())),
		"get password link":    second(s.PasswordLinks().GetBySecretHash(ctx, "hash")),
		"delete password link": s.PasswordLinks().Delete(ctx, user(1).GetName()),
		"get session":          second(s.Sessions().Get(ctx, session(1, 1).GetName())),
		"get session by hash":  second(s.Sessions().GetBySecretHash(ctx, sessionHash(1, 1))),
		"touch session":        s.Sessions().Touch(ctx, session(1, 1).GetName(), epoch, epoch),
		"delete session":       s.Sessions().Delete(ctx, session(1, 1).GetName()),
	} {
		if !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("%s: error = %v, want ErrNotFound", desc, err)
		}
	}
}

func second[T any](_ T, err error) error { return err }

func testNoAliasing(t *testing.T, s storage.Store) {
	ctx := t.Context()
	u := user(1)
	must(t, s.Users().Create(ctx, u))
	u.DisplayName = "changed after create"
	got := get[*accountsv1.User](t)(s.Users().Get(ctx, user(1).GetName()))
	got.DisplayName = "changed after get"
	listed := get[[]*accountsv1.User](t)(s.Users().List(ctx, listing.Query{Order: byName(storage.UserSchema), Limit: 1}))
	listed[0].DisplayName = "changed after list"
	assertEqual(t, get[*accountsv1.User](t)(s.Users().Get(ctx, user(1).GetName())), user(1))

	k := apiKey(1, 1)
	must(t, s.APIKeys().Create(ctx, k, hash(1, 1)))
	k.ExpireTime.Seconds++
	gotKey := get[*accountsv1.ApiKey](t)(s.APIKeys().Get(ctx, apiKey(1, 1).GetName()))
	gotKey.ExpireTime.Seconds++
	assertEqual(t, get[*accountsv1.ApiKey](t)(s.APIKeys().Get(ctx, apiKey(1, 1).GetName())), apiKey(1, 1))

	sess := session(1, 1)
	must(t, s.Sessions().Create(ctx, sess, sessionHash(1, 1)))
	sess.ExpireTime.Seconds++
	gotSession := get[*accountsv1.Session](t)(s.Sessions().GetBySecretHash(ctx, sessionHash(1, 1)))
	gotSession.ExpireTime.Seconds++
	assertEqual(t, get[*accountsv1.Session](t)(s.Sessions().Get(ctx, session(1, 1).GetName())), session(1, 1))
}

func testAtomicCommit(t *testing.T, s storage.Store) {
	err := s.Atomic(t.Context(), func(ctx context.Context) error {
		must(t, s.Users().Create(ctx, user(1)))
		// Reads inside the unit of work see its own writes.
		get[*accountsv1.User](t)(s.Users().Get(ctx, user(1).GetName()))
		// Nested Atomic joins the same unit of work.
		return s.Atomic(ctx, func(ctx context.Context) error {
			return s.Workspaces().Create(ctx, workspace(1))
		})
	})
	must(t, err)
	get[*accountsv1.User](t)(s.Users().Get(t.Context(), user(1).GetName()))
	get[*accountsv1.Workspace](t)(s.Workspaces().Get(t.Context(), workspace(1).GetName()))
}

func testAtomicRollback(t *testing.T, s storage.Store) {
	setup(t, s)
	must(t, s.Members().Create(t.Context(), member(1, 1, accountsv1.Member_ROLE_OWNER)))
	must(t, s.PasswordLinks().Set(t.Context(), keptLink, "kept hash"))
	must(t, s.PasswordLinks().Set(t.Context(), deletedLink, "deleted hash"))

	err := s.Atomic(t.Context(), func(ctx context.Context) error {
		must(t, s.Users().Create(ctx, user(4)))
		changed := user(1)
		changed.DisplayName = "changed"
		must(t, s.Users().Update(ctx, changed))
		must(t, s.Workspaces().Delete(ctx, workspace(1).GetName()))
		must(t, s.APIKeys().Create(ctx, apiKey(1, 1), hash(1, 1)))
		must(t, s.Passwords().Set(ctx, user(1).GetName(), "hash"))
		must(t, s.PasswordLinks().Set(ctx, storage.PasswordLink{User: user(1).GetName(), ExpireTime: epoch}, "hash"))
		must(t, s.PasswordLinks().Set(ctx, storage.PasswordLink{User: keptLink.User, ExpireTime: epoch}, "replacing hash"))
		must(t, s.PasswordLinks().Delete(ctx, deletedLink.User))
		must(t, s.Sessions().Create(ctx, session(1, 1), sessionHash(1, 1)))
		return errBoom
	})
	assertErr(t, err, errBoom)
	checkRolledBack(t, s)
}

func testAtomicRollbackPanic(t *testing.T, s storage.Store) {
	setup(t, s)
	must(t, s.Members().Create(t.Context(), member(1, 1, accountsv1.Member_ROLE_OWNER)))

	func() {
		defer func() {
			if recover() == nil {
				t.Error("Atomic did not pass on the panic")
			}
		}()
		_ = s.Atomic(t.Context(), func(ctx context.Context) error {
			must(t, s.Users().Create(ctx, user(4)))
			must(t, s.Workspaces().Delete(ctx, workspace(1).GetName()))
			panic(errBoom)
		})
	}()
	_, err := s.Users().Get(t.Context(), user(4).GetName())
	assertErr(t, err, storage.ErrNotFound)
	get[*accountsv1.Member](t)(s.Members().Get(t.Context(), member(1, 1, 0).GetName()))
}

// keptLink and deletedLink are password links that testAtomicRollback's
// unit of work replaces and deletes.
var (
	keptLink    = storage.PasswordLink{User: user(2).GetName(), ExpireTime: epoch.Add(time.Hour)}
	deletedLink = storage.PasswordLink{User: user(3).GetName(), ExpireTime: epoch.Add(time.Hour)}
)

// checkRolledBack checks the data testAtomicRollback's unit of work changed.
func checkRolledBack(t *testing.T, s storage.Store) {
	t.Helper()
	ctx := t.Context()
	_, err := s.Users().Get(ctx, user(4).GetName())
	assertErr(t, err, storage.ErrNotFound)
	assertEqual(t, get[*accountsv1.User](t)(s.Users().Get(ctx, user(1).GetName())), user(1))
	get[*accountsv1.Workspace](t)(s.Workspaces().Get(ctx, workspace(1).GetName()))
	get[*accountsv1.Member](t)(s.Members().Get(ctx, member(1, 1, 0).GetName()))
	_, err = s.APIKeys().Get(ctx, apiKey(1, 1).GetName())
	assertErr(t, err, storage.ErrNotFound)
	_, err = s.Passwords().Get(ctx, user(1).GetName())
	assertErr(t, err, storage.ErrNotFound)
	_, err = s.PasswordLinks().GetBySecretHash(ctx, "hash")
	assertErr(t, err, storage.ErrNotFound)
	_, err = s.PasswordLinks().GetBySecretHash(ctx, "replacing hash")
	assertErr(t, err, storage.ErrNotFound)
	assertEqual(t, get[storage.PasswordLink](t)(s.PasswordLinks().GetBySecretHash(ctx, "kept hash")), keptLink)
	assertEqual(t, get[storage.PasswordLink](t)(s.PasswordLinks().GetBySecretHash(ctx, "deleted hash")), deletedLink)
	_, err = s.Sessions().Get(ctx, session(1, 1).GetName())
	assertErr(t, err, storage.ErrNotFound)
}
