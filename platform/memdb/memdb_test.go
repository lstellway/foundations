package memdb

import (
	"context"
	"errors"
	"testing"
)

// module is a store with one value.
type module struct{ v int }

func newModule(db *DB) *module {
	m := &module{}
	db.Register(func() func() {
		saved := m.v
		return func() { m.v = saved }
	})
	return m
}

func TestAtomicSpansModules(t *testing.T) {
	db := new(DB)
	a, b := newModule(db), newModule(db)
	boom := errors.New("boom")

	err := db.Atomic(t.Context(), func(ctx context.Context) error {
		a.v = 1
		return db.Atomic(ctx, func(ctx context.Context) error { // Joins.
			b.v = 1
			return boom
		})
	})
	if !errors.Is(err, boom) || a.v != 0 || b.v != 0 {
		t.Errorf("after a failed unit of work: err = %v, a = %d, b = %d; want boom, 0, 0", err, a.v, b.v)
	}

	func() {
		defer func() { recover() }()
		_ = db.Atomic(t.Context(), func(ctx context.Context) error {
			a.v = 2
			panic(boom)
		})
	}()
	if a.v != 0 {
		t.Errorf("after a panic: a = %d, want 0", a.v)
	}

	if err := db.Atomic(t.Context(), func(ctx context.Context) error {
		a.v, b.v = 3, 3
		defer db.Lock(ctx)() // Already held: must not deadlock.
		return nil
	}); err != nil || a.v != 3 || b.v != 3 {
		t.Errorf("after a successful unit of work: err = %v, a = %d, b = %d; want nil, 3, 3", err, a.v, b.v)
	}
}
