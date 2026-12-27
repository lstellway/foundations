// Package memory is a storage.Store kept in process memory. It is meant for
// tests and local experiments: data is lost when the process exits, and
// Atomic copies all data, so it does not suit large data sets.
package memory

import (
	"context"
	"maps"

	"google.golang.org/protobuf/proto"

	"github.com/lstellway/foundations/apps/pm/internal/storage"
	pmv1 "github.com/lstellway/foundations/gen/pm/v1"
	"github.com/lstellway/foundations/platform/listing"
	"github.com/lstellway/foundations/platform/memdb"
)

// Store is an in-memory storage.Store.
type Store struct {
	db *memdb.DB
	d  *data
}

// New returns an empty store on db, which it shares with the app's other
// in-memory stores.
func New(db *memdb.DB) *Store {
	s := &Store{db: db, d: &data{
		projects:      map[string]*pmv1.Project{},
		issueCounters: map[string]int64{},
		issues:        map[string]*pmv1.Issue{},
	}}
	db.Register(func() func() {
		snapshot := s.d.clone()
		return func() { *s.d = *snapshot }
	})
	return s
}

func (s *Store) Projects() storage.Projects { return projects{s} }
func (s *Store) Issues() storage.Issues     { return issues{s} }

func (s *Store) Atomic(ctx context.Context, fn func(ctx context.Context) error) error {
	return s.db.Atomic(ctx, fn)
}

// data holds every record. Stored messages are never modified in place:
// writes store a fresh clone, which is what lets clone copy only the maps.
type data struct {
	projects      map[string]*pmv1.Project
	issueCounters map[string]int64 // by project name
	issues        map[string]*pmv1.Issue
}

func (d *data) clone() *data {
	return &data{
		projects:      maps.Clone(d.projects),
		issueCounters: maps.Clone(d.issueCounters),
		issues:        maps.Clone(d.issues),
	}
}

type projects struct{ *Store }

func (p projects) Create(ctx context.Context, project *pmv1.Project) error {
	defer p.db.Lock(ctx)()
	if _, ok := p.d.projects[project.GetName()]; ok {
		return storage.ErrAlreadyExists
	}
	p.d.projects[project.GetName()] = proto.CloneOf(project)
	return nil
}

func (p projects) Get(ctx context.Context, name string) (*pmv1.Project, error) {
	defer p.db.Lock(ctx)()
	project, ok := p.d.projects[name]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return proto.CloneOf(project), nil
}

func (p projects) List(ctx context.Context, workspace string, q listing.Query) ([]*pmv1.Project, error) {
	defer p.db.Lock(ctx)()
	var in []*pmv1.Project
	for name, project := range p.d.projects {
		if storage.ProjectWorkspace(name) == workspace {
			in = append(in, project)
		}
	}
	return clones(listing.Select(q, in)), nil
}

func (p projects) Update(ctx context.Context, project *pmv1.Project) error {
	defer p.db.Lock(ctx)()
	existing, ok := p.d.projects[project.GetName()]
	if !ok {
		return storage.ErrNotFound
	}
	updated := proto.CloneOf(project)
	updated.CreateTime = existing.GetCreateTime()
	p.d.projects[project.GetName()] = updated
	return nil
}

func (p projects) Delete(ctx context.Context, name string) error {
	defer p.db.Lock(ctx)()
	if _, ok := p.d.projects[name]; !ok {
		return storage.ErrNotFound
	}
	delete(p.d.projects, name)
	delete(p.d.issueCounters, name)
	maps.DeleteFunc(p.d.issues, func(issueName string, _ *pmv1.Issue) bool {
		return storage.IssueProject(issueName) == name
	})
	return nil
}

type issues struct{ *Store }

func (i issues) NextNumber(ctx context.Context, project string) (int64, error) {
	defer i.db.Lock(ctx)()
	if _, ok := i.d.projects[project]; !ok {
		return 0, storage.ErrNotFound
	}
	i.d.issueCounters[project]++
	return i.d.issueCounters[project], nil
}

func (i issues) Create(ctx context.Context, issue *pmv1.Issue) error {
	defer i.db.Lock(ctx)()
	project := storage.IssueProject(issue.GetName())
	if _, ok := i.d.projects[project]; !ok {
		return storage.ErrNotFound
	}
	if _, ok := i.d.issues[issue.GetName()]; ok || i.rankTaken(issue) {
		return storage.ErrAlreadyExists
	}
	i.d.issues[issue.GetName()] = proto.CloneOf(issue)
	return nil
}

func (i issues) Get(ctx context.Context, name string) (*pmv1.Issue, error) {
	defer i.db.Lock(ctx)()
	issue, ok := i.d.issues[name]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return proto.CloneOf(issue), nil
}

func (i issues) List(ctx context.Context, project string, q listing.Query) ([]*pmv1.Issue, error) {
	defer i.db.Lock(ctx)()
	var in []*pmv1.Issue
	for name, issue := range i.d.issues {
		if storage.IssueProject(name) == project {
			in = append(in, issue)
		}
	}
	return clones(listing.Select(q, in)), nil
}

func (i issues) Update(ctx context.Context, issue *pmv1.Issue) error {
	defer i.db.Lock(ctx)()
	existing, ok := i.d.issues[issue.GetName()]
	if !ok {
		return storage.ErrNotFound
	}
	if i.rankTaken(issue) {
		return storage.ErrAlreadyExists
	}
	updated := proto.CloneOf(issue)
	updated.CreateTime = existing.GetCreateTime()
	i.d.issues[issue.GetName()] = updated
	return nil
}

func (i issues) Delete(ctx context.Context, name string) error {
	defer i.db.Lock(ctx)()
	if _, ok := i.d.issues[name]; !ok {
		return storage.ErrNotFound
	}
	delete(i.d.issues, name)
	return nil
}

// rankTaken reports whether another issue in the same project has issue's
// rank.
func (i issues) rankTaken(issue *pmv1.Issue) bool {
	project := storage.IssueProject(issue.GetName())
	for name, other := range i.d.issues {
		if name != issue.GetName() && other.GetRank() == issue.GetRank() && storage.IssueProject(name) == project {
			return true
		}
	}
	return false
}

// clones returns copies of ms, never nil.
func clones[T proto.Message](ms []T) []T {
	out := make([]T, len(ms))
	for i, m := range ms {
		out[i] = proto.CloneOf(m)
	}
	return out
}
