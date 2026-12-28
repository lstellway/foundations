// Package accounts is the users, workspaces, API keys and sessions that
// every app shares, as an API layer: it implements the methods defined in
// proto/accounts/v1 and holds their business rules, including signing in.
//
// Apps embed it. Each app serves its UserService, WorkspaceService,
// ApiKeyService and SessionService next to its own services, authenticates
// requests with Service.Authenticate (API keys) and
// Service.AuthenticateSession (session cookies), and checks every request
// against the caller's role in a workspace with Service.Authorize. An app
// keeps its data in workspaces and tells accounts about it through Content,
// so deleting a workspace can delete the app's data with it.
//
// Like every API layer, it does not know which protocol is calling it, and
// reports problems as errs.Error values.
package accounts

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/gen/accounts/v1/accountsv1connect"
	"github.com/lstellway/foundations/platform/accounts/storage"
	"github.com/lstellway/foundations/platform/auth"
	"github.com/lstellway/foundations/platform/errs"
	"github.com/lstellway/foundations/platform/pagination"
	"github.com/lstellway/foundations/platform/resname"
)

// Resource name patterns.
const (
	userPattern      = "users/{user}"
	workspacePattern = "workspaces/{workspace}"
	memberPattern    = "workspaces/{workspace}/members/{user}"
	apiKeyPattern    = "users/{user}/apiKeys/{api_key}"
	sessionPattern   = "users/{user}/sessions/{session}"
)

// Content is data an app keeps in workspaces. DeleteWorkspace asks each
// Content whether a workspace still holds any, and with force deletes it,
// in the same unit of work as the workspace. That is why the app's store
// must share the accounts store's database.
type Content interface {
	// HasContent reports whether workspace holds any of the app's data.
	HasContent(ctx context.Context, workspace string) (bool, error)
	// DeleteContent deletes all of the app's data in workspace.
	DeleteContent(ctx context.Context, workspace string) error
}

// Service implements accounts.v1.UserService, WorkspaceService and
// ApiKeyService, and authenticates and authorizes requests for the app's
// own services.
type Service struct {
	store   storage.Store
	pager   *pagination.Pager
	cfg     Config
	content []Content
	now     func() time.Time
	hasher  *hasher
	limits  *limiter

	setupMu   sync.Mutex
	setupHash []byte // SHA-256 of the setup secret; nil when there is none.
}

// New returns a Service on store that pages lists with pager and signs
// people in as cfg says. content is the data the app keeps in workspaces.
func New(store storage.Store, pager *pagination.Pager, cfg Config, content ...Content) *Service {
	return &Service{
		store:   store,
		pager:   pager,
		cfg:     cfg,
		content: content,
		now:     time.Now,
		hasher:  newHasher(defaultArgon),
		limits:  newLimiter(),
	}
}

// WorkspaceListHelp and MemberListHelp explain what ListWorkspaces' and
// ListMembers' filter and order_by accept, for protocols that proto comments
// do not reach.
func WorkspaceListHelp() string { return storage.WorkspaceSchema.Describe() }
func MemberListHelp() string    { return storage.MemberSchema.Describe() }

// Authorize returns the caller if they hold at least the role need in
// workspace, which is a name like "workspaces/{workspace}". It fails with
// errs.Unauthenticated if the request has no valid credentials, and with
// errs.PermissionDenied if the caller lacks the role, whether or not the
// workspace exists. Any role above ROLE_VIEWER needs a credential that is
// not read-only.
func (s *Service) Authorize(ctx context.Context, workspace string, need accountsv1.Member_Role) (auth.Caller, error) {
	caller, err := auth.Require(ctx)
	if err != nil {
		return auth.Caller{}, err
	}
	if need > accountsv1.Member_ROLE_VIEWER {
		if err := requireWrite(caller); err != nil {
			return auth.Caller{}, err
		}
	}
	if caller.System {
		return caller, nil
	}
	if _, err := resname.Parse("workspace", workspacePattern, workspace); err != nil {
		return auth.Caller{}, err
	}
	member, err := s.store.Members().Get(ctx, memberName(workspace, caller.User))
	if errors.Is(err, storage.ErrNotFound) {
		return auth.Caller{}, errs.New(errs.PermissionDenied,
			"you are not a member of workspace %q, or it does not exist", workspace)
	}
	if err != nil {
		return auth.Caller{}, fmt.Errorf("get member: %w", err)
	}
	if member.GetRole() < need {
		return auth.Caller{}, errs.New(errs.PermissionDenied,
			"this needs the %s role in %q; you are a %s", roleName(need), workspace, roleName(member.GetRole()))
	}
	return caller, nil
}

