// Package listingtest checks that a store's List applies a listing.Query
// correctly: every filter, every order and every page boundary.
//
// It runs many queries, both one per filterable and sortable field and
// random combinations, and compares what the store returns with what the
// query says it should. Store suites call Check with records that have a mix
// of values, including ties and unset fields, so the queries have something
// to tell apart.
package listingtest

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/testing/protocmp"

	"github.com/lstellway/foundations/platform/listing"
)

// RandomQueries is how many random queries Check runs after the per-field
// ones.
const RandomQueries = 300

// Check runs queries through list and fails t when a page differs from what
// the query should return. records must be every record list can see: all
// those stored under the parent it lists.
func Check[T proto.Message](t *testing.T, s *listing.Schema, records []T, list func(q listing.Query) ([]T, error)) {
	t.Helper()
	if len(records) == 0 {
		t.Fatal("listingtest: Check needs records")
	}
	g := &generator{s: s, rng: rand.New(rand.NewPCG(1, 2)), records: make([]proto.Message, len(records))}
	for i, r := range records {
		g.records[i] = r
	}
	defaultOrder, err := s.ParseOrderBy("")
	if err != nil {
		t.Fatal(err)
	}

	run := func(filter listing.Expr, order []listing.Key) {
		t.Helper()
		q := listing.Query{Filter: filter, Order: order}
		for _, limit := range []int{len(records) + 1, 1 + g.rng.IntN(4)} {
			q.Limit = limit
			if failed := checkQuery(t, q, records, list); failed {
				return
			}
		}
	}

	for _, f := range s.FilterFields() {
		for _, filter := range g.fieldFilters(f) {
			run(filter, defaultOrder)
		}
	}
	for _, f := range s.SortFields() {
		for _, desc := range []bool{false, true} {
			order := []listing.Key{{Field: f, Desc: desc}}
			if f.Name != "name" {
				order = append(order, listing.Key{Field: s.Field("name")})
			}
			run(nil, order)
		}
	}
	for range RandomQueries {
		run(g.filter(3), g.order())
	}
}

// checkQuery pages through list with q and compares the pages with the
// expected records. It reports whether it failed.
func checkQuery[T proto.Message](t *testing.T, q listing.Query, records []T, list func(q listing.Query) ([]T, error)) bool {
	t.Helper()
	var want []T
	for _, r := range records {
		if listing.Match(q.Filter, r) {
			want = append(want, r)
		}
	}
	slices.SortStableFunc(want, func(a, b T) int { return q.CompareKeys(q.SortKey(a), q.SortKey(b)) })

	describe := fmt.Sprintf("filter %q, order_by %q, limit %d", listing.Format(q.Filter), q.OrderString(), q.Limit)
	var got []T
	for page := 0; ; page++ {
		if page > len(records) {
			t.Errorf("%s: more pages than records", describe)
			return true
		}
		items, err := list(q)
		if err != nil {
			t.Errorf("%s: %v", describe, err)
			return true
		}
		if len(items) > q.Limit {
			t.Errorf("%s: got %d records, more than the limit", describe, len(items))
			return true
		}
		got = append(got, items...)
		if len(items) < q.Limit {
			break
		}
		q.After = q.SortKey(items[len(items)-1])
	}
	if diff := cmp.Diff(want, got, protocmp.Transform()); diff != "" {
		t.Errorf("%s: wrong records (-want +got):\n%s", describe, diff)
		return true
	}
	return false
}

type generator struct {
	s       *listing.Schema
	rng     *rand.Rand
	records []proto.Message
}

func (g *generator) record() proto.Message { return g.records[g.rng.IntN(len(g.records))] }

// fieldFilters returns a filter for each operator f supports, with values
// taken from the records.
func (g *generator) fieldFilters(f *listing.Field) []listing.Expr {
	if f.Repeated {
		var out []listing.Expr
		for range 3 {
			out = append(out, listing.Has{Field: f, Value: g.value(f, false)})
		}
		return append(out, listing.Has{Field: f, Value: "no record has this"})
	}
	ops := []listing.Op{listing.Eq, listing.Ne}
	if f.Kind != listing.Enum && f.Kind != listing.Bool {
		ops = append(ops, listing.Lt, listing.Le, listing.Gt, listing.Ge)
	}
	var out []listing.Expr
	for _, op := range ops {
		out = append(out, listing.Compare{Field: f, Op: op, Value: g.value(f, op.Ordered())})
	}
	if f.Kind == listing.Date {
		out = append(out, listing.Compare{Field: f, Op: listing.Eq, Value: ""})
	}
	return out
}

// filter returns a random filter at most depth levels deep.
func (g *generator) filter(depth int) listing.Expr {
	if depth == 0 || g.rng.IntN(3) == 0 {
		if g.rng.IntN(5) == 0 {
			return nil
		}
		return g.condition()
	}
	switch g.rng.IntN(3) {
	case 0:
		return listing.Not{X: g.nonNil(depth - 1)}
	case 1:
		return listing.And{g.nonNil(depth - 1), g.nonNil(depth - 1)}
	default:
		return listing.Or{g.nonNil(depth - 1), g.nonNil(depth - 1)}
	}
}

func (g *generator) nonNil(depth int) listing.Expr {
	if e := g.filter(depth); e != nil {
		return e
	}
	return g.condition()
}

func (g *generator) condition() listing.Expr {
	fields := g.s.FilterFields()
	filters := g.fieldFilters(fields[g.rng.IntN(len(fields))])
	return filters[g.rng.IntN(len(filters))]
}

// order returns a random order of up to two fields, ending with name.
func (g *generator) order() []listing.Key {
	fields := g.s.SortFields()
	var order []listing.Key
	used := map[string]bool{}
	for range g.rng.IntN(3) {
		f := fields[g.rng.IntN(len(fields))]
		if used[f.Name] {
			continue
		}
		used[f.Name] = true
		order = append(order, listing.Key{Field: f, Desc: g.rng.IntN(2) == 0})
		if f.Name == "name" {
			return order
		}
	}
	return append(order, listing.Key{Field: g.s.Field("name")})
}

// value returns a value for f, usually one a record has. ordered asks for a
// value that <, <=, > and >= accept.
func (g *generator) value(f *listing.Field, ordered bool) listing.Value {
	if f.Repeated {
		for range 10 {
			if l := f.GetList(g.record()); len(l) > 0 {
				return l[g.rng.IntN(len(l))]
			}
		}
		return "no record has this"
	}
	v := f.Get(g.record())
	if g.rng.IntN(8) == 0 { // Sometimes a value no record has.
		switch v := v.(type) {
		case string:
			if f.Kind != listing.Date {
				return v + "~"
			}
		case int64:
			if f.Kind != listing.Enum {
				return v + 1
			}
		case time.Time:
			return v.Add(time.Nanosecond)
		}
	}
	if ordered && f.Kind == listing.Date && v == "" {
		return "2026-06-15"
	}
	return v
}
