package pagination_test

import (
	"fmt"
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/typepb"

	"github.com/lstellway/foundations/platform/errs"
	"github.com/lstellway/foundations/platform/listing"
	"github.com/lstellway/foundations/platform/pagination"
)

func TestPageSize(t *testing.T) {
	tests := []struct {
		in   int32
		want int
	}{{0, pagination.DefaultPageSize}, {1, 1}, {pagination.MaxPageSize, pagination.MaxPageSize}, {pagination.MaxPageSize + 1, pagination.MaxPageSize}}
	for _, tt := range tests {
		got, err := pagination.PageSize(tt.in)
		if err != nil || got != tt.want {
			t.Errorf("PageSize(%d) = %d, %v; want %d", tt.in, got, err, tt.want)
		}
	}
	if _, err := pagination.PageSize(-1); errs.CodeOf(err) != errs.InvalidArgument {
		t.Errorf("PageSize(-1) error = %v, want invalid_argument", err)
	}
}

// request is a List request.
type request struct {
	filter, orderBy, token string
	size                   int32
}

func (r request) GetFilter() string    { return r.filter }
func (r request) GetOrderBy() string   { return r.orderBy }
func (r request) GetPageSize() int32   { return r.size }
func (r request) GetPageToken() string { return r.token }

// typepb.Field stands in for a resource: it has a name and a number.
var schema = listing.NewSchema(&typepb.Field{}, listing.Options{
	Filter: []string{"number"},
	Sort:   []string{"number"},
})

var records = func() []*typepb.Field {
	var out []*typepb.Field
	for i := range 7 {
		out = append(out, &typepb.Field{Name: fmt.Sprintf("f%d", i), Number: int32(i % 3)})
	}
	return out
}()

func newPager(t *testing.T) *pagination.Pager {
	t.Helper()
	p, err := pagination.NewPager(pagination.NewKey())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// list pages through records with req and returns the names it saw.
func list(t *testing.T, p *pagination.Pager, req request) string {
	t.Helper()
	var names []string
	for range len(records) + 1 {
		l, err := p.Parse(schema, "parent", req)
		if err != nil {
			t.Fatal(err)
		}
		page, next := pagination.Page(l, listing.Select(l.Query, records))
		for _, r := range page {
			names = append(names, r.GetName())
		}
		if next == "" {
			return strings.Join(names, " ")
		}
		req.token = next
	}
	t.Fatal("too many pages")
	return ""
}

func TestPages(t *testing.T) {
	p := newPager(t)
	for _, tt := range []struct {
		req  request
		want string
	}{
		{request{size: 3}, "f0 f1 f2 f3 f4 f5 f6"},
		{request{size: 2, orderBy: "number desc"}, "f2 f5 f1 f4 f0 f3 f6"},
		{request{size: 1, filter: "number = 1"}, "f1 f4"},
		{request{size: 7}, "f0 f1 f2 f3 f4 f5 f6"},
		{request{}, "f0 f1 f2 f3 f4 f5 f6"},
	} {
		if got := list(t, p, tt.req); got != tt.want {
			t.Errorf("%+v: got %q, want %q", tt.req, got, tt.want)
		}
	}
}

func TestTokenIsBoundToRequest(t *testing.T) {
	p := newPager(t)
	first := request{size: 1, filter: "number = 1", orderBy: "number desc"}
	l, err := p.Parse(schema, "parent", first)
	if err != nil {
		t.Fatal(err)
	}
	_, token := pagination.Page(l, listing.Select(l.Query, records))
	if token == "" {
		t.Fatal("no next page")
	}

	next := first
	next.token = token
	next.size = 5 // The page size may change between pages.
	if _, err := p.Parse(schema, "parent", next); err != nil {
		t.Errorf("same request: %v", err)
	}

	for name, tt := range map[string]struct {
		parent string
		req    request
		pager  *pagination.Pager
	}{
		"other parent":  {"other", next, p},
		"other filter":  {"parent", request{token: token, filter: "number = 2", orderBy: "number desc"}, p},
		"other order":   {"parent", request{token: token, filter: "number = 1"}, p},
		"other key":     {"parent", next, newPager(t)},
		"garbage":       {"parent", request{token: "!!!"}, p},
		"truncated":     {"parent", request{token: token[:10], filter: next.filter, orderBy: next.orderBy}, p},
		"other version": {"parent", request{token: "B" + token[1:], filter: next.filter, orderBy: next.orderBy}, p},
	} {
		_, err := tt.pager.Parse(schema, tt.parent, tt.req)
		if errs.CodeOf(err) != errs.InvalidArgument || !strings.Contains(err.Error(), "invalid page_token") {
			t.Errorf("%s: got %v, want invalid page_token", name, err)
		}
	}
}

func TestTokenIsOpaque(t *testing.T) {
	p := newPager(t)
	l, _ := p.Parse(schema, "parent", request{size: 1})
	_, token := pagination.Page(l, listing.Select(l.Query, records))
	_, again := pagination.Page(l, listing.Select(l.Query, records))
	if token == again {
		t.Error("sealing the same position twice gave the same token")
	}
	if strings.Contains(token, "f0") {
		t.Errorf("token %q shows the record name", token)
	}
}

func TestParseErrors(t *testing.T) {
	p := newPager(t)
	for _, req := range []request{{size: -1}, {filter: "nope = 1"}, {orderBy: "nope"}} {
		if _, err := p.Parse(schema, "parent", req); errs.CodeOf(err) != errs.InvalidArgument {
			t.Errorf("%+v: got %v, want invalid_argument", req, err)
		}
	}
}

func TestNewPagerKeySize(t *testing.T) {
	if _, err := pagination.NewPager([]byte("short")); err == nil {
		t.Error("NewPager accepted a short key")
	}
}
