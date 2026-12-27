package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/lstellway/foundations/apps/pm/internal/storage"
	pmv1 "github.com/lstellway/foundations/gen/pm/v1"
	"github.com/lstellway/foundations/platform/errs"
	"github.com/lstellway/foundations/platform/fieldmask"
	"github.com/lstellway/foundations/platform/pagination"
	"github.com/lstellway/foundations/platform/rank"
)

const (
	maxTitleLen            = 500
	maxIssueDescriptionLen = 50_000
	maxLabels              = 20
	maxLabelLen            = 50
)

// updatableIssueFields lists the fields UpdateIssue may change.
var updatableIssueFields = []string{"title", "description", "status", "priority", "due_date", "labels"}

// Issues implements pm.v1.IssueService.
type Issues struct {
	store storage.Store
	now   func() time.Time
}

func NewIssues(store storage.Store) *Issues {
	return &Issues{store: store, now: time.Now}
}

func (s *Issues) CreateIssue(ctx context.Context, req *pmv1.CreateIssueRequest) (*pmv1.CreateIssueResponse, error) {
	parent := req.GetParent()
	if err := validateProjectName("parent", parent); err != nil {
		return nil, err
	}
	in := req.GetIssue()
	if in == nil {
		return nil, errs.New(errs.InvalidArgument, "issue is required")
	}
	now := timestamppb.New(s.now())
	issue := &pmv1.Issue{
		Title:       in.GetTitle(),
		Description: in.GetDescription(),
		Status:      cmp.Or(in.GetStatus(), pmv1.Issue_STATUS_BACKLOG),
		Priority:    in.GetPriority(),
		DueDate:     in.GetDueDate(),
		Labels:      slices.Clone(in.GetLabels()),
		CreateTime:  now,
		UpdateTime:  now,
		Etag:        newEtag(),
	}
	if err := validateIssue(issue); err != nil {
		return nil, err
	}

	err := s.store.Atomic(ctx, func(tx storage.Store) error {
		if _, err := getProject(ctx, tx, "parent", parent); err != nil {
			return err
		}
		n, err := tx.Issues().NextNumber(ctx, parent)
		if err != nil {
			return fmt.Errorf("next issue number: %w", err)
		}
		// New issues go to the bottom of the order.
		last, err := tx.Issues().List(ctx, storage.IssueQuery{Project: parent, Reverse: true, Limit: 1})
		if err != nil {
			return fmt.Errorf("list issues: %w", err)
		}
		lastRank := ""
		if len(last) > 0 {
			lastRank = last[0].GetRank()
		}
		if issue.Rank, err = rank.Between(lastRank, ""); err != nil {
			return err
		}
		issue.Name = fmt.Sprintf("%s/issues/%d", parent, n)
		if err := tx.Issues().Create(ctx, issue); err != nil {
			return fmt.Errorf("create issue: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &pmv1.CreateIssueResponse{Issue: issue}, nil
}

func (s *Issues) GetIssue(ctx context.Context, req *pmv1.GetIssueRequest) (*pmv1.GetIssueResponse, error) {
	issue, err := getIssue(ctx, s.store, "name", req.GetName())
	if err != nil {
		return nil, err
	}
	return &pmv1.GetIssueResponse{Issue: issue}, nil
}

func (s *Issues) ListIssues(ctx context.Context, req *pmv1.ListIssuesRequest) (*pmv1.ListIssuesResponse, error) {
	parent := req.GetParent()
	if err := validateProjectName("parent", parent); err != nil {
		return nil, err
	}
	for _, status := range req.GetStatuses() {
		if status == pmv1.Issue_STATUS_UNSPECIFIED {
			return nil, errs.New(errs.InvalidArgument, "statuses must not contain STATUS_UNSPECIFIED")
		}
		if err := validateStatus("statuses", status); err != nil {
			return nil, err
		}
	}
	size, err := pagination.PageSize(req.GetPageSize())
	if err != nil {
		return nil, err
	}
	after, err := pagination.DecodeToken(req.GetPageToken())
	if err != nil {
		return nil, err
	}

	// An unknown project is an error, not an empty list.
	if _, err := getProject(ctx, s.store, "parent", parent); err != nil {
		return nil, err
	}
	issues, err := s.store.Issues().List(ctx, storage.IssueQuery{
		Project:  parent,
		Statuses: req.GetStatuses(),
		Label:    req.GetLabel(),
		After:    after,
		Limit:    size + 1,
	})
	if err != nil {
		return nil, fmt.Errorf("list issues: %w", err)
	}
	issues, next := pagination.Page(issues, size, (*pmv1.Issue).GetRank)
	return &pmv1.ListIssuesResponse{Issues: issues, NextPageToken: next}, nil
}

func (s *Issues) UpdateIssue(ctx context.Context, req *pmv1.UpdateIssueRequest) (*pmv1.UpdateIssueResponse, error) {
	in := req.GetIssue()
	if in == nil {
		return nil, errs.New(errs.InvalidArgument, "issue is required")
	}
	paths, err := fieldmask.Resolve(in, req.GetUpdateMask().GetPaths(), updatableIssueFields)
	if err != nil {
		return nil, err
	}

	var updated *pmv1.Issue
	err = s.store.Atomic(ctx, func(tx storage.Store) error {
		issue, err := getIssue(ctx, tx, "issue.name", in.GetName())
		if err != nil {
			return err
		}
		if err := checkEtag(in.GetEtag(), issue); err != nil {
			return err
		}
		before := proto.CloneOf(issue)
		fieldmask.Apply(issue, in, paths)
		if proto.Equal(issue, before) {
			updated = issue // Nothing changed: keep the etag so others' stay valid.
			return nil
		}
		if err := validateIssue(issue); err != nil {
			return err
		}
		if err := s.save(ctx, tx, issue); err != nil {
			return err
		}
		updated = issue
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &pmv1.UpdateIssueResponse{Issue: updated}, nil
}

func (s *Issues) MoveIssue(ctx context.Context, req *pmv1.MoveIssueRequest) (*pmv1.MoveIssueResponse, error) {
	project, err := parseIssueName("name", req.GetName())
	if err != nil {
		return nil, err
	}
	var field, anchorName string
	switch p := req.GetPosition().(type) {
	case *pmv1.MoveIssueRequest_Before:
		field, anchorName = "before", p.Before
	case *pmv1.MoveIssueRequest_After:
		field, anchorName = "after", p.After
	default:
		return nil, errs.New(errs.InvalidArgument, "one of before or after is required")
	}
	anchorProject, err := parseIssueName(field, anchorName)
	if err != nil {
		return nil, err
	}
	switch {
	case anchorProject != project:
		return nil, errs.New(errs.InvalidArgument, "%s must be an issue in %q", field, project)
	case anchorName == req.GetName():
		return nil, errs.New(errs.InvalidArgument, "an issue cannot be moved %s itself", field)
	}
	before := field == "before"

	var moved *pmv1.Issue
	err = s.store.Atomic(ctx, func(tx storage.Store) error {
		issue, err := getIssue(ctx, tx, "name", req.GetName())
		if err != nil {
			return err
		}
		if err := checkEtag(req.GetEtag(), issue); err != nil {
			return err
		}
		anchor, err := getIssue(ctx, tx, field, anchorName)
		if err != nil {
			return err
		}

		// Find the anchor's neighbor on the side the issue is moving to,
		// skipping the issue itself if it is already there.
		near, err := tx.Issues().List(ctx, storage.IssueQuery{
			Project: project, After: anchor.GetRank(), Reverse: before, Limit: 2,
		})
		if err != nil {
			return fmt.Errorf("list issues: %w", err)
		}
		neighbor := ""
		for _, n := range near {
			if n.GetName() != issue.GetName() {
				neighbor = n.GetRank()
				break
			}
		}
		if before {
			issue.Rank, err = rank.Between(neighbor, anchor.GetRank())
		} else {
			issue.Rank, err = rank.Between(anchor.GetRank(), neighbor)
		}
		if err != nil {
			return err
		}
		if err := s.save(ctx, tx, issue); err != nil {
			return err
		}
		moved = issue
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &pmv1.MoveIssueResponse{Issue: moved}, nil
}

func (s *Issues) DeleteIssue(ctx context.Context, req *pmv1.DeleteIssueRequest) (*pmv1.DeleteIssueResponse, error) {
	err := s.store.Atomic(ctx, func(tx storage.Store) error {
		issue, err := getIssue(ctx, tx, "name", req.GetName())
		if err != nil {
			return err
		}
		if err := checkEtag(req.GetEtag(), issue); err != nil {
			return err
		}
		if err := tx.Issues().Delete(ctx, issue.GetName()); err != nil {
			return fmt.Errorf("delete issue: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &pmv1.DeleteIssueResponse{}, nil
}

// save stores a changed issue with a new update_time and etag.
func (s *Issues) save(ctx context.Context, tx storage.Store, issue *pmv1.Issue) error {
	issue.UpdateTime = timestamppb.New(s.now())
	issue.Etag = newEtag()
	if err := tx.Issues().Update(ctx, issue); err != nil {
		return fmt.Errorf("update issue: %w", err)
	}
	return nil
}

// getIssue loads an issue by the resource name in the request field named
// field, validating the name first.
func getIssue(ctx context.Context, store storage.Store, field, name string) (*pmv1.Issue, error) {
	if _, err := parseIssueName(field, name); err != nil {
		return nil, err
	}
	issue, err := store.Issues().Get(ctx, name)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, errs.Wrap(errs.NotFound, err, "issue %q not found", name)
	}
	if err != nil {
		return nil, fmt.Errorf("get issue: %w", err)
	}
	return issue, nil
}

// parseIssueName checks an issue name in the request field named field and
// returns the name of its project.
func parseIssueName(field, name string) (project string, err error) {
	project, number, ok := strings.Cut(name, "/issues/")
	if !ok || validateProjectName(field, project) != nil || !validIssueNumber(number) {
		return "", errs.New(errs.InvalidArgument, `%s must look like "projects/{project}/issues/{number}", got %q`, field, name)
	}
	return project, nil
}

// validIssueNumber reports whether s is a positive decimal number in
// canonical form (no sign, no leading zeros).
func validIssueNumber(s string) bool {
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == s
}

func validateIssue(i *pmv1.Issue) error {
	switch {
	case strings.TrimSpace(i.GetTitle()) == "":
		return errs.New(errs.InvalidArgument, "title is required")
	case utf8.RuneCountInString(i.GetTitle()) > maxTitleLen:
		return errs.New(errs.InvalidArgument, "title must be at most %d characters", maxTitleLen)
	case utf8.RuneCountInString(i.GetDescription()) > maxIssueDescriptionLen:
		return errs.New(errs.InvalidArgument, "description must be at most %d characters", maxIssueDescriptionLen)
	}
	if err := validateStatus("status", i.GetStatus()); err != nil {
		return err
	}
	if _, ok := pmv1.Issue_Priority_name[int32(i.GetPriority())]; !ok {
		return errs.New(errs.InvalidArgument, "priority %d is not a known priority", i.GetPriority())
	}
	if d := i.GetDueDate(); d != "" {
		if _, err := time.Parse(time.DateOnly, d); err != nil {
			return errs.New(errs.InvalidArgument, `due_date must be a date like "2026-12-31", got %q`, d)
		}
	}
	return validateLabels(i.GetLabels())
}

func validateStatus(field string, s pmv1.Issue_Status) error {
	if s == pmv1.Issue_STATUS_UNSPECIFIED {
		return errs.New(errs.InvalidArgument, "%s is required", field)
	}
	if _, ok := pmv1.Issue_Status_name[int32(s)]; !ok {
		return errs.New(errs.InvalidArgument, "%s %d is not a known status", field, s)
	}
	return nil
}

func validateLabels(labels []string) error {
	if len(labels) > maxLabels {
		return errs.New(errs.InvalidArgument, "an issue can have at most %d labels", maxLabels)
	}
	for i, label := range labels {
		switch {
		case label == "":
			return errs.New(errs.InvalidArgument, "labels must not be empty")
		case strings.TrimSpace(label) != label:
			return errs.New(errs.InvalidArgument, "label %q must not start or end with spaces", label)
		case utf8.RuneCountInString(label) > maxLabelLen:
			return errs.New(errs.InvalidArgument, "labels must be at most %d characters", maxLabelLen)
		case slices.Contains(labels[:i], label):
			return errs.New(errs.InvalidArgument, "label %q appears more than once", label)
		}
	}
	return nil
}
