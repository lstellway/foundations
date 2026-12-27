package accounts

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"slices"
	"strings"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/accounts/storage"
	"github.com/lstellway/foundations/platform/auth"
	"github.com/lstellway/foundations/platform/errs"
	"github.com/lstellway/foundations/platform/fieldmask"
	"github.com/lstellway/foundations/platform/listing"
	"github.com/lstellway/foundations/platform/pagination"
)

const maxEmailLen = 254

// updatableUserFields lists the fields UpdateUser may change, and
// selfUpdatableUserFields those users may change on themselves.
var (
	updatableUserFields     = []string{"display_name", "email", "admin"}
	selfUpdatableUserFields = []string{"display_name"}
)

// personalWorkspaceName is the display name of the workspace every user
// gets when they are created.
const personalWorkspaceName = "Personal"

func (s *Service) GetUser(ctx context.Context, req *accountsv1.GetUserRequest) (*accountsv1.GetUserResponse, error) {
	caller, err := auth.Require(ctx)
	if err != nil {
		return nil, err
	}
	name, err := userName(caller, "name", req.GetName())
	if err != nil {
		return nil, err
	}
	user, err := s.store.Users().Get(ctx, name)
	if err != nil {
		return nil, notFound(err, "user", name, "get user")
	}
	if name != caller.User {
		admin, err := s.isAdmin(ctx, caller)
		if err != nil {
			return nil, err
		}
		if !admin {
			// Others see who someone is, not how to reach them or what
			// they may do.
			user = &accountsv1.User{Name: user.GetName(), DisplayName: user.GetDisplayName()}
		}
	}
	return &accountsv1.GetUserResponse{User: user}, nil
}

