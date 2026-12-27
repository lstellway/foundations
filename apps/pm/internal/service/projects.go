package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/lstellway/foundations/apps/pm/internal/storage"
	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	pmv1 "github.com/lstellway/foundations/gen/pm/v1"
	"github.com/lstellway/foundations/platform/errs"
	"github.com/lstellway/foundations/platform/fieldmask"
	"github.com/lstellway/foundations/platform/listing"
	"github.com/lstellway/foundations/platform/pagination"
)

const (
	maxDisplayNameLen = 200
	maxDescriptionLen = 10_000
)

// Projects implements pm.v1.ProjectService.
type Projects struct {
	store  storage.Store
	access Authorizer
	pager  *pagination.Pager
	now    func() time.Time
}

func NewProjects(store storage.Store, access Authorizer, pager *pagination.Pager) *Projects {
	return &Projects{store: store, access: access, pager: pager, now: time.Now}
}

func (s *Projects) CreateProject(ctx context.Context, req *pmv1.CreateProjectRequest) (*pmv1.CreateProjectResponse, error) {
	parent := req.GetParent()
	if err := parseWorkspaceName("parent", parent); err != nil {
		return nil, err
	}
	in := req.GetProject()
	if in == nil {
		return nil, errs.New(errs.InvalidArgument, "project is required")
	}
	id, err := uuid.NewV7() // Time-ordered, so listing by name lists oldest first.
	if err != nil {
		return nil, fmt.Errorf("new project id: %w", err)
	}
	now := timestamppb.New(s.now())
	project := &pmv1.Project{
		Name:        parent + "/projects/" + id.String(),
		DisplayName: in.GetDisplayName(),
		Description: in.GetDescription(),
		CreateTime:  now,
		UpdateTime:  now,
		Etag:        newEtag(),
	}

	// Checking access in the same unit of work as the write means the
	// workspace cannot be deleted in between, leaving the project behind.
	err = s.store.Atomic(ctx, func(ctx context.Context) error {
		caller, err := s.access.Authorize(ctx, parent, editor)
		if err != nil {
			return err
		}
		project.Creator = caller.User
		if err := validateProject(project); err != nil {
			return err
		}
		if err := s.store.Projects().Create(ctx, project); err != nil {
			return fmt.Errorf("create project: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &pmv1.CreateProjectResponse{Project: project}, nil
}

func (s *Projects) GetProject(ctx context.Context, req *pmv1.GetProjectRequest) (*pmv1.GetProjectResponse, error) {
	if err := s.authorize(ctx, "name", req.GetName(), viewer); err != nil {
		return nil, err
	}
	project, err := getProject(ctx, s.store, req.GetName())
	if err != nil {
		return nil, err
	}
	return &pmv1.GetProjectResponse{Project: project}, nil
}

func (s *Projects) ListProjects(ctx context.Context, req *pmv1.ListProjectsRequest) (*pmv1.ListProjectsResponse, error) {
	parent := req.GetParent()
	if err := parseWorkspaceName("parent", parent); err != nil {
		return nil, err
	}
	caller, err := s.access.Authorize(ctx, parent, viewer)
	if err != nil {
		return nil, err
	}
	list, err := s.pager.Parse(storage.ProjectSchema, parent, req)
	if err != nil {
		return nil, err
	}
	if err := replaceMe(list, "creator", caller); err != nil {
		return nil, err
	}
	projects, err := s.store.Projects().List(ctx, parent, list.Query)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	projects, next := pagination.Page(list, projects)
	return &pmv1.ListProjectsResponse{Projects: projects, NextPageToken: next}, nil
}

func (s *Projects) UpdateProject(ctx context.Context, req *pmv1.UpdateProjectRequest) (*pmv1.UpdateProjectResponse, error) {
	in := req.GetProject()
	if in == nil {
		return nil, errs.New(errs.InvalidArgument, "project is required")
	}
	if err := s.authorize(ctx, "project.name", in.GetName(), editor); err != nil {
		return nil, err
	}
	paths, err := fieldmask.Resolve(in, req.GetUpdateMask().GetPaths(), updatableProjectFields)
	if err != nil {
		return nil, err
	}

	var updated *pmv1.Project
	err = s.store.Atomic(ctx, func(ctx context.Context) error {
		project, err := getProject(ctx, s.store, in.GetName())
		if err != nil {
			return err
		}
		if err := checkEtag(in.GetEtag(), project); err != nil {
			return err
		}
		before := proto.CloneOf(project)
		fieldmask.Apply(project, in, paths)
		if proto.Equal(project, before) {
			updated = project // Nothing changed: keep the etag so others' stay valid.
			return nil
		}
		if err := validateProject(project); err != nil {
			return err
		}
		project.UpdateTime = timestamppb.New(s.now())
		project.Etag = newEtag()
		if err := s.store.Projects().Update(ctx, project); err != nil {
			return fmt.Errorf("update project: %w", err)
		}
		updated = project
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &pmv1.UpdateProjectResponse{Project: updated}, nil
}

func (s *Projects) DeleteProject(ctx context.Context, req *pmv1.DeleteProjectRequest) (*pmv1.DeleteProjectResponse, error) {
	if err := s.authorize(ctx, "name", req.GetName(), editor); err != nil {
		return nil, err
	}
	err := s.store.Atomic(ctx, func(ctx context.Context) error {
		project, err := getProject(ctx, s.store, req.GetName())
		if err != nil {
			return err
		}
		if err := checkEtag(req.GetEtag(), project); err != nil {
			return err
		}
		if !req.GetForce() {
			issues, err := s.store.Issues().List(ctx, project.GetName(), listing.Query{Order: issuesByRank, Limit: 1})
			if err != nil {
				return fmt.Errorf("list issues: %w", err)
			}
			if len(issues) > 0 {
				return errs.New(errs.FailedPrecondition,
					"project %q still has issues; set force to delete them with the project", project.GetName())
			}
		}
		if err := s.store.Projects().Delete(ctx, project.GetName()); err != nil {
			return fmt.Errorf("delete project: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &pmv1.DeleteProjectResponse{}, nil
}

// authorize checks the project name in the request field named field and
// requires the caller to hold the role need in its workspace.
func (s *Projects) authorize(ctx context.Context, field, name string, need accountsv1.Member_Role) error {
	workspace, err := parseProjectName(field, name)
	if err != nil {
		return err
	}
	_, err = s.access.Authorize(ctx, workspace, need)
	return err
}

// getProject loads a project by a resource name that has been checked.
func getProject(ctx context.Context, store storage.Store, name string) (*pmv1.Project, error) {
	project, err := store.Projects().Get(ctx, name)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, errs.Wrap(errs.NotFound, err, "project %q not found", name)
	}
	if err != nil {
		return nil, fmt.Errorf("get project: %w", err)
	}
	return project, nil
}

func validateProject(p *pmv1.Project) error {
	switch {
	case strings.TrimSpace(p.GetDisplayName()) == "":
		return errs.New(errs.InvalidArgument, "display_name is required")
	case utf8.RuneCountInString(p.GetDisplayName()) > maxDisplayNameLen:
		return errs.New(errs.InvalidArgument, "display_name must be at most %d characters", maxDisplayNameLen)
	case utf8.RuneCountInString(p.GetDescription()) > maxDescriptionLen:
		return errs.New(errs.InvalidArgument, "description must be at most %d characters", maxDescriptionLen)
	}
	return nil
}

// updatableProjectFields lists the fields UpdateProject may change.
var updatableProjectFields = []string{"display_name", "description"}
