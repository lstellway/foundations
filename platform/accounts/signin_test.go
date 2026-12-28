package accounts

import (
	"context"
	"strings"
	"testing"
	"time"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/auth"
	"github.com/lstellway/foundations/platform/errs"
)

const goodPassword = "correct horse battery"

var browser = Client{Address: "192.0.2.1", UserAgent: "Test browser"}

// withPassword creates a user and gives them goodPassword.
func (f *fixture) withPassword(email string, admin bool) *accountsv1.User {
	f.t.Helper()
	u := f.createUser(email, admin)
	if err := f.s.SetPassword(f.system(), u.GetName(), goodPassword); err != nil {
		f.t.Fatal(err)
	}
	return u
}

// signedIn returns the context of a request that carries session secret.
func (f *fixture) signedIn(secret string) (context.Context, error) {
	caller, err := f.s.AuthenticateSession(f.t.Context(), secret)
	if err != nil {
		return nil, err
	}
	return auth.NewContext(f.t.Context(), caller), nil
}

func TestPasswordHash(t *testing.T) {
	ctx := t.Context()
	h := newHasher(testArgon)
	hash, err := h.hash(ctx, goodPassword)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=64,t=1,p=1$") {
		t.Errorf("hash = %q, want PHC format with its settings", hash)
	}
	if again, _ := h.hash(ctx, goodPassword); again == hash {
		t.Error("two hashes of one password are equal: no salt")
	}
	for _, tt := range []struct {
		h         *hasher
		password  string
		ok, stale bool
	}{
		{h, goodPassword, true, false},
		{h, "wrong", false, false},
		{newHasher(argonParams{time: 2, memory: 64, threads: 1}), goodPassword, true, true},
	} {
		ok, stale, err := tt.h.verify(ctx, hash, tt.password)
		if err != nil || ok != tt.ok || stale != tt.stale {
			t.Errorf("verify(%q) with %+v = %v, %v, %v; want %v, %v", tt.password, tt.h.params, ok, stale, err, tt.ok, tt.stale)
		}
	}
	for _, bad := range []string{"plain", "$argon2i$v=19$m=64,t=1,p=1$c2FsdA$a2V5", "$argon2id$v=16$m=64,t=1,p=1$c2FsdA$a2V5", "$argon2id$v=19$m=x$c2FsdA$a2V5"} {
		if _, _, err := h.verify(ctx, bad, goodPassword); err == nil {
			t.Errorf("verify(%q) succeeded", bad)
		}
	}
}

// TestDefaultArgon checks that production settings hash and verify.
func TestDefaultArgon(t *testing.T) {
	h := newHasher(defaultArgon)
	hash, err := h.hash(t.Context(), goodPassword)
	if err != nil {
		t.Fatal(err)
	}
	if ok, stale, err := h.verify(t.Context(), hash, goodPassword); !ok || stale || err != nil {
		t.Errorf("verify = %v, %v, %v; want true, false, nil", ok, stale, err)
	}
}

func TestSignIn(t *testing.T) {
	f := newFixture(t)
	ana := f.withPassword("ana@example.com", false)

	secret, err := f.s.SignIn(t.Context(), " Ana@Example.com ", goodPassword, browser)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := f.signedIn(secret)
	if err != nil {
		t.Fatal(err)
	}
	me := must[*accountsv1.GetUserResponse](t)(f.s.GetUser(ctx, &accountsv1.GetUserRequest{Name: "users/me"}))
	if me.GetUser().GetName() != ana.GetName() {
		t.Errorf("signed in as %q, want %q", me.GetUser().GetName(), ana.GetName())
	}

	// Every new sign-in is a new session, so one planted beforehand gives
	// whoever planted it nothing of the victim's.
	other, err := f.s.SignIn(t.Context(), "ana@example.com", goodPassword, browser)
	if err != nil || other == secret {
		t.Errorf("second sign-in = %q, %v; want a new session", other, err)
	}

	// A wrong email and a wrong password fail the same way, after the
	// same work: one password hash each.
	f.createUser("nopassword@example.com", false)
	f.s.hasher.verify(t.Context(), "", "") // Make the stand-in hash now, not during the first attempt.
	for _, attempt := range []struct{ email, password string }{
		{"ana@example.com", "wrong password"},
		{"nobody@example.com", goodPassword},
		{"nopassword@example.com", goodPassword},
	} {
		before := f.s.hasher.runs.Load()
		_, err := f.s.SignIn(t.Context(), attempt.email, attempt.password, browser)
		if err != errWrongPassword {
			t.Errorf("sign in as %s: %v, want %v", attempt.email, err, errWrongPassword)
		}
		if n := f.s.hasher.runs.Load() - before; n != 1 {
			t.Errorf("sign in as %s computed %d hashes, want 1", attempt.email, n)
		}
	}

	// Disabled users learn they are disabled only with the right password.
	must[*accountsv1.DisableUserResponse](t)(f.s.DisableUser(f.system(), &accountsv1.DisableUserRequest{Name: ana.GetName()}))
	_, err = f.s.SignIn(t.Context(), "ana@example.com", "wrong password", browser)
	wantCode(t, err, errs.Unauthenticated)
	_, err = f.s.SignIn(t.Context(), "ana@example.com", goodPassword, browser)
	wantCode(t, err, errs.PermissionDenied)

	f.s.cfg.PasswordsOff = true
	_, err = f.s.SignIn(t.Context(), "ana@example.com", goodPassword, browser)
	wantCode(t, err, errs.FailedPrecondition)
}

