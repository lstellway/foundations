package listing_test

import (
	"fmt"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/lstellway/foundations/platform/errs"
	"github.com/lstellway/foundations/platform/listing"
	"github.com/lstellway/foundations/platform/listing/listingtest"
)

var (
	task   = listingtest.Task
	schema = listingtest.TaskSchema
	tasks  = listingtest.Tasks()
)

func names(ms []proto.Message) string {
	var out []string
	for _, m := range ms {
		out = append(out, strings.TrimPrefix(m.ProtoReflect().Get(task.Fields().ByName("name")).String(), "tasks/"))
	}
	return strings.Join(out, " ")
}

func TestFilter(t *testing.T) {
	tests := []struct {
		filter string
		want   string // names, in create_time desc order
	}{
		{``, "06 05 04 02 03 01"}, // 02 and 03 tie on create_time; name breaks it.
		{`title = "Write"`, "03 01"},
		{`title = Write`, "03 01"},
		{`title != "Write"`, "06 05 04 02"},
		{`title < "S"`, "05 02"}, // Byte order: "" < "Review" < "Ship" < "Write" < "review".
		{`title = ""`, "05"},
		{`state = STATE_OPEN`, "06 02 01"},
		{`state = STATE_UNSPECIFIED`, "04"},
		{`state != STATE_OPEN`, "05 04 03"},
		{`points >= 3`, "06 03 01"},
		{`points < 0`, "05"},
		{`done = true`, "05 03"},
		{`done = false`, "06 04 02 01"},
		{`due_date < "2026-02-01"`, "03"},
		{`due_date <= "2026-02-01"`, "04 03 01"},
		{`NOT due_date < "2026-02-01"`, "06 05 04 02 01"},
		{`due_date = ""`, "05 02"},
		{`tags:docs`, "02 01"},
		{`tags:"urgent"`, "05 02"},
		{`-tags:urgent`, "06 04 03 01"},
		{`create_time > "2026-01-01T00:00:00.000000002Z"`, "06 05 04"},
		{`create_time = "2026-01-01T00:00:00.000000002Z"`, "02 03"},
		{`title = Write AND state = STATE_OPEN`, "01"},
		{`title = Write state = STATE_OPEN`, "01"}, // A space means AND.
		{`title = Write OR title = Ship`, "04 03 01"},
		{`dueDate = ""`, "05 02"}, // JSON names work too.
		// OR binds tighter than AND.
		{`done = true AND title = Write OR title = Ship`, "03"},
		{`(done = true AND title = Write) OR title = Ship`, "04 03"},
		{`NOT (state = STATE_OPEN OR done = true)`, "04"},
	}
	for _, tt := range tests {
		t.Run(tt.filter, func(t *testing.T) {
			e, err := schema.ParseFilter(tt.filter)
			if err != nil {
				t.Fatal(err)
			}
			order, _ := schema.ParseOrderBy("")
			got := listing.Select(listing.Query{Filter: e, Order: order, Limit: 100}, tasks)
			if names(got) != tt.want {
				t.Errorf("got %q, want %q", names(got), tt.want)
			}
			// Format writes the same expression back.
			again, err := schema.ParseFilter(listing.Format(e))
			if err != nil {
				t.Fatalf("Format: %q: %v", listing.Format(e), err)
			}
			if listing.Format(again) != listing.Format(e) {
				t.Errorf("Format round trip: %q, then %q", listing.Format(e), listing.Format(again))
			}
		})
	}
}

