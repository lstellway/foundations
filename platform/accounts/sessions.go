package accounts

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/accounts/storage"
	"github.com/lstellway/foundations/platform/auth"
	"github.com/lstellway/foundations/platform/errs"
	"github.com/lstellway/foundations/platform/listing"
	"github.com/lstellway/foundations/platform/pagination"
	"github.com/lstellway/foundations/platform/validation"
)

// sessionIdle is how long a session lasts after its last use.
const sessionIdle = 30 * 24 * time.Hour

// maxUserAgentLen is how much of a User-Agent header a session keeps.
const maxUserAgentLen = 500

// SessionListHelp explains what ListSessions' filter and order_by accept,
// for protocols that proto comments do not reach.
func SessionListHelp() string { return storage.SessionSchema.Describe() }

// AuthenticateSession returns the caller a session secret belongs to: the
// value of the cookie the pages set when someone signs in. It implements
// auth.Authenticator.
func (s *Service) AuthenticateSession(ctx context.Context, secret string) (auth.Caller, error) {
	ended := errs.New(errs.Unauthenticated, "your session has ended; sign in again")
	session, err := s.store.Sessions().GetBySecretHash(ctx, hashSecret(secret))
	if errors.Is(err, storage.ErrNotFound) {
		return auth.Caller{}, ended
	}
	if err != nil {
		return auth.Caller{}, fmt.Errorf("get session: %w", err)
	}
	now := s.now()
	if !now.Before(session.GetExpireTime().AsTime()) {
		return auth.Caller{}, ended
	}
	user, err := s.store.Users().Get(ctx, storage.Parent(session.GetName(), "sessions"))
	if err != nil {
		return auth.Caller{}, fmt.Errorf("get session owner: %w", err)
	}
	if user.GetState() != accountsv1.User_STATE_ACTIVE {
		return auth.Caller{}, errs.New(errs.Unauthenticated, "user %q is disabled", user.GetName())
	}
	if now.Sub(session.GetLastUseTime().AsTime()) >= lastUseGranularity {
		err := s.store.Sessions().Touch(ctx, session.GetName(), now, now.Add(sessionIdle))
		if err != nil && !errors.Is(err, storage.ErrNotFound) { // Signed out meanwhile: still valid for this request.
			return auth.Caller{}, fmt.Errorf("record session use: %w", err)
		}
	}
	return auth.Caller{User: user.GetName(), Credential: session.GetName()}, nil
}

// createSession signs user in from client and returns the new session's
// secret. It also removes every expired session, so they do not pile up.
func (s *Service) createSession(ctx context.Context, user string, client Client) (string, error) {
	id, err := uuid.NewV7() // Time-ordered, so listing by name lists oldest first.
	if err != nil {
		return "", fmt.Errorf("new session id: %w", err)
	}
	now := s.now()
	session := &accountsv1.Session{
		Name:        user + "/sessions/" + id.String(),
		UserAgent:   truncate(client.UserAgent, maxUserAgentLen),
		CreateTime:  timestamppb.New(now),
		LastUseTime: timestamppb.New(now),
		ExpireTime:  timestamppb.New(now.Add(sessionIdle)),
		Etag:        newEtag(),
	}
	if err := validation.Check("session", session); err != nil {
		return "", err
	}
	secret := rand.Text()
	err = s.store.Atomic(ctx, func(ctx context.Context) error {
		if _, err := s.store.Sessions().DeleteExpired(ctx, now); err != nil {
			return err
		}
		if err := s.store.Sessions().Create(ctx, session, hashSecret(secret)); err != nil {
			return fmt.Errorf("create session: %w", err)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return secret, nil
}

// truncate returns s as valid UTF-8, cut to at most n characters.
func truncate(s string, n int) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func (s *Service) GetSession(ctx context.Context, req *accountsv1.GetSessionRequest) (*accountsv1.GetSessionResponse, error) {
	name := req.GetName()
	if _, err := s.authorizeOwner(ctx, "name", sessionPattern, "sessions", name); err != nil {
		return nil, err
	}
	session, err := s.store.Sessions().Get(ctx, name)
	if err == nil && !s.now().Before(session.GetExpireTime().AsTime()) {
		err = storage.ErrNotFound // Expired sessions are gone, whether or not they are deleted yet.
	}
	if err != nil {
		return nil, notFound(err, "session", name, "get session")
	}
	return &accountsv1.GetSessionResponse{Session: session}, nil
}

func (s *Service) ListSessions(ctx context.Context, req *accountsv1.ListSessionsRequest) (*accountsv1.ListSessionsResponse, error) {
	caller, err := auth.Require(ctx)
	if err != nil {
		return nil, err
	}
	parent, err := userName(caller, "parent", req.GetParent())
	if err != nil {
		return nil, err
	}
	if err := s.requireSelfOrAdmin(ctx, caller, parent, "sessions"); err != nil {
		return nil, err
	}
	list, err := s.pager.Parse(storage.SessionSchema, parent, req)
	if err != nil {
		return nil, err
	}
	live := listing.Compare{Field: storage.SessionSchema.Field("expire_time"), Op: listing.Gt, Value: s.now()}
	if list.Query.Filter == nil {
		list.Query.Filter = live
	} else {
		list.Query.Filter = listing.And{list.Query.Filter, live}
	}
	sessions, err := s.store.Sessions().List(ctx, parent, list.Query)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	sessions, next := pagination.Page(list, sessions)
	return &accountsv1.ListSessionsResponse{Sessions: sessions, NextPageToken: next}, nil
}

func (s *Service) DeleteSession(ctx context.Context, req *accountsv1.DeleteSessionRequest) (*accountsv1.DeleteSessionResponse, error) {
	name := req.GetName()
	caller, err := s.authorizeOwner(ctx, "name", sessionPattern, "sessions", name)
	if err != nil {
		return nil, err
	}
	if err := requireWrite(caller); err != nil {
		return nil, err
	}
	err = s.store.Atomic(ctx, func(ctx context.Context) error {
		session, err := s.store.Sessions().Get(ctx, name)
		if err != nil {
			return notFound(err, "session", name, "get session")
		}
		if err := checkEtag(req.GetEtag(), session); err != nil {
			return err
		}
		if err := s.store.Sessions().Delete(ctx, name); err != nil {
			return fmt.Errorf("delete session: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &accountsv1.DeleteSessionResponse{}, nil
}
