// Package service is the pm app's API layer. It implements the methods
// defined in proto/pm/v1 and holds every business rule: who may do what,
// validation, defaults, resource names, update masks, ordering and
// concurrency checks.
//
// It does not know which protocol is calling it. It reports problems as
// errs.Error values, which each protocol adapter translates.
package service

import (
	"context"
	"crypto/rand"
	"fmt"
	"strconv"

	"github.com/lstellway/foundations/apps/pm/internal/storage"
	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/auth"
	"github.com/lstellway/foundations/platform/errs"
	"github.com/lstellway/foundations/platform/listing"
	"github.com/lstellway/foundations/platform/pagination"
	"github.com/lstellway/foundations/platform/resname"
)

// Authorizer decides whether the caller may act in a workspace.
// *accounts.Service implements it.
type Authorizer interface {
	// Authorize returns the caller if they hold at least the role need in
	// workspace, and an errs error otherwise.
	Authorize(ctx context.Context, workspace string, need accountsv1.Member_Role) (auth.Caller, error)
}

// Roles pm's methods need: viewers read, editors change.
const (
	viewer = accountsv1.Member_ROLE_VIEWER
	editor = accountsv1.Member_ROLE_EDITOR
)

// Resource name patterns.
const (
	workspacePattern = "workspaces/{workspace}"
	projectPattern   = "workspaces/{workspace}/projects/{project}"
	issuePattern     = "workspaces/{workspace}/projects/{project}/issues/{number}"
)

// resource is what every API resource has.
type resource interface {
	GetName() string
	GetEtag() string
}

// Orders the service uses internally.
var (
	projectsByName   = storage.ProjectSchema.MustParseOrderBy("name")
	issuesByRank     = storage.IssueSchema.MustParseOrderBy("rank")
	issuesByRankDesc = storage.IssueSchema.MustParseOrderBy("rank desc")
)

// ProjectListHelp and IssueListHelp explain what ListProjects' and
// ListIssues' filter and order_by accept, for protocols that proto comments
// do not reach.
func ProjectListHelp() string { return storage.ProjectSchema.Describe() }
func IssueListHelp() string   { return storage.IssueSchema.Describe() }

// replaceMe makes "users/me", compared with field in l's filter, mean the
// caller.
func replaceMe(l *pagination.List, field string, caller auth.Caller) error {
	filter, err := listing.MapValues(l.Query.Filter, field, func(v listing.Value) (listing.Value, error) {
		return caller.ReplaceMe(v.(string))
	})
	l.Query.Filter = filter
	return err
}

// checkEtag fails if the caller sent an etag that no longer matches.
func checkEtag(etag string, current resource) error {
	if etag != "" && etag != current.GetEtag() {
		return errs.New(errs.Aborted, "%q was changed by another request; fetch it and retry", current.GetName())
	}
	return nil
}

// newEtag returns a random value; etags are compared, never parsed.
func newEtag() string { return rand.Text() }

// parseWorkspaceName checks the workspace name in the request field named
// field.
func parseWorkspaceName(field, name string) error {
	_, err := resname.Parse(field, workspacePattern, name)
	return err
}

// parseProjectName checks the project name in the request field named
// field and returns the name of its workspace.
func parseProjectName(field, name string) (workspace string, err error) {
	ids, err := resname.Parse(field, projectPattern, name)
	if err != nil {
		return "", err
	}
	return "workspaces/" + ids[0], nil
}

// parseIssueName checks the issue name in the request field named field and
// returns the names of its workspace and project.
func parseIssueName(field, name string) (workspace, project string, err error) {
	ids, err := resname.Parse(field, issuePattern, name)
	if err != nil || !validIssueNumber(ids[2]) {
		return "", "", errs.New(errs.InvalidArgument, "%s must look like %q, got %q", field, issuePattern, name)
	}
	workspace = "workspaces/" + ids[0]
	return workspace, workspace + "/projects/" + ids[1], nil
}

// validIssueNumber reports whether s is a positive decimal number in
// canonical form (no sign, no leading zeros).
func validIssueNumber(s string) bool {
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == s
}

// Content tells accounts about the data pm keeps in workspaces, so deleting
// a workspace can delete its projects. It implements accounts.Content.
type Content struct {
	store storage.Store
}

func NewContent(store storage.Store) *Content {
	return &Content{store: store}
}

// HasContent reports whether workspace holds any projects.
func (c *Content) HasContent(ctx context.Context, workspace string) (bool, error) {
	projects, err := c.store.Projects().List(ctx, workspace, listing.Query{Order: projectsByName, Limit: 1})
	if err != nil {
		return false, fmt.Errorf("list projects: %w", err)
	}
	return len(projects) > 0, nil
}

// DeleteContent deletes every project in workspace, and their issues.
func (c *Content) DeleteContent(ctx context.Context, workspace string) error {
	return c.store.Atomic(ctx, func(ctx context.Context) error {
		for {
			projects, err := c.store.Projects().List(ctx, workspace, listing.Query{Order: projectsByName, Limit: 100})
			if err != nil {
				return fmt.Errorf("list projects: %w", err)
			}
			if len(projects) == 0 {
				return nil
			}
			for _, p := range projects {
				if err := c.store.Projects().Delete(ctx, p.GetName()); err != nil {
					return fmt.Errorf("delete project: %w", err)
				}
			}
		}
	})
}
