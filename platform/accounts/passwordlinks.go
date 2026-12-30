package accounts

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/accounts/storage"
	"github.com/lstellway/foundations/platform/auth"
	"github.com/lstellway/foundations/platform/errs"
)

// A password link lets whoever opens it set one user's password. Admins
// make one for each person they add, and whenever someone forgets their
// password, and hand it over themselves: the server sends no email. Like
// signing in, these methods are for the pages and the server's own tools,
// not the API. Making and using one is logged, never with its secret: an
// admin can take over an account with one, and the log says who did.

// passwordLinkLife is how long a password link works.
const passwordLinkLife = 24 * time.Hour

// passwordLinkPrefix starts every password link secret.
const passwordLinkPrefix = secretPrefix + "password_"

// errBadPasswordLink is the answer to a link that does not work, whatever
// the reason: wrong, used, replaced or expired.
var errBadPasswordLink = errs.New(errs.PermissionDenied,
	"this link has expired or was already used; ask an admin for a new one")

// A PasswordLink is a password link just made.
type PasswordLink struct {
	// Secret goes in the link. It is shown this once.
	Secret string
	// User is whose password the link sets.
	User *accountsv1.User
	// ExpireTime is when the link stops working.
	ExpireTime time.Time
}

// CreatePasswordLink makes a link that sets user's password. It works
// once. Making a new one for the same user ends the old one. Only admins
// may.
func (s *Service) CreatePasswordLink(ctx context.Context, user string) (PasswordLink, error) {
	caller, err := auth.Require(ctx)
	if err != nil {
		return PasswordLink{}, err
	}
	if err := requireWrite(caller); err != nil {
		return PasswordLink{}, err
	}
	if err := s.requireAdmin(ctx, caller); err != nil {
		return PasswordLink{}, err
	}
	name, err := userName(caller, "user", user)
	if err != nil {
		return PasswordLink{}, err
	}
	if err := s.requirePasswords(); err != nil {
		return PasswordLink{}, err
	}
	link := PasswordLink{Secret: passwordLinkPrefix + rand.Text(), ExpireTime: s.now().Add(passwordLinkLife)}
	err = s.store.Atomic(ctx, func(ctx context.Context) error {
		u, err := s.store.Users().Get(ctx, name)
		if err != nil {
			return notFound(err, "user", name, "get user")
		}
		link.User = u
		if link.User.GetState() != accountsv1.User_STATE_ACTIVE {
			return errs.New(errs.FailedPrecondition, "%s is disabled; enable them first", link.User.GetDisplayName())
		}
		stored := storage.PasswordLink{User: name, ExpireTime: link.ExpireTime}
		if err := s.store.PasswordLinks().Set(ctx, stored, hashSecret(link.Secret)); err != nil {
			return fmt.Errorf("set password link: %w", err)
		}
		return nil
	})
	if err != nil {
		return PasswordLink{}, err
	}
	slog.InfoContext(ctx, "password link created", "user", name, "by", callerName(caller))
	return link, nil
}

// CheckPasswordLink returns the user a password link is for, so a page can
// say whose password it sets, or fails if the link does not work.
func (s *Service) CheckPasswordLink(ctx context.Context, secret string) (*accountsv1.User, error) {
	if err := s.requirePasswords(); err != nil {
		return nil, err
	}
	return s.passwordLinkUser(ctx, secret)
}

// UsePasswordLink sets the password of the user a link is for, ends the
// link and every session they had, and starts a new session. API keys keep
// working.
func (s *Service) UsePasswordLink(ctx context.Context, secret, password string, client Client) (string, error) {
	if err := s.requirePasswords(); err != nil {
		return "", err
	}
	user, err := s.passwordLinkUser(ctx, secret)
	if err != nil {
		return "", err
	}
	if err := checkPassword(password); err != nil {
		return "", err
	}
	hash, err := s.hasher.hash(ctx, password) // Slow: not inside the unit of work.
	if err != nil {
		return "", err
	}
	var session string
	err = s.store.Atomic(ctx, func(ctx context.Context) error {
		// Again, in the unit of work: the link may have been used meanwhile.
		again, err := s.passwordLinkUser(ctx, secret)
		if err != nil {
			return err
		}
		if again.GetName() != user.GetName() {
			return errBadPasswordLink
		}
		if err := s.store.Passwords().Set(ctx, user.GetName(), hash); err != nil {
			return notFound(err, "user", user.GetName(), "set password")
		}
		if err := s.store.PasswordLinks().Delete(ctx, user.GetName()); err != nil {
			return fmt.Errorf("delete password link: %w", err)
		}
		if _, err := s.store.Sessions().DeleteForUser(ctx, user.GetName(), ""); err != nil {
			return fmt.Errorf("end sessions: %w", err)
		}
		session, err = s.createSession(ctx, user.GetName(), client)
		return err
	})
	if err != nil {
		return "", err
	}
	slog.InfoContext(ctx, "password link used", "user", user.GetName(), "address", client.Address)
	return session, nil
}

// passwordLinkUser returns the active user a working password link is for.
func (s *Service) passwordLinkUser(ctx context.Context, secret string) (*accountsv1.User, error) {
	if !strings.HasPrefix(secret, passwordLinkPrefix) {
		return nil, errBadPasswordLink
	}
	link, err := s.store.PasswordLinks().GetBySecretHash(ctx, hashSecret(secret))
	if errors.Is(err, storage.ErrNotFound) {
		return nil, errBadPasswordLink
	}
	if err != nil {
		return nil, fmt.Errorf("get password link: %w", err)
	}
	if !s.now().Before(link.ExpireTime) {
		return nil, errBadPasswordLink
	}
	user, err := s.store.Users().Get(ctx, link.User)
	if err != nil {
		return nil, fmt.Errorf("get password link's user: %w", err)
	}
	if user.GetState() != accountsv1.User_STATE_ACTIVE {
		return nil, errs.New(errs.PermissionDenied, "your account is disabled; ask an admin to enable it")
	}
	return user, nil
}

// endPasswordLink ends user's password link, if they have one.
func (s *Service) endPasswordLink(ctx context.Context, user string) error {
	err := s.store.PasswordLinks().Delete(ctx, user)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return fmt.Errorf("delete password link: %w", err)
	}
	return nil
}

// callerName names caller in the log.
func callerName(caller auth.Caller) string {
	if caller.System {
		return "the server's tools"
	}
	return caller.User
}
