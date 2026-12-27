package accounts

import (
	"context"
	"errors"
	"fmt"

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
	"github.com/lstellway/foundations/platform/resname"
)

var (
	updatableWorkspaceFields = []string{"display_name"}
	updatableMemberFields    = []string{"role"}
)

const ownerRole = accountsv1.Member_ROLE_OWNER

func (s *Service) CreateWorkspace(ctx context.Context, req *accountsv1.CreateWorkspaceRequest) (*accountsv1.CreateWorkspaceResponse, error) {
	caller, err := auth.Require(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireWrite(caller); err != nil {
		return nil, err
	}
	if err := requireUser(caller, "creating a workspace"); err != nil {
		return nil, err
	}
	in := req.GetWorkspace()
	if in == nil {
		return nil, errs.New(errs.InvalidArgument, "workspace is required")
	}
	if err := validateDisplayName(in.GetDisplayName()); err != nil {
		return nil, err
	}
	var workspace *accountsv1.Workspace
	err = s.store.Atomic(ctx, func(ctx context.Context) error {
		workspace, err = s.createWorkspace(ctx, caller.User, in.GetDisplayName())
		return err
	})
	if err != nil {
		return nil, err
	}
	return &accountsv1.CreateWorkspaceResponse{Workspace: workspace}, nil
}

// createWorkspace creates a workspace owned by owner. Call it inside
// Atomic.
func (s *Service) createWorkspace(ctx context.Context, owner, displayName string) (*accountsv1.Workspace, error) {
	id, err := uuid.NewV7() // Time-ordered, so listing by name lists oldest first.
	if err != nil {
		return nil, fmt.Errorf("new workspace id: %w", err)
	}
	now := timestamppb.New(s.now())
	workspace := &accountsv1.Workspace{
		Name:        "workspaces/" + id.String(),
		DisplayName: displayName,
		CreateTime:  now,
		UpdateTime:  now,
		Etag:        newEtag(),
	}
	if err := s.store.Workspaces().Create(ctx, workspace); err != nil {
		return nil, fmt.Errorf("create workspace: %w", err)
	}
	member := &accountsv1.Member{
		Name:       memberName(workspace.GetName(), owner),
		User:       owner,
		Role:       ownerRole,
		CreateTime: now,
		UpdateTime: now,
		Etag:       newEtag(),
	}
	if err := s.store.Members().Create(ctx, member); err != nil {
		return nil, fmt.Errorf("create owner: %w", err)
	}
	return workspace, nil
}

func (s *Service) GetWorkspace(ctx context.Context, req *accountsv1.GetWorkspaceRequest) (*accountsv1.GetWorkspaceResponse, error) {
	name := req.GetName()
	if err := s.authorizeName(ctx, "name", workspacePattern, name, accountsv1.Member_ROLE_VIEWER); err != nil {
		return nil, err
	}
	workspace, err := s.store.Workspaces().Get(ctx, name)
	if err != nil {
		return nil, notFound(err, "workspace", name, "get workspace")
	}
	return &accountsv1.GetWorkspaceResponse{Workspace: workspace}, nil
}

func (s *Service) ListWorkspaces(ctx context.Context, req *accountsv1.ListWorkspacesRequest) (*accountsv1.ListWorkspacesResponse, error) {
	caller, err := auth.Require(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireUser(caller, "listing workspaces"); err != nil {
		return nil, err
	}
	// The caller's memberships scope the list, as a parent would.
	list, err := s.pager.Parse(storage.WorkspaceSchema, caller.User, req)
	if err != nil {
		return nil, err
	}
	workspaces, err := s.store.Workspaces().ListByMember(ctx, caller.User, list.Query)
	if err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}
	workspaces, next := pagination.Page(list, workspaces)
	return &accountsv1.ListWorkspacesResponse{Workspaces: workspaces, NextPageToken: next}, nil
}

func (s *Service) UpdateWorkspace(ctx context.Context, req *accountsv1.UpdateWorkspaceRequest) (*accountsv1.UpdateWorkspaceResponse, error) {
	in := req.GetWorkspace()
	if in == nil {
		return nil, errs.New(errs.InvalidArgument, "workspace is required")
	}
	if err := s.authorizeName(ctx, "workspace.name", workspacePattern, in.GetName(), ownerRole); err != nil {
		return nil, err
	}
	paths, err := fieldmask.Resolve(in, req.GetUpdateMask().GetPaths(), updatableWorkspaceFields)
	if err != nil {
		return nil, err
	}

	var updated *accountsv1.Workspace
	err = s.store.Atomic(ctx, func(ctx context.Context) error {
		workspace, err := s.store.Workspaces().Get(ctx, in.GetName())
		if err != nil {
			return notFound(err, "workspace", in.GetName(), "get workspace")
		}
		if err := checkEtag(in.GetEtag(), workspace); err != nil {
			return err
		}
		before := proto.CloneOf(workspace)
		fieldmask.Apply(workspace, in, paths)
		if proto.Equal(workspace, before) {
			updated = workspace // Nothing changed: keep the etag so others' stay valid.
			return nil
		}
		if err := validateDisplayName(workspace.GetDisplayName()); err != nil {
			return err
		}
		workspace.UpdateTime = timestamppb.New(s.now())
		workspace.Etag = newEtag()
		if err := s.store.Workspaces().Update(ctx, workspace); err != nil {
			return fmt.Errorf("update workspace: %w", err)
		}
		updated = workspace
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &accountsv1.UpdateWorkspaceResponse{Workspace: updated}, nil
}

func (s *Service) DeleteWorkspace(ctx context.Context, req *accountsv1.DeleteWorkspaceRequest) (*accountsv1.DeleteWorkspaceResponse, error) {
	name := req.GetName()
	if err := s.authorizeName(ctx, "name", workspacePattern, name, ownerRole); err != nil {
		return nil, err
	}
	err := s.store.Atomic(ctx, func(ctx context.Context) error {
		workspace, err := s.store.Workspaces().Get(ctx, name)
		if err != nil {
			return notFound(err, "workspace", name, "get workspace")
		}
		if err := checkEtag(req.GetEtag(), workspace); err != nil {
			return err
		}
		for _, content := range s.content {
			if req.GetForce() {
				if err := content.DeleteContent(ctx, name); err != nil {
					return fmt.Errorf("delete workspace content: %w", err)
				}
				continue
			}
			has, err := content.HasContent(ctx, name)
			if err != nil {
				return fmt.Errorf("check workspace content: %w", err)
			}
			if has {
				return errs.New(errs.FailedPrecondition,
					"workspace %q still holds data; set force to delete it with the workspace", name)
			}
		}
		if err := s.store.Workspaces().Delete(ctx, name); err != nil {
			return fmt.Errorf("delete workspace: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &accountsv1.DeleteWorkspaceResponse{}, nil
}

func (s *Service) CreateMember(ctx context.Context, req *accountsv1.CreateMemberRequest) (*accountsv1.CreateMemberResponse, error) {
	parent := req.GetParent()
	if err := s.authorizeName(ctx, "parent", workspacePattern, parent, ownerRole); err != nil {
		return nil, err
	}
	in := req.GetMember()
	if in == nil {
		return nil, errs.New(errs.InvalidArgument, "member is required")
	}
	if _, err := resname.Parse("member.user", userPattern, in.GetUser()); err != nil {
		return nil, err
	}
	if err := validateRole(in.GetRole()); err != nil {
		return nil, err
	}
	now := timestamppb.New(s.now())
	member := &accountsv1.Member{
		Name:       memberName(parent, in.GetUser()),
		User:       in.GetUser(),
		Role:       in.GetRole(),
		CreateTime: now,
		UpdateTime: now,
		Etag:       newEtag(),
	}
	err := s.store.Atomic(ctx, func(ctx context.Context) error {
		if _, err := s.store.Users().Get(ctx, member.GetUser()); err != nil {
			return notFound(err, "user", member.GetUser(), "get user")
		}
		err := s.store.Members().Create(ctx, member)
		switch {
		case errors.Is(err, storage.ErrAlreadyExists):
			return errs.Wrap(errs.AlreadyExists, err, "%q is already a member of %q", member.GetUser(), parent)
		case errors.Is(err, storage.ErrNotFound):
			return errs.Wrap(errs.NotFound, err, "workspace %q not found", parent)
		case err != nil:
			return fmt.Errorf("create member: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &accountsv1.CreateMemberResponse{Member: member}, nil
}

func (s *Service) GetMember(ctx context.Context, req *accountsv1.GetMemberRequest) (*accountsv1.GetMemberResponse, error) {
	name := req.GetName()
	if err := s.authorizeName(ctx, "name", memberPattern, name, accountsv1.Member_ROLE_VIEWER); err != nil {
		return nil, err
	}
	member, err := s.store.Members().Get(ctx, name)
	if err != nil {
		return nil, notFound(err, "member", name, "get member")
	}
	return &accountsv1.GetMemberResponse{Member: member}, nil
}

func (s *Service) ListMembers(ctx context.Context, req *accountsv1.ListMembersRequest) (*accountsv1.ListMembersResponse, error) {
	parent := req.GetParent()
	if err := s.authorizeName(ctx, "parent", workspacePattern, parent, accountsv1.Member_ROLE_VIEWER); err != nil {
		return nil, err
	}
	caller, err := auth.Require(ctx)
	if err != nil {
		return nil, err
	}
	list, err := s.pager.Parse(storage.MemberSchema, parent, req)
	if err != nil {
		return nil, err
	}
	list.Query.Filter, err = listing.MapValues(list.Query.Filter, "user", func(v listing.Value) (listing.Value, error) {
		return caller.ReplaceMe(v.(string))
	})
	if err != nil {
		return nil, err
	}
	members, err := s.store.Members().List(ctx, parent, list.Query)
	if err != nil {
		return nil, fmt.Errorf("list members: %w", err)
	}
	members, next := pagination.Page(list, members)
	return &accountsv1.ListMembersResponse{Members: members, NextPageToken: next}, nil
}

func (s *Service) UpdateMember(ctx context.Context, req *accountsv1.UpdateMemberRequest) (*accountsv1.UpdateMemberResponse, error) {
	in := req.GetMember()
	if in == nil {
		return nil, errs.New(errs.InvalidArgument, "member is required")
	}
	name := in.GetName()
	if err := s.authorizeName(ctx, "member.name", memberPattern, name, ownerRole); err != nil {
		return nil, err
	}
	paths, err := fieldmask.Resolve(in, req.GetUpdateMask().GetPaths(), updatableMemberFields)
	if err != nil {
		return nil, err
	}

	var updated *accountsv1.Member
	err = s.store.Atomic(ctx, func(ctx context.Context) error {
		member, err := s.store.Members().Get(ctx, name)
		if err != nil {
			return notFound(err, "member", name, "get member")
		}
		if err := checkEtag(in.GetEtag(), member); err != nil {
			return err
		}
		before := proto.CloneOf(member)
		fieldmask.Apply(member, in, paths)
		if proto.Equal(member, before) {
			updated = member // Nothing changed: keep the etag so others' stay valid.
			return nil
		}
		if err := validateRole(member.GetRole()); err != nil {
			return err
		}
		if before.GetRole() == ownerRole && member.GetRole() != ownerRole {
			if err := s.keepAnOwner(ctx, storage.Parent(name, "members")); err != nil {
				return err
			}
		}
		member.UpdateTime = timestamppb.New(s.now())
		member.Etag = newEtag()
		if err := s.store.Members().Update(ctx, member); err != nil {
			return fmt.Errorf("update member: %w", err)
		}
		updated = member
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &accountsv1.UpdateMemberResponse{Member: updated}, nil
}

func (s *Service) DeleteMember(ctx context.Context, req *accountsv1.DeleteMemberRequest) (*accountsv1.DeleteMemberResponse, error) {
	name := req.GetName()
	ids, err := resname.Parse("name", memberPattern, name)
	if err != nil {
		return nil, err
	}
	workspace := "workspaces/" + ids[0]
	caller, err := auth.Require(ctx)
	if err != nil {
		return nil, err
	}
	// Members may leave; only owners may remove others.
	need := ownerRole
	if caller.User == "users/"+ids[1] {
		need = accountsv1.Member_ROLE_VIEWER
		if err := requireWrite(caller); err != nil {
			return nil, err
		}
	}
	if _, err := s.Authorize(ctx, workspace, need); err != nil {
		return nil, err
	}

	err = s.store.Atomic(ctx, func(ctx context.Context) error {
		member, err := s.store.Members().Get(ctx, name)
		if err != nil {
			return notFound(err, "member", name, "get member")
		}
		if err := checkEtag(req.GetEtag(), member); err != nil {
			return err
		}
		if member.GetRole() == ownerRole {
			if err := s.keepAnOwner(ctx, workspace); err != nil {
				return err
			}
		}
		if err := s.store.Members().Delete(ctx, name); err != nil {
			return fmt.Errorf("delete member: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &accountsv1.DeleteMemberResponse{}, nil
}

// keepAnOwner fails if workspace has only one owner, who is about to stop
// being one.
func (s *Service) keepAnOwner(ctx context.Context, workspace string) error {
	n, err := s.store.Members().CountOwners(ctx, workspace)
	if err != nil {
		return fmt.Errorf("count owners: %w", err)
	}
	if n <= 1 {
		return errs.New(errs.FailedPrecondition,
			"this is the last owner of %q; make another member an owner first, or delete the workspace", workspace)
	}
	return nil
}

// authorizeName checks the resource name in the request field named field
// against pattern, whose first segment is a workspace, and requires the
// caller to hold the role need in that workspace.
func (s *Service) authorizeName(ctx context.Context, field, pattern, name string, need accountsv1.Member_Role) error {
	ids, err := resname.Parse(field, pattern, name)
	if err != nil {
		return err
	}
	_, err = s.Authorize(ctx, "workspaces/"+ids[0], need)
	return err
}

func validateRole(r accountsv1.Member_Role) error {
	if _, ok := accountsv1.Member_Role_name[int32(r)]; !ok || r == accountsv1.Member_ROLE_UNSPECIFIED {
		return errs.New(errs.InvalidArgument, "role must be ROLE_VIEWER, ROLE_EDITOR or ROLE_OWNER")
	}
	return nil
}