func TestSignInRehashesOldPasswords(t *testing.T) {
	f := newFixture(t)
	ana := f.createUser("ana@example.com", false)
	old := newHasher(argonParams{time: 2, memory: 64, threads: 1})
	hash, err := old.hash(t.Context(), goodPassword)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.store.Passwords().Set(t.Context(), ana.GetName(), hash); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SignIn(t.Context(), "ana@example.com", goodPassword, browser); err != nil {
		t.Fatal(err)
	}
	rehashed, err := f.s.store.Passwords().Get(t.Context(), ana.GetName())
	if err != nil || !strings.HasPrefix(rehashed, "$argon2id$v=19$m=64,t=1,p=1$") {
		t.Errorf("hash after sign-in = %q, %v; want current settings", rehashed, err)
	}
}

func TestSignInLimits(t *testing.T) {
	f := newFixture(t)
	f.withPassword("ana@example.com", false)
	signIn := func(email, password, address string) error {
		_, err := f.s.SignIn(t.Context(), email, password, Client{Address: address})
		return err
	}

	// Per email, from many addresses.
	for i := range emailLimit.burst {
		wantCode(t, signIn("ana@example.com", "wrong", "192.0.2."+string(rune('a'+i))), errs.Unauthenticated)
	}
	wantCode(t, signIn("ana@example.com", goodPassword, "198.51.100.1"), errs.ResourceExhausted)
	f.now = f.now.Add(emailLimit.every)
	if err := signIn("ana@example.com", goodPassword, "198.51.100.1"); err != nil {
		t.Errorf("sign in after waiting: %v", err)
	}

	// Per address, across many emails.
	for i := range clientLimit.burst {
		wantCode(t, signIn("user"+string(rune('a'+i))+"@example.com", "wrong", "203.0.113.1"), errs.Unauthenticated)
	}
	wantCode(t, signIn("someone@example.com", "wrong", "203.0.113.1"), errs.ResourceExhausted)
}

func TestSessionLifetime(t *testing.T) {
	f := newFixture(t)
	ana := f.withPassword("ana@example.com", false)
	secret, err := f.s.SignIn(t.Context(), "ana@example.com", goodPassword, browser)
	if err != nil {
		t.Fatal(err)
	}
	day := 24 * time.Hour

	// Each use moves the end to 30 days after it.
	f.now = epoch.Add(20 * day)
	if _, err := f.signedIn(secret); err != nil {
		t.Fatalf("on day 20: %v", err)
	}
	f.now = epoch.Add(45 * day)
	if _, err := f.signedIn(secret); err != nil {
		t.Fatalf("on day 45, 25 days after the last use: %v", err)
	}
	f.now = epoch.Add(75 * day)
	_, err = f.signedIn(secret)
	wantCode(t, err, errs.Unauthenticated)

	// Disabling a user ends their sessions; enabling them brings them back.
	f.now = epoch
	secret, _ = f.s.SignIn(t.Context(), "ana@example.com", goodPassword, browser)
	must[*accountsv1.DisableUserResponse](t)(f.s.DisableUser(f.system(), &accountsv1.DisableUserRequest{Name: ana.GetName()}))
	_, err = f.signedIn(secret)
	wantCode(t, err, errs.Unauthenticated)
	must[*accountsv1.EnableUserResponse](t)(f.s.EnableUser(f.system(), &accountsv1.EnableUserRequest{Name: ana.GetName()}))

	if err := f.s.SignOut(t.Context(), secret); err != nil {
		t.Fatal(err)
	}
	_, err = f.signedIn(secret)
	wantCode(t, err, errs.Unauthenticated)
	if err := f.s.SignOut(t.Context(), secret); err != nil {
		t.Errorf("signing out twice: %v", err)
	}
	_, err = f.signedIn("not a session")
	wantCode(t, err, errs.Unauthenticated)
}