func TestFilterErrors(t *testing.T) {
	long := strings.Repeat(`title = "x" OR `, listing.MaxFilterLength/15+1) + `title = "x"`
	many := strings.Repeat(`title = x OR `, listing.MaxFilterTerms) + `title = x`
	deep := strings.Repeat("NOT (", listing.MaxFilterDepth) + "title = x" + strings.Repeat(")", listing.MaxFilterDepth)
	tests := []struct{ filter, want string }{
		{`title =`, "column"},
		{`(title = "a"`, "expected )"},
		{`secret = "x"`, `cannot filter on "secret"; fields: title, state, points, done, due_date, tags, create_time`},
		{`nope = 1`, `cannot filter on "nope"`},
		{`a.b = 1`, "nested fields such as a.b are not supported"},
		{`title`, `expected a comparison such as field = value, found "title"`},
		{`"x"`, "expected a comparison"},
		{`title = 3`, "title is text: put the value in quotes"},
		{`title = "a*"`, "wildcards"},
		{`title:"a"`, `":" works on list fields only: use title = value`},
		{`tags = "a"`, `tags is a list: test it with tags:"value"`},
		{`state < STATE_OPEN`, "state can only be compared with = or !="},
		{`done > false`, "done can only be compared with = or !="},
		{`state = OPEN`, "state must be one of STATE_UNSPECIFIED, STATE_OPEN, STATE_CLOSED"},
		{`state = 1`, "state must be one of"},
		{`done = yes`, "done is true or false"},
		{`points = "3"`, "points is an integer"},
		{`due_date = "Feb 1"`, `due_date is a date: write it as "2026-01-31", not "Feb 1"`},
		{`due_date < ""`, `compare due_date with a date such as "2026-01-31"`},
		{`create_time > "2026-01-01"`, `create_time is a timestamp: write it as "2026-01-31T09:00:00Z"`},
		{`create_time > timestamp("2026-01-01T00:00:00Z")`, "functions such as timestamp() are not supported"},
		{`title = lower("X")`, "functions such as lower() are not supported"},
		{long, "longer than 2000 bytes"},
		{many, "more than 50 terms"},
		{deep, "more than 10 levels"},
	}
	for _, tt := range tests {
		t.Run(tt.filter[:min(len(tt.filter), 40)], func(t *testing.T) {
			_, err := schema.ParseFilter(tt.filter)
			if errs.CodeOf(err) != errs.InvalidArgument {
				t.Fatalf("got %v, want invalid_argument", err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %q, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestOrderBy(t *testing.T) {
	tests := []struct{ orderBy, want, names string }{
		{"", "create_time desc, name", "06 05 04 02 03 01"},
		{"title", "title, name", "05 02 04 01 03 06"},
		{"title desc", "title desc, name", "06 01 03 04 02 05"},
		{" points desc , title ", "points desc, title, name", "03 01 06 02 04 05"},
		{"due_date", "due_date, name", "02 05 03 01 04 06"}, // Unset dates first.
		{"dueDate desc", "due_date desc, name", "06 01 04 03 02 05"},
		{"done, name desc", "done, name desc", "06 04 02 01 05 03"},
		{"name, title", "name", "01 02 03 04 05 06"}, // Nothing sorts after name.
	}
	for _, tt := range tests {
		t.Run(tt.orderBy, func(t *testing.T) {
			order, err := schema.ParseOrderBy(tt.orderBy)
			if err != nil {
				t.Fatal(err)
			}
			q := listing.Query{Order: order, Limit: 100}
			if q.OrderString() != tt.want {
				t.Errorf("order %q, want %q", q.OrderString(), tt.want)
			}
			if got := names(listing.Select(q, tasks)); got != tt.names {
				t.Errorf("got %q, want %q", got, tt.names)
			}
		})
	}

	for orderBy, want := range map[string]string{
		"secret":        `cannot sort on "secret"; fields: name, title, state, points, done, due_date, create_time`,
		"tags":          `cannot sort on "tags"`,
		"title asc":     "each optionally followed by",
		"title,":        "each optionally followed by",
		"title, title":  "title appears more than once",
		"title desc no": "each optionally followed by",
	} {
		_, err := schema.ParseOrderBy(orderBy)
		if errs.CodeOf(err) != errs.InvalidArgument || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want invalid_argument containing %q", orderBy, err, want)
		}
	}
}

func TestSortKeys(t *testing.T) {
	order, _ := schema.ParseOrderBy("state, done desc, points, create_time, due_date")
	q := listing.Query{Order: order}
	for _, m := range tasks {
		key := q.SortKey(m)
		got, err := q.DecodeKey(q.EncodeKey(key))
		if err != nil {
			t.Fatal(err)
		}
		if q.CompareKeys(key, got) != 0 || fmt.Sprint(key) != fmt.Sprint(got) {
			t.Errorf("round trip: %v became %v", key, got)
		}
	}
	other, _ := schema.ParseOrderBy("title")
	if _, err := (listing.Query{Order: other}).DecodeKey(q.EncodeKey(q.SortKey(tasks[0]))); err == nil {
		t.Error("DecodeKey accepted a key for another order")
	}
}

func TestMapValues(t *testing.T) {
	e, err := schema.ParseFilter(`title = me AND NOT (title = x OR tags:me)`)
	if err != nil {
		t.Fatal(err)
	}
	e, err = listing.MapValues(e, "title", func(v listing.Value) (listing.Value, error) {
		if v == "me" {
			return "Write", nil
		}
		return v, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := listing.Format(e), `title = "Write" AND NOT (title = "x" OR tags:"me")`; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestDescribe(t *testing.T) {
	got := schema.Describe()
	for _, want := range []string{
		`state (= or != one of STATE_UNSPECIFIED, STATE_OPEN, STATE_CLOSED)`,
		`tags (list: use tags:"value")`,
		`due_date (date, e.g. "2026-01-31"; "" when unset)`,
		`Default: create_time desc, name.`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Describe() = %q, want it to contain %q", got, want)
		}
	}
}

// TestSelect checks Select, which in-memory stores use, with the same
// checks that every store runs.
func TestSelect(t *testing.T) {
	listingtest.Check(t, schema, tasks, func(q listing.Query) ([]proto.Message, error) {
		return listing.Select(q, tasks), nil
	})
}

func TestNewSchemaPanics(t *testing.T) {
	for name, o := range map[string]listing.Options{
		"unknown field":   {Filter: []string{"nope"}},
		"sort repeated":   {Sort: []string{"tags"}},
		"date not string": {Dates: []string{"points"}},
		"bad default":     {DefaultOrder: "secret"},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("NewSchema did not panic")
				}
			}()
			listing.NewSchema(dynamicpb.NewMessage(task), o)
		})
	}
}
