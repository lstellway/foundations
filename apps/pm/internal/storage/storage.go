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
	"github.com/lstellway/foundations/platform/listing"
)

var (
	ErrNotFound      = errors.New("storage: not found")
	ErrAlreadyExists = errors.New("storage: already exists")
)

// Store is the entry point to the storage layer. It shares its database
// with the accounts store, so units of work span both.
type Store interface {
	Projects() Projects
	Issues() Issues

	// Atomic runs fn as one unit of work: its changes are all kept if fn
	// returns nil and all discarded otherwise, and reads inside it see a
	// consistent view, so read-check-write sequences are safe. Store
	// methods take part when called with the context passed to fn, as do
	// the methods of every other store on the same database. Calling
	// Atomic with that context joins the same unit of work.
	Atomic(ctx context.Context, fn func(ctx context.Context) error) error
}

// Projects stores projects. A project's name has the form
// "{workspace}/projects/{project}", where {workspace} is the name of the
// workspace that holds it. Methods never retain or modify the messages
// passed to them, and return messages the caller may modify freely.
type Projects interface {
	// Create stores a new project. It returns ErrAlreadyExists if a project
	// with the same name exists.
	Create(ctx context.Context, p *pmv1.Project) error
	// Get returns the project with the given name, or ErrNotFound.
	Get(ctx context.Context, name string) (*pmv1.Project, error)
	// List returns the projects in workspace that q selects. q is parsed
	// against ProjectSchema.
	List(ctx context.Context, workspace string, q listing.Query) ([]*pmv1.Project, error)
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
	// List returns the issues in project that q selects. q is parsed
	// against IssueSchema.
	List(ctx context.Context, project string, q listing.Query) ([]*pmv1.Issue, error)
	// Update replaces a stored issue, matched by name, keeping its
	// create_time. It returns ErrNotFound if no such issue exists, and
	// ErrAlreadyExists if another issue in the project has the same rank.
	Update(ctx context.Context, issue *pmv1.Issue) error
	// Delete removes an issue, or returns ErrNotFound.
	Delete(ctx context.Context, name string) error
}

// What List can filter and sort on. The service may allow less; every
// store must support all of it.
var (
	ProjectSchema = listing.NewSchema(&pmv1.Project{}, listing.Options{
		Filter: []string{"display_name", "creator", "create_time", "update_time"},
		Sort:   []string{"display_name", "create_time", "update_time"},
	})
	IssueSchema = listing.NewSchema(&pmv1.Issue{}, listing.Options{
		Filter:       []string{"title", "status", "priority", "due_date", "labels", "creator", "create_time", "update_time"},
		Sort:         []string{"rank", "title", "status", "priority", "due_date", "create_time", "update_time"},
		DefaultOrder: "rank",
		Dates:        []string{"due_date"},
	})
)

// ProjectWorkspace returns the name of the workspace in a project name, or
// "" if name is not a project name.
func ProjectWorkspace(name string) string {
	workspace, _, ok := strings.Cut(name, "/projects/")
	if !ok {
		return ""
	}
	return workspace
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
