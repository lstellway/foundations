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
	pmv1 "github.com/lstellway/foundations/gen/pm/v1"
	"github.com/lstellway/foundations/platform/errs"
	"github.com/lstellway/foundations/platform/fieldmask"
	"github.com/lstellway/foundations/platform/pagination"
)

const (
	maxDisplayNameLen = 200
	maxDescriptionLen = 10_000
)

// Projects implements pm.v1.ProjectService.
type Projects struct {
	store storage.Store
	now   func() time.Time
}

func NewProjects(store storage.Store) *Projects {
	return &Projects{store: store, now: time.Now}
}

func (s *Projects) CreateProject(ctx context.Context, req *pmv1.CreateProjectRequest) (*pmv1.CreateProjectResponse, error) {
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
		Name:        "projects/" + id.String(),
		DisplayName: in.GetDisplayName(),
		Description: in.GetDescription(),
		CreateTime:  now,
		UpdateTime:  now,
		Etag:        newEtag(),
	}
	if err := validateProject(project); err != nil {
		return nil, err
	}
	if err := s.store.Projects().Create(ctx, project); err != nil {
		return nil, fmt.Errorf("create project: %w", err)
	}
	return &pmv1.CreateProjectResponse{Project: project}, nil
}

func (s *Projects) GetProject(ctx context.Context, req *pmv1.GetProjectRequest) (*pmv1.GetProjectResponse, error) {
	project, err := getProject(ctx, s.store, "name", req.GetName())
	if err != nil {
		return nil, err
	}
	return &pmv1.GetProjectResponse{Project: project}, nil
}

func (s *Projects) ListProjects(ctx context.Context, req *pmv1.ListProjectsRequest) (*pmv1.ListProjectsResponse, error) {
	size, err := pagination.PageSize(req.GetPageSize())
	if err != nil {
		return nil, err
	}
	after, err := pagination.DecodeToken(req.GetPageToken())
	if err != nil {
		return nil, err
	}
	projects, err := s.store.Projects().List(ctx, after, size+1)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	projects, next := pagination.Page(projects, size, (*pmv1.Project).GetName)
	return &pmv1.ListProjectsResponse{Projects: projects, NextPageToken: next}, nil
}

func (s *Projects) UpdateProject(ctx context.Context, req *pmv1.UpdateProjectRequest) (*pmv1.UpdateProjectResponse, error) {
	in := req.GetProject()
	if in == nil {
		return nil, errs.New(errs.InvalidArgument, "project is required")
	}
	paths, err := fieldmask.Resolve(in, req.GetUpdateMask().GetPaths(), updatableProjectFields)
	if err != nil {
		return nil, err
	}

	var updated *pmv1.Project
	err = s.store.Atomic(ctx, func(tx storage.Store) error {
		project, err := getProject(ctx, tx, "project.name", in.GetName())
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
		if err := tx.Projects().Update(ctx, project); err != nil {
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
	err := s.store.Atomic(ctx, func(tx storage.Store) error {
		project, err := getProject(ctx, tx, "name", req.GetName())
		if err != nil {
			return err
		}
		if err := checkEtag(req.GetEtag(), project); err != nil {
			return err
		}
		if !req.GetForce() {
			issues, err := tx.Issues().List(ctx, storage.IssueQuery{Project: project.GetName(), Limit: 1})
			if err != nil {
				return fmt.Errorf("list issues: %w", err)
			}
			if len(issues) > 0 {
				return errs.New(errs.FailedPrecondition,
					"project %q still has issues; set force to delete them with the project", project.GetName())
			}
		}
		if err := tx.Projects().Delete(ctx, project.GetName()); err != nil {
			return fmt.Errorf("delete project: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &pmv1.DeleteProjectResponse{}, nil
}

// getProject loads a project by resource name, validating the name in the
// request field named field first.
func getProject(ctx context.Context, store storage.Store, field, name string) (*pmv1.Project, error) {
	if err := validateProjectName(field, name); err != nil {
		return nil, err
	}
	project, err := store.Projects().Get(ctx, name)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, errs.Wrap(errs.NotFound, err, "project %q not found", name)
	}
	if err != nil {
		return nil, fmt.Errorf("get project: %w", err)
	}
	return project, nil
}

// validateProjectName checks the project name in the request field named
// field.
func validateProjectName(field, name string) error {
	id, ok := strings.CutPrefix(name, "projects/")
	if !ok || id == "" || strings.Contains(id, "/") {
		return errs.New(errs.InvalidArgument, `%s must look like "projects/{project}", got %q`, field, name)
	}
	return nil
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