func TestSessionsAPI(t *testing.T) {
	f := newFixture(t)
	f.withPassword("ana@example.com", false)
	first, _ := f.s.SignIn(t.Context(), "ana@example.com", goodPassword, browser)
	f.now = epoch.Add(40 * 24 * time.Hour) // The first session has expired.
	second, _ := f.s.SignIn(t.Context(), "ana@example.com", goodPassword, Client{UserAgent: strings.Repeat("é", 600)})
	ctx, err := f.signedIn(second)
	if err != nil {
		t.Fatal(err)
	}

	list := must[*accountsv1.ListSessionsResponse](t)(f.s.ListSessions(ctx, &accountsv1.ListSessionsRequest{Parent: "users/me"}))
	if len(list.GetSessions()) != 1 {
		t.Fatalf("sessions = %v, want only the live one", list.GetSessions())
	}
	session := list.GetSessions()[0]
	if got := []rune(session.GetUserAgent()); len(got) != maxUserAgentLen {
		t.Errorf("user_agent has %d characters, want it cut to %d", len(got), maxUserAgentLen)
	}
	got := must[*accountsv1.GetSessionResponse](t)(f.s.GetSession(ctx, &accountsv1.GetSessionRequest{Name: session.GetName()}))
	if got.GetSession().GetName() != session.GetName() {
		t.Errorf("GetSession = %v", got.GetSession())
	}
	if _, err := f.signedIn(first); errs.CodeOf(err) != errs.Unauthenticated {
		t.Errorf("expired session: %v, want unauthenticated", err)
	}

	// Deleting a session signs that browser out.
	must[*accountsv1.DeleteSessionResponse](t)(f.s.DeleteSession(ctx, &accountsv1.DeleteSessionRequest{Name: session.GetName(), Etag: session.GetEtag()}))
	_, err = f.signedIn(second)
	wantCode(t, err, errs.Unauthenticated)
}

func TestSignUp(t *testing.T) {
	f := newFixture(t)
	_, err := f.s.SignUp(t.Context(), "Ana", "ana@example.com", goodPassword, browser)
	wantCode(t, err, errs.PermissionDenied) // Closed by default.

	f.s.cfg.Registration = RegistrationOpen
	_, err = f.s.SignUp(t.Context(), "Ana", "ana@example.com", "short", browser)
	wantCode(t, err, errs.InvalidArgument)
	if u, _ := f.s.userByEmail(t.Context(), "ana@example.com"); u != nil {
		t.Errorf("a failed sign-up created %v", u)
	}

	secret, err := f.s.SignUp(t.Context(), "Ana", "ana@example.com", goodPassword, browser)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := f.signedIn(secret)
	if err != nil {
		t.Fatal(err)
	}
	me := must[*accountsv1.GetUserResponse](t)(f.s.GetUser(ctx, &accountsv1.GetUserRequest{Name: "users/me"})).GetUser()
	if me.GetAdmin() || me.GetDisplayName() != "Ana" {
		t.Errorf("signed up as %v, want Ana, not an admin", me)
	}
	ws := must[*accountsv1.ListWorkspacesResponse](t)(f.s.ListWorkspaces(ctx, &accountsv1.ListWorkspacesRequest{}))
	if len(ws.GetWorkspaces()) != 1 {
		t.Errorf("workspaces = %v, want a personal one", ws.GetWorkspaces())
	}
	if _, err := f.s.SignIn(t.Context(), "ana@example.com", goodPassword, browser); err != nil {
		t.Errorf("signing in after signing up: %v", err)
	}
	_, err = f.s.SignUp(t.Context(), "Ana", "ana@example.com", goodPassword, browser)
	wantCode(t, err, errs.AlreadyExists)

	f.s.cfg.PasswordsOff = true
	_, err = f.s.SignUp(t.Context(), "Bo", "bo@example.com", goodPassword, browser)
	wantCode(t, err, errs.PermissionDenied)
}

func TestSetUp(t *testing.T) {
	f := newFixture(t)
	_, err := f.s.StartSetup(t.Context())
	wantCode(t, err, errs.Unauthenticated)
	secret, err := f.s.StartSetup(f.system())
	if err != nil || secret == "" {
		t.Fatalf("StartSetup = %q, %v", secret, err)
	}

	wantCode(t, f.s.CheckSetup(t.Context(), "fnd_setup_wrong"), errs.PermissionDenied)
	_, err = f.s.SetUp(t.Context(), "fnd_setup_wrong", "Admin", "admin@example.com", goodPassword, browser)
	wantCode(t, err, errs.PermissionDenied)
	if err := f.s.CheckSetup(t.Context(), secret); err != nil {
		t.Errorf("CheckSetup: %v", err)
	}

	session, err := f.s.SetUp(t.Context(), secret, "Admin", "admin@example.com", goodPassword, browser)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := f.signedIn(session)
	if err != nil {
		t.Fatal(err)
	}
	me := must[*accountsv1.GetUserResponse](t)(f.s.GetUser(ctx, &accountsv1.GetUserRequest{Name: "users/me"})).GetUser()
	if !me.GetAdmin() {
		t.Errorf("first user %v is not an admin", me)
	}

	// The link works once, and a server with users gives no new one.
	_, err = f.s.SetUp(t.Context(), secret, "Second", "second@example.com", goodPassword, browser)
	wantCode(t, err, errs.PermissionDenied)
	if again, err := f.s.StartSetup(f.system()); again != "" || err != nil {
		t.Errorf("StartSetup with users = %q, %v; want none", again, err)
	}
}