// memberName returns the name of user's membership in workspace.
func memberName(workspace, user string) string {
	return workspace + "/members/" + strings.TrimPrefix(user, "users/")
}

func roleName(r accountsv1.Member_Role) string {
	return strings.ToLower(strings.TrimPrefix(r.String(), "ROLE_"))
}

// requireWrite fails if the caller's credential may only read.
func requireWrite(caller auth.Caller) error {
	if caller.ReadOnly {
		return errs.New(errs.PermissionDenied, "this API key is read-only")
	}
	return nil
}

// requireUser fails for callers that are not a user.
func requireUser(caller auth.Caller, action string) error {
	if caller.User == "" {
		return errs.New(errs.FailedPrecondition, "%s needs a user's credentials", action)
	}
	return nil
}

// isAdmin reports whether the caller may manage users.
func (s *Service) isAdmin(ctx context.Context, caller auth.Caller) (bool, error) {
	if caller.System {
		return true, nil
	}
	user, err := s.store.Users().Get(ctx, caller.User)
	if err != nil {
		return false, fmt.Errorf("get caller: %w", err)
	}
	return user.GetAdmin(), nil
}

// requireAdmin fails unless the caller may manage users.
func (s *Service) requireAdmin(ctx context.Context, caller auth.Caller) error {
	admin, err := s.isAdmin(ctx, caller)
	if err != nil {
		return err
	}
	if !admin {
		return errs.New(errs.PermissionDenied, "only admins can do this")
	}
	return nil
}

// userName validates the user name in the request field named field and
// resolves "users/me" to the caller.
func userName(caller auth.Caller, field, name string) (string, error) {
	if name == "users/me" {
		if err := requireUser(caller, `"users/me"`); err != nil {
			return "", err
		}
		return caller.User, nil
	}
	if _, err := resname.Parse(field, userPattern, name); err != nil {
		return "", err
	}
	return name, nil
}

// checkEtag fails if the caller sent an etag that no longer matches.
func checkEtag(etag string, current interface {
	GetName() string
	GetEtag() string
}) error {
	if etag != "" && etag != current.GetEtag() {
		return errs.New(errs.Aborted, "%q was changed by another request; fetch it and retry", current.GetName())
	}
	return nil
}

// newEtag returns a random value; etags are compared, never parsed.
func newEtag() string { return rand.Text() }

// notFound turns storage.ErrNotFound into an errs.NotFound error about
// name, and wraps other errors with op.
func notFound(err error, kind, name, op string) error {
	if errors.Is(err, storage.ErrNotFound) {
		return errs.Wrap(errs.NotFound, err, "%s %q not found", kind, name)
	}
	return fmt.Errorf("%s: %w", op, err)
}

// Compile-time checks that Service implements the generated API and
// authenticates requests.
var (
	_ accountsv1connect.UserServiceHandler      = (*Service)(nil)
	_ accountsv1connect.WorkspaceServiceHandler = (*Service)(nil)
	_ accountsv1connect.ApiKeyServiceHandler    = (*Service)(nil)
	_ accountsv1connect.SessionServiceHandler   = (*Service)(nil)
	_ auth.Authenticator                        = (*Service)(nil)
)
