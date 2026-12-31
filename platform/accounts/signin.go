package accounts

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/accounts/storage"
	"github.com/lstellway/foundations/platform/auth"
	"github.com/lstellway/foundations/platform/errs"
	"github.com/lstellway/foundations/platform/listing"
)

// The methods in this file sign people in from a browser. They are not in
// the API on purpose: only the server's pages call them, and programs use
// API keys. Each returns the secret of a new session, which the pages keep
// in a cookie and AuthenticateSession turns back into a caller.

// Registration says who may create an account.
type Registration int

const (
	// RegistrationClosed lets only admins add users. It is the default.
	RegistrationClosed Registration = iota
	// RegistrationOpen lets anyone who can reach the server sign up.
	RegistrationOpen
)

// ParseRegistration reads "closed" or "open".
func ParseRegistration(s string) (Registration, error) {
	switch s {
	case "closed":
		return RegistrationClosed, nil
	case "open":
		return RegistrationOpen, nil
	}
	return 0, fmt.Errorf(`registration must be "closed" or "open", not %q`, s)
}

func (r Registration) String() string {
	if r == RegistrationOpen {
		return "open"
	}
	return "closed"
}

// Config is how an app's administrator set up signing in. The zero value
// is closed registration with passwords allowed.
type Config struct {
	Registration Registration
	// PasswordsOff turns off signing in and signing up with a password.
	PasswordsOff bool
}

// requirePasswords fails if signing in with a password is turned off.
func (s *Service) requirePasswords() error {
	if s.cfg.PasswordsOff {
		return errs.New(errs.FailedPrecondition, "signing in with a password is turned off")
	}
	return nil
}

// SignInOptions says what the sign-in pages should offer.
type SignInOptions struct {
	// Passwords is set when people may sign in with a password.
	Passwords bool
	// SignUp is set when people may create their own account.
	SignUp bool
}

// SignInOptions returns what the sign-in pages should offer.
func (s *Service) SignInOptions() SignInOptions {
	passwords := !s.cfg.PasswordsOff
	return SignInOptions{Passwords: passwords, SignUp: passwords && s.cfg.Registration == RegistrationOpen}
}

// Client is the browser behind a sign-in, as the pages see it.
type Client struct {
	// Address is the client's network address. Sign-in attempts are
	// limited per address.
	Address string
	// UserAgent is the browser's User-Agent header, kept on the session
	// to tell sessions apart.
	UserAgent string
}

// errWrongPassword is the one answer to a failed sign-in, so it never
// says whether an account exists.
var errWrongPassword = errs.New(errs.Unauthenticated, "wrong email or password")

// SignIn checks an email and password and starts a session. A wrong email
// and a wrong password take as long and fail the same way.
func (s *Service) SignIn(ctx context.Context, email, password string, client Client) (string, error) {
	if err := s.requirePasswords(); err != nil {
		return "", err
	}
	email = normalizeEmail(email)
	now := s.now()
	if err := s.limits.allow(now, clientLimit, "address:"+client.Address); err != nil {
		return "", err
	}
	if err := s.limits.allow(now, emailLimit, "email:"+email); err != nil {
		return "", err
	}
	if len(password) > 4*MaxPasswordLength { // No password that long can be set.
		return "", errWrongPassword
	}
	user, err := s.userByEmail(ctx, email)
	if err != nil {
		return "", err
	}
	var hash string
	if user != nil {
		hash, err = s.store.Passwords().Get(ctx, user.GetName())
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			return "", fmt.Errorf("get password: %w", err)
		}
	}
	ok, stale, err := s.hasher.verify(ctx, hash, password)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errWrongPassword
	}
	if user.GetState() != accountsv1.User_STATE_ACTIVE {
		return "", errs.New(errs.PermissionDenied, "your account is disabled; ask an admin to enable it")
	}
	if stale {
		if err := s.setPassword(ctx, user.GetName(), password); err != nil {
			// Signing in still works with the old hash; try again next time.
			slog.WarnContext(ctx, "could not rehash password", "user", user.GetName(), "error", err)
		}
	}
	return s.createSession(ctx, user.GetName(), client)
}

// userByEmail returns the user with email, or nil if there is none.
func (s *Service) userByEmail(ctx context.Context, email string) (*accountsv1.User, error) {
	users, err := s.store.Users().List(ctx, listing.Query{
		Filter: listing.Compare{Field: storage.UserSchema.Field("email"), Op: listing.Eq, Value: email},
		Order:  storage.UserSchema.MustParseOrderBy("name"),
		Limit:  1,
	})
	if err != nil {
		return nil, fmt.Errorf("find user by email: %w", err)
	}
	if len(users) == 0 {
		return nil, nil
	}
	return users[0], nil
}

