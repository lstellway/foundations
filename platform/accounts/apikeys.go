package accounts

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/accounts/storage"
	"github.com/lstellway/foundations/platform/auth"
	"github.com/lstellway/foundations/platform/errs"
	"github.com/lstellway/foundations/platform/pagination"
	"github.com/lstellway/foundations/platform/resname"
	"github.com/lstellway/foundations/platform/validation"
)

const (
	// secretPrefix starts every API key secret, so people and secret
	// scanners can recognize one.
	secretPrefix = "fnd_"
	// lastUseGranularity is how stale an API key's last_use_time may get:
	// recording every use would make every request a write.
	lastUseGranularity = 5 * time.Minute
)

// Authenticate returns the caller an API key secret belongs to. It
// implements auth.Authenticator.
func (s *Service) Authenticate(ctx context.Context, secret string) (auth.Caller, error) {
	invalid := errs.New(errs.Unauthenticated, "invalid API key")
	if !strings.HasPrefix(secret, secretPrefix) {
		return auth.Caller{}, invalid
	}
	key, err := s.store.APIKeys().GetBySecretHash(ctx, hashSecret(secret))
	if errors.Is(err, storage.ErrNotFound) {
		return auth.Caller{}, invalid
	}
	if err != nil {
		return auth.Caller{}, fmt.Errorf("get API key: %w", err)
	}
	now := s.now()
	if exp := key.GetExpireTime(); exp != nil && !now.Before(exp.AsTime()) {
		return auth.Caller{}, errs.New(errs.Unauthenticated, "API key %q has expired", key.GetName())
	}
	user, err := s.store.Users().Get(ctx, storage.Parent(key.GetName(), "apiKeys"))
	if err != nil {
		return auth.Caller{}, fmt.Errorf("get API key owner: %w", err)
	}
	if user.GetState() != accountsv1.User_STATE_ACTIVE {
		return auth.Caller{}, errs.New(errs.Unauthenticated, "user %q is disabled", user.GetName())
	}
	if last := key.GetLastUseTime(); last == nil || now.Sub(last.AsTime()) >= lastUseGranularity {
		err := s.store.APIKeys().SetLastUseTime(ctx, key.GetName(), now)
		if err != nil && !errors.Is(err, storage.ErrNotFound) { // Deleted meanwhile: still valid for this request.
			return auth.Caller{}, fmt.Errorf("record API key use: %w", err)
		}
	}
	return auth.Caller{User: user.GetName(), Credential: key.GetName(), ReadOnly: key.GetReadOnly()}, nil
}

