// Package memory is a storage.Store kept in process memory. It is meant for
// tests and local experiments: data is lost when the process exits, and
// Atomic copies all data, so it does not suit large data sets.
package memory

import (
	"context"
	"maps"
	"slices"
	"sync"

	"google.golang.org/protobuf/proto"

	"github.com/lstellway/foundations/apps/pm/internal/storage"
	pmv1 "github.com/lstellway/foundations/gen/pm/v1"
)

// Store is an in-memory storage.Store. The zero value is not usable; call New.
type Store struct {
	mu   sync.Mutex
	data *data
}

func New() *Store {
	return &Store{data: &data{projects: map[string]*pmv1.Project{}}}
}

func (s *Store) Projects() storage.Projects { return lockedProjects{s} }

// Atomic holds the lock for the whole of fn and restores a snapshot if fn
// fails.
func (s *Store) Atomic(ctx context.Context, fn func(storage.Store) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot := s.data.clone()
	if err := fn(txStore{s.data}); err != nil {
		s.data = snapshot
		return err
	}
	return nil
}

// data holds every record. Its methods assume the caller holds Store.mu.
type data struct {
	projects map[string]*pmv1.Project
}

func (d *data) clone() *data {
	return &data{projects: maps.Clone(d.projects)}
}

// txStore is the Store seen inside Atomic, where the lock is already held.
type txStore struct{ d *data }

func (t txStore) Projects() storage.Projects { return projects{t.d} }

func (t txStore) Atomic(ctx context.Context, fn func(storage.Store) error) error {
	return fn(t)
}

// lockedProjects takes the lock around each call.
type lockedProjects struct{ s *Store }

func (l lockedProjects) Create(ctx context.Context, p *pmv1.Project) error {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	return projects{l.s.data}.Create(ctx, p)
}

func (l lockedProjects) Get(ctx context.Context, name string) (*pmv1.Project, error) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	return projects{l.s.data}.Get(ctx, name)
}

func (l lockedProjects) List(ctx context.Context, after string, limit int) ([]*pmv1.Project, error) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	return projects{l.s.data}.List(ctx, after, limit)
}

func (l lockedProjects) Update(ctx context.Context, p *pmv1.Project) error {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	return projects{l.s.data}.Update(ctx, p)
}

func (l lockedProjects) Delete(ctx context.Context, name string) error {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	return projects{l.s.data}.Delete(ctx, name)
}

// projects implements storage.Projects without locking. Stored messages are
// never modified in place: writes store a fresh clone, which is what lets
// data.clone copy only the map.
type projects struct{ d *data }

func (p projects) Create(_ context.Context, project *pmv1.Project) error {
	if _, ok := p.d.projects[project.GetName()]; ok {
		return storage.ErrAlreadyExists
	}
	p.d.projects[project.GetName()] = proto.CloneOf(project)
	return nil
}

func (p projects) Get(_ context.Context, name string) (*pmv1.Project, error) {
	project, ok := p.d.projects[name]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return proto.CloneOf(project), nil
}

func (p projects) List(_ context.Context, after string, limit int) ([]*pmv1.Project, error) {
	names := slices.Sorted(maps.Keys(p.d.projects))
	start, _ := slices.BinarySearch(names, after)
	if start < len(names) && names[start] == after {
		start++
	}
	names = names[start:min(start+limit, len(names))]

	out := make([]*pmv1.Project, len(names))
	for i, name := range names {
		out[i] = proto.CloneOf(p.d.projects[name])
	}
	return out, nil
}

func (p projects) Update(_ context.Context, project *pmv1.Project) error {
	existing, ok := p.d.projects[project.GetName()]
	if !ok {
		return storage.ErrNotFound
	}
	updated := proto.CloneOf(project)
	updated.CreateTime = existing.GetCreateTime()
	p.d.projects[project.GetName()] = updated
	return nil
}

func (p projects) Delete(_ context.Context, name string) error {
	if _, ok := p.d.projects[name]; !ok {
		return storage.ErrNotFound
	}
	delete(p.d.projects, name)
	return nil
}