// SignUp creates an account with a password and starts a session, when
// registration is open.
func (s *Service) SignUp(ctx context.Context, displayName, email, password string, client Client) (string, error) {
	if !s.SignInOptions().SignUp {
		return "", errs.New(errs.PermissionDenied, "signing up is closed; ask an admin to add you")
	}
	if err := s.limits.allow(s.now(), clientLimit, "address:"+client.Address); err != nil {
		return "", err
	}
	return s.createWithPassword(ctx, displayName, email, password, false, client)
}

// createWithPassword creates a user with a password and signs them in.
func (s *Service) createWithPassword(ctx context.Context, displayName, email, password string, admin bool, client Client) (string, error) {
	if err := checkPassword(password); err != nil {
		return "", err
	}
	hash, err := s.hasher.hash(ctx, password) // Slow: not inside the unit of work.
	if err != nil {
		return "", err
	}
	var secret string
	err = s.store.Atomic(ctx, func(ctx context.Context) error {
		if admin {
			if err := s.requireNoUsers(ctx); err != nil {
				return err
			}
		}
		user, err := s.createUser(ctx, displayName, email, admin)
		if err != nil {
			return err
		}
		if err := s.store.Passwords().Set(ctx, user.GetName(), hash); err != nil {
			return fmt.Errorf("set password: %w", err)
		}
		secret, err = s.createSession(ctx, user.GetName(), client)
		return err
	})
	if err != nil {
		return "", err
	}
	return secret, nil
}

// SignOut ends the session secret belongs to. Ending one that has already
// ended is not an error.
func (s *Service) SignOut(ctx context.Context, secret string) error {
	err := s.store.Atomic(ctx, func(ctx context.Context) error {
		session, err := s.store.Sessions().GetBySecretHash(ctx, hashSecret(secret))
		if errors.Is(err, storage.ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("get session: %w", err)
		}
		err = s.store.Sessions().Delete(ctx, session.GetName())
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			return fmt.Errorf("delete session: %w", err)
		}
		return nil
	})
	return err
}

// SetPassword sets a user's password, and ends any password link an admin
// made for them. Only the server's own tools may, for now.
func (s *Service) SetPassword(ctx context.Context, user, password string) error {
	caller, err := auth.Require(ctx)
	if err != nil {
		return err
	}
	if !caller.System {
		return errs.New(errs.PermissionDenied, "only the server's own tools can set passwords")
	}
	if err := checkPassword(password); err != nil {
		return err
	}
	hash, err := s.hasher.hash(ctx, password) // Slow: not inside the unit of work.
	if err != nil {
		return err
	}
	return s.store.Atomic(ctx, func(ctx context.Context) error {
		if err := s.store.Passwords().Set(ctx, user, hash); err != nil {
			return notFound(err, "user", user, "set password")
		}
		return s.endPasswordLink(ctx, user)
	})
}

// HasPassword reports whether the caller has a password, so a page knows
// whether to ask for the current one.
func (s *Service) HasPassword(ctx context.Context) (bool, error) {
	caller, err := auth.Require(ctx)
	if err != nil {
		return false, err
	}
	if err := requireUser(caller, "checking for a password"); err != nil {
		return false, err
	}
	_, err = s.store.Passwords().Get(ctx, caller.User)
	if errors.Is(err, storage.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("get password: %w", err)
	}
	return true, nil
}