// hashSecret returns the fingerprint of an API key secret that is stored in
// its place. Secrets are long and random, so a fast hash is enough: there
// is nothing to guess.
func hashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func (s *Service) CreateApiKey(ctx context.Context, req *accountsv1.CreateApiKeyRequest) (*accountsv1.CreateApiKeyResponse, error) {
	caller, err := auth.Require(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireWrite(caller); err != nil {
		return nil, err
	}
	parent, err := userName(caller, "parent", req.GetParent())
	if err != nil {
		return nil, err
	}
	if !caller.System && parent != caller.User {
		return nil, errs.New(errs.PermissionDenied, "you can only create API keys for yourself")
	}
	in := req.GetApiKey()
	if in == nil {
		return nil, errs.New(errs.InvalidArgument, "api_key is required")
	}
	now := s.now()
	if exp := in.GetExpireTime(); exp != nil && (exp.CheckValid() != nil || !exp.AsTime().After(now)) {
		return nil, errs.New(errs.InvalidArgument, "expire_time must be in the future")
	}
	id, err := uuid.NewV7() // Time-ordered, so listing by name lists oldest first.
	if err != nil {
		return nil, fmt.Errorf("new API key id: %w", err)
	}
	key := &accountsv1.ApiKey{
		Name:        parent + "/apiKeys/" + id.String(),
		DisplayName: in.GetDisplayName(),
		ReadOnly:    in.GetReadOnly(),
		ExpireTime:  in.GetExpireTime(),
		CreateTime:  timestamppb.New(now),
		Etag:        newEtag(),
	}
	if err := validation.Check("api_key", key); err != nil {
		return nil, err
	}
	secret := secretPrefix + rand.Text()
	err = s.store.APIKeys().Create(ctx, key, hashSecret(secret))
	if errors.Is(err, storage.ErrNotFound) {
		return nil, errs.Wrap(errs.NotFound, err, "user %q not found", parent)
	}
	if err != nil {
		return nil, fmt.Errorf("create API key: %w", err)
	}
	return &accountsv1.CreateApiKeyResponse{ApiKey: key, Secret: secret}, nil
}

func (s *Service) GetApiKey(ctx context.Context, req *accountsv1.GetApiKeyRequest) (*accountsv1.GetApiKeyResponse, error) {
	name := req.GetName()
	if _, err := s.authorizeOwner(ctx, "name", apiKeyPattern, "API keys", name); err != nil {
		return nil, err
	}
	key, err := s.store.APIKeys().Get(ctx, name)
	if err != nil {
		return nil, notFound(err, "API key", name, "get API key")
	}
	return &accountsv1.GetApiKeyResponse{ApiKey: key}, nil
}

func (s *Service) ListApiKeys(ctx context.Context, req *accountsv1.ListApiKeysRequest) (*accountsv1.ListApiKeysResponse, error) {
	caller, err := auth.Require(ctx)
	if err != nil {
		return nil, err
	}
	parent, err := userName(caller, "parent", req.GetParent())
	if err != nil {
		return nil, err
	}
	if err := s.requireSelfOrAdmin(ctx, caller, parent, "API keys"); err != nil {
		return nil, err
	}
	list, err := s.pager.Parse(storage.APIKeySchema, parent, req)
	if err != nil {
		return nil, err
	}
	keys, err := s.store.APIKeys().List(ctx, parent, list.Query)
	if err != nil {
		return nil, fmt.Errorf("list API keys: %w", err)
	}
	keys, next := pagination.Page(list, keys)
	return &accountsv1.ListApiKeysResponse{ApiKeys: keys, NextPageToken: next}, nil
}

func (s *Service) DeleteApiKey(ctx context.Context, req *accountsv1.DeleteApiKeyRequest) (*accountsv1.DeleteApiKeyResponse, error) {
	name := req.GetName()
	caller, err := s.authorizeOwner(ctx, "name", apiKeyPattern, "API keys", name)
	if err != nil {
		return nil, err
	}
	if err := requireWrite(caller); err != nil {
		return nil, err
	}
	err = s.store.Atomic(ctx, func(ctx context.Context) error {
		key, err := s.store.APIKeys().Get(ctx, name)
		if err != nil {
			return notFound(err, "API key", name, "get API key")
		}
		if err := checkEtag(req.GetEtag(), key); err != nil {
			return err
		}
		if err := s.store.APIKeys().Delete(ctx, name); err != nil {
			return fmt.Errorf("delete API key: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &accountsv1.DeleteApiKeyResponse{}, nil
}

// authorizeOwner checks the name of a user's child resource, such as an
// API key, in the request field named field against pattern, and requires
// the caller to be the user or an admin. what names the resource in
// errors, such as "API keys".
func (s *Service) authorizeOwner(ctx context.Context, field, pattern, what, name string) (auth.Caller, error) {
	ids, err := resname.Parse(field, pattern, name)
	if err != nil {
		return auth.Caller{}, err
	}
	caller, err := auth.Require(ctx)
	if err != nil {
		return auth.Caller{}, err
	}
	if err := s.requireSelfOrAdmin(ctx, caller, "users/"+ids[0], what); err != nil {
		return auth.Caller{}, err
	}
	return caller, nil
}

// requireSelfOrAdmin fails unless the caller is user or an admin. what
// names what is being reached, such as "API keys".
func (s *Service) requireSelfOrAdmin(ctx context.Context, caller auth.Caller, user, what string) error {
	if caller.User == user {
		return nil
	}
	admin, err := s.isAdmin(ctx, caller)
	if err != nil {
		return err
	}
	if !admin {
		return errs.New(errs.PermissionDenied, "only %q and admins can see or change these %s", user, what)
	}
	return nil
}
