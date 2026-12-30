package accounts

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/errs"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

func TestPasswordLink(t *testing.T) {
	f := newFixture(t)
	admin := f.createUser("admin@example.com", true)
	ana := f.withPassword("ana@example.com", false)
	before, _ := f.s.SignIn(t.Context(), "ana@example.com", goodPassword, browser)
	key, err := f.s.CreateApiKey(f.as(ana), &accountsv1.CreateApiKeyRequest{Parent: ana.GetName(), ApiKey: &accountsv1.ApiKey{DisplayName: "Laptop"}})
	if err != nil {
		t.Fatal(err)
	}
	const newPassword = "a brand new password"

	link, err := f.s.CreatePasswordLink(f.as(admin), ana.GetName())
	if err != nil {
		t.Fatal(err)
	}
	if want := epoch.Add(passwordLinkLife); !link.ExpireTime.Equal(want) {
		t.Errorf("ExpireTime = %v, want %v", link.ExpireTime, want)
	}
	if link.User.GetName() != ana.GetName() {
		t.Errorf("User = %v, want ana", link.User)
	}
	if got := must[*accountsv1.User](t)(f.s.CheckPasswordLink(t.Context(), link.Secret)); got.GetName() != ana.GetName() {
		t.Errorf("CheckPasswordLink = %v, want ana", got)
	}

	// A password that is too short leaves the link working.
	_, err = f.s.UsePasswordLink(t.Context(), link.Secret, "short", browser)
	wantCode(t, err, errs.InvalidArgument)

	session, err := f.s.UsePasswordLink(t.Context(), link.Secret, newPassword, browser)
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
	// Her earlier sessions end, her API keys keep working, and the link
	// works once.
	_, err = f.signedIn(before)
	wantCode(t, err, errs.Unauthenticated)
	if _, err := f.s.Authenticate(t.Context(), key.GetSecret()); err != nil {
		t.Errorf("her API key: %v", err)
	}
	_, err = f.s.CheckPasswordLink(t.Context(), link.Secret)
	wantCode(t, err, errs.PermissionDenied)
	_, err = f.s.UsePasswordLink(t.Context(), link.Secret, newPassword, browser)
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
		link, err := f.s.CreatePasswordLink(f.as(admin), ana.GetName())
		if err != nil {
			t.Fatal(err)
		}
		return link.Secret
	}
	works := func(when, secret string) {
		t.Helper()
		if _, err := f.s.CheckPasswordLink(t.Context(), secret); err != nil {
			t.Errorf("%s: %v", when, err)
		}
	}
	// ended checks that the link is refused both when opened and when used.
	ended := func(when, secret string, want errs.Code) {
		t.Helper()
		if _, err := f.s.CheckPasswordLink(t.Context(), secret); errs.CodeOf(err) != want {
			t.Errorf("%s: CheckPasswordLink = %v, want %v", when, err, want)
		}
		if _, err := f.s.UsePasswordLink(t.Context(), secret, "a brand new password", browser); errs.CodeOf(err) != want {
			t.Errorf("%s: UsePasswordLink = %v, want %v", when, err, want)
		}
	}

	expiring := link()
	f.now = epoch.Add(passwordLinkLife - time.Second)
	works("just before it expires", expiring)
	f.now = epoch.Add(passwordLinkLife)
	ended("when it expires", expiring, errs.PermissionDenied)

	old := link()
	newer := link()
	ended("when a new one replaces it", old, errs.PermissionDenied)
	works("the newer link", newer)

	if err := f.s.ChangePassword(f.as(ana), "", goodPassword); err != nil {
		t.Fatal(err)
	}
	ended("when its user changes their password", newer, errs.PermissionDenied)

	set := link()
	if err := f.s.SetPassword(f.system(), ana.GetName(), goodPassword); err != nil {
		t.Fatal(err)
	}
	ended("when the server's tools set the password", set, errs.PermissionDenied)

	emailed := link()
	if _, err := f.s.UpdateUser(f.as(admin), &accountsv1.UpdateUserRequest{
		User:       &accountsv1.User{Name: ana.GetName(), Email: "ana@example.org"},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"email"}},
	}); err != nil {
		t.Fatal(err)
	}
	ended("when its user's email changes", emailed, errs.PermissionDenied)
	renamed := link()
	if _, err := f.s.UpdateUser(f.as(admin), &accountsv1.UpdateUserRequest{
		User:       &accountsv1.User{Name: ana.GetName(), DisplayName: "Ana B"},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"display_name"}},
	}); err != nil {
		t.Fatal(err)
	}
	works("after a change that keeps the email", renamed)

	disabled := link()
	if _, err := f.s.DisableUser(f.as(admin), &accountsv1.DisableUserRequest{Name: ana.GetName()}); err != nil {
		t.Fatal(err)
	}
	ended("when its user is disabled", disabled, errs.PermissionDenied)
	_, err := f.s.CreatePasswordLink(f.as(admin), ana.GetName())
	wantCode(t, err, errs.FailedPrecondition)
	if _, err := f.s.EnableUser(f.as(admin), &accountsv1.EnableUserRequest{Name: ana.GetName()}); err != nil {
		t.Fatal(err)
	}
	ended("after enabling its user again", disabled, errs.PermissionDenied)

	off := link()
	f.s.cfg.PasswordsOff = true
	ended("while passwords are off", off, errs.FailedPrecondition)
	_, err = f.s.CreatePasswordLink(f.as(admin), ana.GetName())
	wantCode(t, err, errs.FailedPrecondition)
}

// TestPasswordLinkUsedTwiceAtOnce checks that of two uses of one link at
// the same time, only one sets the password and signs in.
func TestPasswordLinkUsedTwiceAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		admin := f.createUser("admin@example.com", true)
		ana := f.createUser("ana@example.com", false)
		link, err := f.s.CreatePasswordLink(f.as(admin), ana.GetName())
		if err != nil {
			t.Fatal(err)
		}
		// Hold the only hashing slot, so that both uses check the link and
		// then wait to hash the password.
		f.s.hasher.slots = make(chan struct{}, 1)
		f.s.hasher.slots <- struct{}{}
		var wg sync.WaitGroup
		errors := make([]error, 2)
		for i := range errors {
			wg.Go(func() {
				_, errors[i] = f.s.UsePasswordLink(t.Context(), link.Secret, "a brand new password", browser)
			})
		}
		synctest.Wait()
		<-f.s.hasher.slots
		wg.Wait()
		if (errors[0] == nil) == (errors[1] == nil) {
			t.Fatalf("UsePasswordLink twice at once = %v and %v; want one to succeed", errors[0], errors[1])
		}
		for _, err := range errors {
			if err != nil {
				wantCode(t, err, errs.PermissionDenied)
			}
		}
	})
}

func TestCreatePasswordLinkErrors(t *testing.T) {
	f := newFixture(t)
	admin := f.createUser("admin@example.com", true)
	_, err := f.s.CreatePasswordLink(f.as(admin), "users/missing")
	wantCode(t, err, errs.NotFound)
	_, err = f.s.CreatePasswordLink(f.as(admin), "not a user")
	wantCode(t, err, errs.InvalidArgument)
	// "users/me" works for admins too.
	if _, err := f.s.CreatePasswordLink(f.as(admin), "users/me"); err != nil {
		t.Errorf(`for "users/me": %v`, err)
	}
}
