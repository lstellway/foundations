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

	pmv1 "github.com/lstellway/foundations/gen/pm/v1"
)

var (
	ErrNotFound      = errors.New("storage: not found")
	ErrAlreadyExists = errors.New("storage: already exists")
)

// Store is the entry point to the storage layer.
type Store interface {
	Projects() Projects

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
	// Delete removes a project, or returns ErrNotFound.
	Delete(ctx context.Context, name string) error
}