func TestNoSetupWithoutPasswords(t *testing.T) {
	f := newFixture(t)
	f.s.cfg.PasswordsOff = true
	if secret, err := f.s.StartSetup(f.system()); secret != "" || err != nil {
		t.Errorf("StartSetup with passwords off = %q, %v; want none", secret, err)
	}
}

// TestSetUpNeedsNoUsers checks that a setup link from before the first user
// was added another way stops working.
func TestSetUpNeedsNoUsers(t *testing.T) {
	f := newFixture(t)
	secret, err := f.s.StartSetup(f.system())
	if err != nil {
		t.Fatal(err)
	}
	f.createUser("admin@example.com", true)
	wantCode(t, f.s.CheckSetup(t.Context(), secret), errs.FailedPrecondition)
	_, err = f.s.SetUp(t.Context(), secret, "Late", "late@example.com", goodPassword, browser)
	wantCode(t, err, errs.FailedPrecondition)
}

func TestChangePassword(t *testing.T) {
	f := newFixture(t)
	f.withPassword("ana@example.com", false)
	const newPassword = "a brand new password"
	here, _ := f.s.SignIn(t.Context(), "ana@example.com", goodPassword, browser)
	elsewhere, _ := f.s.SignIn(t.Context(), "ana@example.com", goodPassword, Client{Address: "192.0.2.2"})
	ctx, err := f.signedIn(here)
	if err != nil {
		t.Fatal(err)
	}
	if has := must[bool](t)(f.s.HasPassword(ctx)); !has {
		t.Error("HasPassword = false, want true")
	}

	wantCode(t, f.s.ChangePassword(ctx, "wrong password", newPassword), errs.InvalidArgument)
	wantCode(t, f.s.ChangePassword(ctx, "", newPassword), errs.InvalidArgument)
	wantCode(t, f.s.ChangePassword(ctx, goodPassword, "short"), errs.InvalidArgument)
	if _, err := f.s.SignIn(t.Context(), "ana@example.com", goodPassword, browser); err != nil {
		t.Fatalf("after failed changes, the old password: %v", err)
	}

	if err := f.s.ChangePassword(ctx, goodPassword, newPassword); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SignIn(t.Context(), "ana@example.com", goodPassword, browser); errs.CodeOf(err) != errs.Unauthenticated {
		t.Errorf("old password after the change: %v, want unauthenticated", err)
	}
	if _, err := f.s.SignIn(t.Context(), "ana@example.com", newPassword, browser); err != nil {
		t.Errorf("new password: %v", err)
	}
	// The session that changed it stays; the others end.
	if _, err := f.signedIn(here); err != nil {
		t.Errorf("the session that changed the password: %v", err)
	}
	_, err = f.signedIn(elsewhere)
	wantCode(t, err, errs.Unauthenticated)
}

func TestChangePasswordLimits(t *testing.T) {
	f := newFixture(t)
	ana := f.withPassword("ana@example.com", false)
	for range emailLimit.burst {
		wantCode(t, f.s.ChangePassword(f.as(ana), "wrong password", "a brand new password"), errs.InvalidArgument)
	}
	// Guesses here count toward sign-in's limit, and the other way round.
	wantCode(t, f.s.ChangePassword(f.as(ana), goodPassword, "a brand new password"), errs.ResourceExhausted)
	_, err := f.s.SignIn(t.Context(), "ana@example.com", goodPassword, browser)
	wantCode(t, err, errs.ResourceExhausted)
}

func TestSetFirstPassword(t *testing.T) {
	f := newFixture(t)
	ana := f.createUser("ana@example.com", false) // As create-user makes them: no password.
	if has := must[bool](t)(f.s.HasPassword(f.as(ana))); has {
		t.Error("HasPassword = true, want false")
	}
	if err := f.s.ChangePassword(f.as(ana), "", goodPassword); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SignIn(t.Context(), "ana@example.com", goodPassword, browser); err != nil {
		t.Errorf("signing in with the first password: %v", err)
	}

	f.s.cfg.PasswordsOff = true
	wantCode(t, f.s.ChangePassword(f.as(ana), goodPassword, "a brand new password"), errs.FailedPrecondition)
}
