package accounts

import (
	"testing"
	"time"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/errs"
)

func TestPasswordLink(t *testing.T) {
	f := newFixture(t)
	admin := f.createUser("admin@example.com", true)
	ana := f.withPassword("ana@example.com", false)
	before, _ := f.s.SignIn(t.Context(), "ana@example.com", goodPassword, browser)
	const newPassword = "a brand new password"

	secret, expire, err := f.s.CreatePasswordLink(f.as(admin), ana.GetName())
	if err != nil {
		t.Fatal(err)
	}
	if want := epoch.Add(PasswordLinkLife); !expire.Equal(want) {
		t.Errorf("expire = %v, want %v", expire, want)
	}
	if got := must[*accountsv1.User](t)(f.s.CheckPasswordLink(t.Context(), secret)); got.GetName() != ana.GetName() {
		t.Errorf("CheckPasswordLink = %v, want ana", got)
	}

	// A password that is too short leaves the link working.
	_, err = f.s.UsePasswordLink(t.Context(), secret, "short", browser)
	wantCode(t, err, errs.InvalidArgument)

	session, err := f.s.UsePasswordLink(t.Context(), secret, newPassword, browser)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := f.signedIn(session)
	if err != nil {
		t.Fatalf("the new session: %v", err)
	}
	if got := must[*accountsv1.GetUserResponse](t)(f.s.GetUser(ctx, &accountsv1.GetUserRequest{Name: "users/me"})); got.GetUser().GetName() != ana.GetName() {
		t.Errorf("signed in as %v, want ana", got.GetUser())
	}
	if _, err := f.s.SignIn(t.Context(), "ana@example.com", newPassword, browser); err != nil {
		t.Errorf("the new password: %v", err)
	}
	// Her earlier sessions end, and the link works once.
	_, err = f.signedIn(before)
	wantCode(t, err, errs.Unauthenticated)
	_, err = f.s.CheckPasswordLink(t.Context(), secret)
	wantCode(t, err, errs.PermissionDenied)
	_, err = f.s.UsePasswordLink(t.Context(), secret, newPassword, browser)
	wantCode(t, err, errs.PermissionDenied)

	for _, bad := range []string{"", "nonsense", passwordLinkPrefix + "AAAAAAAAAAAAAAAAAAAAAAAAAA"} {
		_, err := f.s.CheckPasswordLink(t.Context(), bad)
		wantCode(t, err, errs.PermissionDenied)
	}
}

func TestPasswordLinkEnds(t *testing.T) {
	f := newFixture(t)
	admin := f.createUser("admin@example.com", true)
	ana := f.createUser("ana@example.com", false)
	link := func() string {
		t.Helper()
		secret, _, err := f.s.CreatePasswordLink(f.as(admin), ana.GetName())
		if err != nil {
			t.Fatal(err)
		}
		return secret
	}
	check := func(secret string) error {
		_, err := f.s.CheckPasswordLink(t.Context(), secret)
		return err
	}

	// When it expires.
	expiring := link()
	f.now = epoch.Add(PasswordLinkLife - time.Second)
	if err := check(expiring); err != nil {
		t.Errorf("just before it expires: %v", err)
	}
	f.now = epoch.Add(PasswordLinkLife)
	wantCode(t, check(expiring), errs.PermissionDenied)

	// When a new one replaces it.
	old := link()
	newer := link()
	wantCode(t, check(old), errs.PermissionDenied)
	if err := check(newer); err != nil {
		t.Errorf("the newer link: %v", err)
	}

	// When its user changes their password themselves.
	if err := f.s.ChangePassword(f.as(ana), "", goodPassword); err != nil {
		t.Fatal(err)
	}
	wantCode(t, check(newer), errs.PermissionDenied)

	// While its user is disabled; and none can be made for them.
	disabled := link()
	if _, err := f.s.DisableUser(f.as(admin), &accountsv1.DisableUserRequest{Name: ana.GetName()}); err != nil {
		t.Fatal(err)
	}
	wantCode(t, check(disabled), errs.PermissionDenied)
	_, _, err := f.s.CreatePasswordLink(f.as(admin), ana.GetName())
	wantCode(t, err, errs.FailedPrecondition)
	if _, err := f.s.EnableUser(f.as(admin), &accountsv1.EnableUserRequest{Name: ana.GetName()}); err != nil {
		t.Fatal(err)
	}
	if err := check(disabled); err != nil {
		t.Errorf("after enabling its user again: %v", err)
	}

	// While passwords are off; and none can be made.
	f.s.cfg.PasswordsOff = true
	wantCode(t, check(disabled), errs.FailedPrecondition)
	_, err = f.s.UsePasswordLink(t.Context(), disabled, goodPassword, browser)
	wantCode(t, err, errs.FailedPrecondition)
	_, _, err = f.s.CreatePasswordLink(f.as(admin), ana.GetName())
	wantCode(t, err, errs.FailedPrecondition)
}

func TestCreatePasswordLinkErrors(t *testing.T) {
	f := newFixture(t)
	admin := f.createUser("admin@example.com", true)
	_, _, err := f.s.CreatePasswordLink(f.as(admin), "users/missing")
	wantCode(t, err, errs.NotFound)
	_, _, err = f.s.CreatePasswordLink(f.as(admin), "not a user")
	wantCode(t, err, errs.InvalidArgument)
	// "users/me" works for admins too.
	if _, _, err := f.s.CreatePasswordLink(f.as(admin), "users/me"); err != nil {
		t.Errorf(`for "users/me": %v`, err)
	}
}
