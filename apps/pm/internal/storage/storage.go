// Package storage defines how the pm app persists data.
//
// It knows nothing about the API's rules or about protocols: it saves and
// loads records, and reports ErrNotFound and ErrAlreadyExists. Records are the
// API's proto messages, keyed by resource name; each implementation converts
// them to its own storage format.
//
// Every implementation must pass the suite in package storagetest.
package storage

import (
	"context"
	"errors"
	"strings"

	pmv1 "github.com/lstellway/foundations/gen/pm/v1"
)

var (
	ErrNotFound      = errors.New("storage: not found")
	ErrAlreadyExists = errors.New("storage: already exists")
)

// Store is the entry point to the storage layer.
type Store interface {
	Projects() Projects
	Issues() Issues

	// Atomic runs fn with a Store whose changes are all kept if fn returns
	// nil and all discarded otherwise. Reads inside fn see a consistent
	// view, so read-check-write sequences are safe. Calling Atomic on the
	// Store passed to fn joins the same unit of work.
	Atomic(ctx context.Context, fn func(Store) error) error
}

// Projects stores projects. Methods never retain or modify the messages
// passed to them, and return messages the caller may modify freely.
type Projects interface {
	// Create stores a new project. It returns ErrAlreadyExists if a project
	// with the same name exists.
	Create(ctx context.Context, p *pmv1.Project) error
	// Get returns the project with the given name, or ErrNotFound.
	Get(ctx context.Context, name string) (*pmv1.Project, error)
	// List returns up to limit projects whose names sort after the given
	// name, in name order. An empty after starts at the beginning.
	List(ctx context.Context, after string, limit int) ([]*pmv1.Project, error)
	// Update replaces a stored project, matched by name, keeping its
	// create_time. It returns ErrNotFound if no such project exists.
	Update(ctx context.Context, p *pmv1.Project) error
	// Delete removes a project together with its issues and issue counter,
	// or returns ErrNotFound.
	Delete(ctx context.Context, name string) error
}

// Issues stores issues. An issue's name has the form
// "{project}/issues/{number}", where {project} is the name of the project
// that holds it. Methods never retain or modify the messages passed to them,
// and return messages the caller may modify freely.
type Issues interface {
	// NextNumber increments the project's issue counter, which starts at 0,
	// and returns the new value. It returns ErrNotFound if the project does
	// not exist.
	NextNumber(ctx context.Context, project string) (int64, error)
	// Create stores a new issue. It returns ErrNotFound if the issue's
	// project does not exist, and ErrAlreadyExists if an issue with the
	// same name, or the same rank in the same project, exists.
	Create(ctx context.Context, issue *pmv1.Issue) error
	// Get returns the issue with the given name, or ErrNotFound.
	Get(ctx context.Context, name string) (*pmv1.Issue, error)
	// List returns the issues that match q, in rank order.
	List(ctx context.Context, q IssueQuery) ([]*pmv1.Issue, error)
	// Update replaces a stored issue, matched by name, keeping its
	// create_time. It returns ErrNotFound if no such issue exists, and
	// ErrAlreadyExists if another issue in the project has the same rank.
	Update(ctx context.Context, issue *pmv1.Issue) error
	// Delete removes an issue, or returns ErrNotFound.
	Delete(ctx context.Context, name string) error
}

// IssueQuery selects issues for Issues.List.
type IssueQuery struct {
	// Project is the name of the project whose issues to list. Required.
	Project string
	// Statuses, when not empty, keeps only issues in one of these statuses.
	Statuses []pmv1.Issue_Status
	// Label, when not empty, keeps only issues with this label.
	Label string
	// After, when not empty, keeps only issues ranked after it, or before
	// it when Reverse is set.
	After string
	// Reverse lists the highest rank first.
	Reverse bool
	// Limit is the maximum number of issues to return.
	Limit int
}

// IssueProject returns the name of the project in an issue name, or "" if
// name is not an issue name.
func IssueProject(name string) string {
	i := strings.LastIndex(name, "/issues/")
	if i < 0 {
		return ""
	}
	return name[:i]
}