func (s *Service) ListUsers(ctx context.Context, req *accountsv1.ListUsersRequest) (*accountsv1.ListUsersResponse, error) {
	caller, err := auth.Require(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.requireAdmin(ctx, caller); err != nil {
		return nil, err
	}
	list, err := s.pager.Parse(storage.UserSchema, "", req)
	if err != nil {
		return nil, err
	}
	// Emails are stored in lower case, so compare them that way.
	list.Query.Filter, err = listing.MapValues(list.Query.Filter, "email", func(v listing.Value) (listing.Value, error) {
		return normalizeEmail(v.(string)), nil
	})
	if err != nil {
		return nil, err
	}
	users, err := s.store.Users().List(ctx, list.Query)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	users, next := pagination.Page(list, users)
	return &accountsv1.ListUsersResponse{Users: users, NextPageToken: next}, nil
}

func (s *Service) CreateUser(ctx context.Context, req *accountsv1.CreateUserRequest) (*accountsv1.CreateUserResponse, error) {
	caller, err := auth.Require(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireWrite(caller); err != nil {
		return nil, err
	}
	if err := s.requireAdmin(ctx, caller); err != nil {
		return nil, err
	}
	in := req.GetUser()
	if in == nil {
		return nil, errs.New(errs.InvalidArgument, "user is required")
	}
	userID, err := uuid.NewV7() // Time-ordered, so listing by name lists oldest first.
	if err != nil {
		return nil, fmt.Errorf("new user id: %w", err)
	}
	now := timestamppb.New(s.now())
	user := &accountsv1.User{
		Name:        "users/" + userID.String(),
		DisplayName: in.GetDisplayName(),
		Email:       normalizeEmail(in.GetEmail()),
		Admin:       in.GetAdmin(),
		State:       accountsv1.User_STATE_ACTIVE,
		CreateTime:  now,
		UpdateTime:  now,
		Etag:        newEtag(),
	}
	if err := validateUser(user); err != nil {
		return nil, err
	}

	err = s.store.Atomic(ctx, func(ctx context.Context) error {
		err := s.store.Users().Create(ctx, user)
		if errors.Is(err, storage.ErrAlreadyExists) {
			return errs.Wrap(errs.AlreadyExists, err, "a user with the email %q already exists", user.GetEmail())
		}
		if err != nil {
			return fmt.Errorf("create user: %w", err)
		}
		_, err = s.createWorkspace(ctx, user.GetName(), personalWorkspaceName)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &accountsv1.CreateUserResponse{User: user}, nil
}

func (s *Service) UpdateUser(ctx context.Context, req *accountsv1.UpdateUserRequest) (*accountsv1.UpdateUserResponse, error) {
	caller, err := auth.Require(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireWrite(caller); err != nil {
		return nil, err
	}
	in := req.GetUser()
	if in == nil {
		return nil, errs.New(errs.InvalidArgument, "user is required")
	}
	name, err := userName(caller, "user.name", in.GetName())
	if err != nil {
		return nil, err
	}
	paths, err := fieldmask.Resolve(in, req.GetUpdateMask().GetPaths(), updatableUserFields)
	if err != nil {
		return nil, err
	}
	admin, err := s.isAdmin(ctx, caller)
	if err != nil {
		return nil, err
	}
	if !admin {
		if name != caller.User {
			return nil, errs.New(errs.PermissionDenied, "only admins can change other users")
		}
		for _, path := range paths {
			if !slices.Contains(selfUpdatableUserFields, path) {
				return nil, errs.New(errs.PermissionDenied, "only admins can change %s", path)
			}
		}
	}

	var updated *accountsv1.User
	err = s.store.Atomic(ctx, func(ctx context.Context) error {
		user, err := s.store.Users().Get(ctx, name)
		if err != nil {
			return notFound(err, "user", name, "get user")
		}
		if err := checkEtag(in.GetEtag(), user); err != nil {
			return err
		}
		before := proto.CloneOf(user)
		fieldmask.Apply(user, in, paths)
		user.Name = name // in may say "users/me".
		user.Email = normalizeEmail(user.GetEmail())
		if proto.Equal(user, before) {
			updated = user // Nothing changed: keep the etag so others' stay valid.
			return nil
		}
		if err := validateUser(user); err != nil {
			return err
		}
		if isActiveAdmin(before) && !isActiveAdmin(user) {
			n, err := s.store.Users().CountActiveAdmins(ctx)
			if err != nil {
				return fmt.Errorf("count admins: %w", err)
			}
			if n <= 1 {
				return errs.New(errs.FailedPrecondition, "%q is the last active admin; make another user an admin first", name)
			}
		}
		user.UpdateTime = timestamppb.New(s.now())
		user.Etag = newEtag()
		err = s.store.Users().Update(ctx, user)
		if errors.Is(err, storage.ErrAlreadyExists) {
			return errs.Wrap(errs.AlreadyExists, err, "a user with the email %q already exists", user.GetEmail())
		}
		if err != nil {
			return fmt.Errorf("update user: %w", err)
		}
		updated = user
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &accountsv1.UpdateUserResponse{User: updated}, nil
}

func (s *Service) DisableUser(ctx context.Context, req *accountsv1.DisableUserRequest) (*accountsv1.DisableUserResponse, error) {
	user, err := s.setUserState(ctx, req.GetName(), req.GetEtag(), accountsv1.User_STATE_DISABLED)
	if err != nil {
		return nil, err
	}
	return &accountsv1.DisableUserResponse{User: user}, nil
}

func (s *Service) EnableUser(ctx context.Context, req *accountsv1.EnableUserRequest) (*accountsv1.EnableUserResponse, error) {
	user, err := s.setUserState(ctx, req.GetName(), req.GetEtag(), accountsv1.User_STATE_ACTIVE)
	if err != nil {
		return nil, err
	}
	return &accountsv1.EnableUserResponse{User: user}, nil
}

// setUserState moves a user to state, for DisableUser and EnableUser.
func (s *Service) setUserState(ctx context.Context, name, etag string, state accountsv1.User_State) (*accountsv1.User, error) {
	caller, err := auth.Require(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireWrite(caller); err != nil {
		return nil, err
	}
	if err := s.requireAdmin(ctx, caller); err != nil {
		return nil, err
	}
	name, err = userName(caller, "name", name)
	if err != nil {
		return nil, err
	}
	var updated *accountsv1.User
	err = s.store.Atomic(ctx, func(ctx context.Context) error {
		user, err := s.store.Users().Get(ctx, name)
		if err != nil {
			return notFound(err, "user", name, "get user")
		}
		if err := checkEtag(etag, user); err != nil {
			return err
		}
		if user.GetState() == state {
			updated = user // Already there: keep the etag so others' stay valid.
			return nil
		}
		if isActiveAdmin(user) {
			n, err := s.store.Users().CountActiveAdmins(ctx)
			if err != nil {
				return fmt.Errorf("count admins: %w", err)
			}
			if n <= 1 {
				return errs.New(errs.FailedPrecondition, "%q is the last active admin; make another user an admin first", name)
			}
		}
		user.State = state
		user.UpdateTime = timestamppb.New(s.now())
		user.Etag = newEtag()
		if err := s.store.Users().Update(ctx, user); err != nil {
			return fmt.Errorf("update user: %w", err)
		}
		updated = user
		return nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func isActiveAdmin(u *accountsv1.User) bool {
	return u.GetAdmin() && u.GetState() == accountsv1.User_STATE_ACTIVE
}

// normalizeEmail returns email in the form it is stored and compared in.
func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// validateEmail checks a normalized email address.
func validateEmail(email string) error {
	if email == "" {
		return errs.New(errs.InvalidArgument, "email is required")
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || len(email) > maxEmailLen {
		return errs.New(errs.InvalidArgument, "email must be a plain address like \"name@example.com\", got %q", email)
	}
	return nil
}

func validateUser(u *accountsv1.User) error {
	if err := validateDisplayName(u.GetDisplayName()); err != nil {
		return err
	}
	if err := validateEmail(u.GetEmail()); err != nil {
		return err
	}
	return nil
}
