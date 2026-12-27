// Package service is the pm app's API layer. It implements the methods
// defined in proto/pm/v1 and holds every business rule: validation,
// defaults, resource names, update masks and concurrency checks.
//
// It does not know which protocol is calling it. It reports problems as
// errs.Error values, which each protocol adapter translates.
package service

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/lstellway/foundations/apps/pm/internal/storage"
	pmv1 "github.com/lstellway/foundations/gen/pm/v1"
	"github.com/lstellway/foundations/platform/errs"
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
	project, err := s.get(ctx, s.store, req.GetName())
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
	paths, err := resolveMask(in, req.GetUpdateMask().GetPaths())
	if err != nil {
		return nil, err
	}

	var updated *pmv1.Project
	err = s.store.Atomic(ctx, func(tx storage.Store) error {
		project, err := s.get(ctx, tx, in.GetName())
		if err != nil {
			return err
		}
		if err := checkEtag(in.GetEtag(), project); err != nil {
			return err
		}
		for _, path := range paths {
			switch path {
			case "display_name":
				project.DisplayName = in.GetDisplayName()
			case "description":
				project.Description = in.GetDescription()
			}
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
		project, err := s.get(ctx, tx, req.GetName())
		if err != nil {
			return err
		}
		if err := checkEtag(req.GetEtag(), project); err != nil {
			return err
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

// get loads a project by resource name, validating the name first.
func (s *Projects) get(ctx context.Context, store storage.Store, name string) (*pmv1.Project, error) {
	if err := validateProjectName(name); err != nil {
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

func validateProjectName(name string) error {
	id, ok := strings.CutPrefix(name, "projects/")
	if !ok || id == "" || strings.Contains(id, "/") {
		return errs.New(errs.InvalidArgument, `name must look like "projects/{project}", got %q`, name)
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

// resolveMask turns an update mask into the list of fields to change.
// An empty mask means every non-empty updatable field in the request; "*"
// means all updatable fields, which lets a caller clear fields.
func resolveMask(in *pmv1.Project, paths []string) ([]string, error) {
	switch {
	case len(paths) == 0:
		var set []string
		if in.GetDisplayName() != "" {
			set = append(set, "display_name")
		}
		if in.GetDescription() != "" {
			set = append(set, "description")
		}
		return set, nil
	case slices.Contains(paths, "*"):
		if len(paths) > 1 {
			return nil, errs.New(errs.InvalidArgument, `update_mask "*" cannot be combined with other fields`)
		}
		return updatableProjectFields, nil
	}
	for _, path := range paths {
		if !slices.Contains(updatableProjectFields, path) {
			return nil, errs.New(errs.InvalidArgument, "field %q cannot be updated; updatable fields: %s",
				path, strings.Join(updatableProjectFields, ", "))
		}
	}
	return paths, nil
}

// checkEtag fails if the caller sent an etag that no longer matches.
func checkEtag(etag string, current *pmv1.Project) error {
	if etag != "" && etag != current.GetEtag() {
		return errs.New(errs.Aborted, "project %q was changed by another request; fetch it and retry", current.GetName())
	}
	return nil
}

// newEtag returns a random value; etags are compared, never parsed.
func newEtag() string { return rand.Text() }
