// Package memdb coordinates in-memory storage modules, the way
// platform/sqlitedb does for SQLite: modules registered with the same DB
// share one lock, and units of work started with Atomic span all of them.
//
// A unit of work travels in the context: store methods called with the
// context that Atomic passes to its callback run inside it. Use that
// context, not the outer one, inside the callback; the outer one would wait
// for a lock the callback already holds.
package memdb

import (
	"context"
	"sync"
)

// DB is the lock and unit of work shared by in-memory stores. The zero value
// is ready to use.
type DB struct {
	mu        sync.Mutex
	snapshots []func() (restore func())
}

// Register adds a module. snapshot is called at the start of each unit of
// work, with the lock held, and returns the function that puts the module's
// data back if the unit of work fails.
func (d *DB) Register(snapshot func() (restore func())) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.snapshots = append(d.snapshots, snapshot)
}

type txKey struct{}

func (d *DB) inTx(ctx context.Context) bool {
	return ctx.Value(txKey{}) == d
}

// Lock takes the lock for one store method and returns the function that
// releases it. Inside Atomic the lock is already held, so it does nothing.
func (d *DB) Lock(ctx context.Context) (unlock func()) {
	if d.inTx(ctx) {
		return func() {}
	}
	d.mu.Lock()
	return d.mu.Unlock
}

// Atomic holds the lock for the whole of fn, and restores every module's
// data if fn fails or panics. Calling Atomic with the context passed to fn
// joins the same unit of work.
func (d *DB) Atomic(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	if d.inTx(ctx) {
		return fn(ctx)
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	restores := make([]func(), len(d.snapshots))
	for i, snapshot := range d.snapshots {
		restores[i] = snapshot()
	}
	done := false
	defer func() {
		if !done || err != nil {
			for _, restore := range restores {
				restore()
			}
		}
	}()
	err = fn(context.WithValue(ctx, txKey{}, d))
	done = true
	return err
}