// ChangePassword sets the caller's password to next. If they have a
// password, current must match it; someone who only has their session
// cannot lock them out. Every other session of theirs ends, so a password
// changed because it leaked also signs out whoever used it. A password
// link an admin made for them ends too. API keys keep working.
func (s *Service) ChangePassword(ctx context.Context, current, next string) error {
	caller, err := auth.Require(ctx)
	if err != nil {
		return err
	}
	if err := requireUser(caller, "changing a password"); err != nil {
		return err
	}
	if err := requireWrite(caller); err != nil {
		return err
	}
	if err := s.requirePasswords(); err != nil {
		return err
	}
	user, err := s.store.Users().Get(ctx, caller.User)
	if err != nil {
		return notFound(err, "user", caller.User, "get user")
	}
	hash, err := s.store.Passwords().Get(ctx, caller.User)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return fmt.Errorf("get password: %w", err)
	}
	if hash != "" {
		// Shares sign-in's limit, so guessing here is no faster than there.
		if err := s.limits.allow(s.now(), emailLimit, "email:"+user.GetEmail()); err != nil {
			return err
		}
		if len(current) > 4*MaxPasswordLength {
			return errWrongCurrentPassword
		}
		ok, _, err := s.hasher.verify(ctx, hash, current)
		if err != nil {
			return err
		}
		if !ok {
			return errWrongCurrentPassword
		}
	}
	if err := checkPassword(next); err != nil {
		return err
	}
	newHash, err := s.hasher.hash(ctx, next) // Slow: not inside the unit of work.
	if err != nil {
		return err
	}
	return s.store.Atomic(ctx, func(ctx context.Context) error {
		if err := s.store.Passwords().Set(ctx, caller.User, newHash); err != nil {
			return notFound(err, "user", caller.User, "set password")
		}
		if _, err := s.store.Sessions().DeleteForUser(ctx, caller.User, caller.Credential); err != nil {
			return fmt.Errorf("end other sessions: %w", err)
		}
		return s.endPasswordLink(ctx, caller.User)
	})
}

var errWrongCurrentPassword = errs.New(errs.InvalidArgument, "the current password is wrong")

func (s *Service) setPassword(ctx context.Context, user, password string) error {
	hash, err := s.hasher.hash(ctx, password)
	if err != nil {
		return err
	}
	err = s.store.Passwords().Set(ctx, user, hash)
	if errors.Is(err, storage.ErrNotFound) {
		return errs.Wrap(errs.NotFound, err, "user %q not found", user)
	}
	if err != nil {
		return fmt.Errorf("set password: %w", err)
	}
	return nil
}

// The first admin signs up through a setup link that the server prints to
// its log when it starts with no users. Whoever reads the log is trusted
// with the server already; that is safer than letting the first person to
// sign up become admin.

// StartSetup returns a secret for a setup link, or "" if the server already
// has users or passwords are off. Each call replaces the previous secret.
// Only the server's own tools may call it.
func (s *Service) StartSetup(ctx context.Context) (string, error) {
	caller, err := auth.Require(ctx)
	if err != nil {
		return "", err
	}
	if !caller.System {
		return "", errs.New(errs.PermissionDenied, "only the server itself can start setup")
	}
	if s.cfg.PasswordsOff {
		return "", nil
	}
	if err := s.requireNoUsers(ctx); err != nil {
		if errs.CodeOf(err) == errs.FailedPrecondition {
			return "", nil
		}
		return "", err
	}
	secret := secretPrefix + "setup_" + rand.Text()
	sum := sha256.Sum256([]byte(secret))
	s.setupMu.Lock()
	s.setupHash = sum[:]
	s.setupMu.Unlock()
	return secret, nil
}

// CheckSetup fails unless secret is the current setup secret and the server
// still has no users, so a page can say so before asking for anything.
func (s *Service) CheckSetup(ctx context.Context, secret string) error {
	if !s.isSetupSecret(secret) {
		return errs.New(errs.PermissionDenied, "this setup link is not valid; restart the server to get a new one")
	}
	return s.requireNoUsers(ctx)
}

// SetUp creates the first admin, with a password, and starts their session.
func (s *Service) SetUp(ctx context.Context, secret, displayName, email, password string, client Client) (string, error) {
	if s.cfg.PasswordsOff {
		return "", errs.New(errs.FailedPrecondition, "passwords are turned off; create the first admin with the create-user command")
	}
	if err := s.CheckSetup(ctx, secret); err != nil {
		return "", err
	}
	session, err := s.createWithPassword(ctx, displayName, email, password, true, client)
	if err != nil {
		return "", err
	}
	s.setupMu.Lock()
	s.setupHash = nil
	s.setupMu.Unlock()
	return session, nil
}

func (s *Service) isSetupSecret(secret string) bool {
	if !strings.HasPrefix(secret, secretPrefix+"setup_") {
		return false
	}
	sum := sha256.Sum256([]byte(secret))
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	return s.setupHash != nil && subtle.ConstantTimeCompare(sum[:], s.setupHash) == 1
}

// requireNoUsers fails with errs.FailedPrecondition if any user exists.
func (s *Service) requireNoUsers(ctx context.Context) error {
	users, err := s.store.Users().List(ctx, listing.Query{Order: storage.UserSchema.MustParseOrderBy("name"), Limit: 1})
	if err != nil {
		return fmt.Errorf("list users: %w", err)
	}
	if len(users) > 0 {
		return errs.New(errs.FailedPrecondition, "the server is already set up; sign in instead")
	}
	return nil
}
