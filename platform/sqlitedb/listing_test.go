package sqlitedb

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/lstellway/foundations/platform/listing"
	"github.com/lstellway/foundations/platform/listing/listingtest"
)

var taskColumns = Columns{
	"name":        "name",
	"title":       "title",
	"state":       "state",
	"points":      "points",
	"done":        "done",
	"due_date":    "due_date",
	"tags":        "tags",
	"create_time": "create_time",
}

// TestColumns runs every kind of filter and order through SQL and checks
// the rows against what the query says.
func TestColumns(t *testing.T) {
	ctx := t.Context()
	db := open(t)
	if err := taskColumns.Check(listingtest.TaskSchema); err != nil {
		t.Fatal(err)
	}
	_, err := db.Q(ctx).ExecContext(ctx, `CREATE TABLE tasks (
		name TEXT PRIMARY KEY, title TEXT NOT NULL, state INTEGER NOT NULL, points INTEGER NOT NULL,
		done INTEGER NOT NULL, due_date TEXT NOT NULL, tags TEXT NOT NULL, create_time INTEGER NOT NULL
	) STRICT`)
	if err != nil {
		t.Fatal(err)
	}
	s := listingtest.TaskSchema
	tasks := listingtest.Tasks()
	for _, task := range tasks {
		tags, _ := json.Marshal(s.Field("tags").GetList(task))
		done := 0
		if s.Field("done").Get(task).(bool) {
			done = 1
		}
		_, err := db.Q(ctx).ExecContext(ctx, `INSERT INTO tasks VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			s.Field("name").Get(task), s.Field("title").Get(task), s.Field("state").Get(task),
			s.Field("points").Get(task), done, s.Field("due_date").Get(task), string(tags),
			s.Field("create_time").Get(task).(time.Time).UnixNano())
		if err != nil {
			t.Fatal(err)
		}
	}

	listingtest.Check(t, s, tasks, func(q listing.Query) ([]proto.Message, error) {
		where, args, err := taskColumns.Where(q)
		if err != nil {
			return nil, err
		}
		order, err := taskColumns.OrderBy(q)
		if err != nil {
			return nil, err
		}
		rows, err := db.Q(ctx).QueryContext(ctx,
			`SELECT name, title, state, points, done, due_date, tags, create_time FROM tasks
			 WHERE `+where+` ORDER BY `+order+` LIMIT ?`, append(args, q.Limit)...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []proto.Message
		for rows.Next() {
			var (
				name, title, due, tags string
				state, points, created int64
				done                   bool
			)
			if err := rows.Scan(&name, &title, &state, &points, &done, &due, &tags, &created); err != nil {
				return nil, err
			}
			var tagList []string
			if err := json.Unmarshal([]byte(tags), &tagList); err != nil {
				return nil, err
			}
			out = append(out, task(name, title, state, points, done, due, tagList, created))
		}
		return out, rows.Err()
	})
}

func task(name, title string, state, points int64, done bool, due string, tags []string, created int64) proto.Message {
	m := dynamicpb.NewMessage(listingtest.Task)
	f := listingtest.Task.Fields()
	m.Set(f.ByName("name"), protoreflect.ValueOfString(name))
	m.Set(f.ByName("title"), protoreflect.ValueOfString(title))
	m.Set(f.ByName("state"), protoreflect.ValueOfEnum(protoreflect.EnumNumber(state)))
	m.Set(f.ByName("points"), protoreflect.ValueOfInt32(int32(points)))
	m.Set(f.ByName("done"), protoreflect.ValueOfBool(done))
	m.Set(f.ByName("due_date"), protoreflect.ValueOfString(due))
	list := m.Mutable(f.ByName("tags")).List()
	for _, tag := range tags {
		list.Append(protoreflect.ValueOfString(tag))
	}
	m.Set(f.ByName("create_time"), protoreflect.ValueOfMessage(timestamppb.New(time.Unix(0, created)).ProtoReflect()))
	m.Set(f.ByName("secret"), protoreflect.ValueOfString("hidden"))
	return m
}

func TestColumnsWhere(t *testing.T) {
	s := listingtest.TaskSchema
	filter, err := s.ParseFilter(`title = "a" AND NOT (due_date < "2026-01-31" OR tags:x) AND done != true`)
	if err != nil {
		t.Fatal(err)
	}
	order, _ := s.ParseOrderBy("points desc")
	where, args, err := taskColumns.Where(listing.Query{Filter: filter, Order: order, After: []listing.Value{int64(3), "tasks/01"}})
	if err != nil {
		t.Fatal(err)
	}
	want := `((title = ?) AND (NOT (((due_date <> '' AND due_date < ?)) OR (EXISTS (SELECT 1 FROM json_each(tags) WHERE value = ?)))) AND (done <> ?))` +
		` AND (points < ? OR (points = ? AND (name > ?)))`
	if where != want {
		t.Errorf("where:\n got %s\nwant %s", where, want)
	}
	if len(args) != strings.Count(want, "?") {
		t.Errorf("%d args for %d placeholders", len(args), strings.Count(want, "?"))
	}

	if where, args, _ := taskColumns.Where(listing.Query{Order: order}); where != "TRUE" || args != nil {
		t.Errorf("empty query: %q, %v", where, args)
	}
	if err := (Columns{"name": "name"}).Check(s); err == nil {
		t.Error("Check accepted columns missing fields")
	}
}
