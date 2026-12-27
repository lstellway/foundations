// Package memory is a storage.Store kept in process memory. It is meant for
// tests and local experiments: data is lost when the process exits, and
// Atomic copies all data, so it does not suit large data sets.
package memory

import (
	"cmp"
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
	mu sync.Mutex
	d  *data
}

func New() *Store {
	return &Store{d: &data{
		projects:      map[string]*pmv1.Project{},
		issueCounters: map[string]int64{},
		issues:        map[string]*pmv1.Issue{},
	}}
}

func (s *Store) Projects() storage.Projects { return projects{s.view()} }
func (s *Store) Issues() storage.Issues     { return issues{s.view()} }

// view gives each call its own hold on the lock.
func (s *Store) view() view {
	return view{d: s.d, lock: func() func() { s.mu.Lock(); return s.mu.Unlock }}
}

// Atomic holds the lock for the whole of fn and restores a snapshot if fn
// fails.
func (s *Store) Atomic(ctx context.Context, fn func(storage.Store) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot := s.d.clone()
	if err := fn(txStore{view{d: s.d, lock: noLock}}); err != nil {
		*s.d = *snapshot
		return err
	}
	return nil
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

// view is access to data. lock takes whatever lock the caller needs and
// returns the function that releases it.
type view struct {
	d    *data
	lock func() (unlock func())
}

// noLock is the lock inside Atomic, which already holds Store.mu.
func noLock() func() { return func() {} }

// txStore is the Store seen inside Atomic.
type txStore struct{ v view }

func (t txStore) Projects() storage.Projects { return projects{t.v} }
func (t txStore) Issues() storage.Issues     { return issues{t.v} }

func (t txStore) Atomic(ctx context.Context, fn func(storage.Store) error) error {
	return fn(t)
}

type projects struct{ view }

func (p projects) Create(_ context.Context, project *pmv1.Project) error {
	defer p.lock()()
	if _, ok := p.d.projects[project.GetName()]; ok {
		return storage.ErrAlreadyExists
	}
	p.d.projects[project.GetName()] = proto.CloneOf(project)
	return nil
}

func (p projects) Get(_ context.Context, name string) (*pmv1.Project, error) {
	defer p.lock()()
	project, ok := p.d.projects[name]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return proto.CloneOf(project), nil
}

func (p projects) List(_ context.Context, after string, limit int) ([]*pmv1.Project, error) {
	defer p.lock()()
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
	defer p.lock()()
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
	defer p.lock()()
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

type issues struct{ view }

func (i issues) NextNumber(_ context.Context, project string) (int64, error) {
	defer i.lock()()
	if _, ok := i.d.projects[project]; !ok {
		return 0, storage.ErrNotFound
	}
	i.d.issueCounters[project]++
	return i.d.issueCounters[project], nil
}

func (i issues) Create(_ context.Context, issue *pmv1.Issue) error {
	defer i.lock()()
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

func (i issues) Get(_ context.Context, name string) (*pmv1.Issue, error) {
	defer i.lock()()
	issue, ok := i.d.issues[name]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return proto.CloneOf(issue), nil
}

func (i issues) List(_ context.Context, q storage.IssueQuery) ([]*pmv1.Issue, error) {
	defer i.lock()()
	var matched []*pmv1.Issue
	for name, issue := range i.d.issues {
		rank := issue.GetRank()
		switch {
		case storage.IssueProject(name) != q.Project:
		case q.After != "" && !q.Reverse && rank <= q.After:
		case q.After != "" && q.Reverse && rank >= q.After:
		case len(q.Statuses) > 0 && !slices.Contains(q.Statuses, issue.GetStatus()):
		case q.Label != "" && !slices.Contains(issue.GetLabels(), q.Label):
		default:
			matched = append(matched, issue)
		}
	}
	slices.SortFunc(matched, func(a, b *pmv1.Issue) int { return cmp.Compare(a.GetRank(), b.GetRank()) })
	if q.Reverse {
		slices.Reverse(matched)
	}
	matched = matched[:min(q.Limit, len(matched))]

	out := make([]*pmv1.Issue, len(matched))
	for n, issue := range matched {
		out[n] = proto.CloneOf(issue)
	}
	return out, nil
}

func (i issues) Update(_ context.Context, issue *pmv1.Issue) error {
	defer i.lock()()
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

func (i issues) Delete(_ context.Context, name string) error {
	defer i.lock()()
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
