package sqlitedb

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lstellway/foundations/platform/listing"
)

// Columns maps the fields of a listing.Schema to the columns that store
// them, so that a listing.Query can run as SQL. Columns follow these
// conventions, and must be NOT NULL so that NOT means what it does in Go:
//   - String and Date fields are TEXT (an unset date is ”).
//   - Int and Enum fields are INTEGER (an enum by its number).
//   - Bool fields are INTEGER, 0 or 1.
//   - Timestamp fields are INTEGER Unix nanoseconds.
//   - Repeated fields are TEXT holding a JSON array.
//
// Column names are written into SQL as they are, so they must be constants,
// never input. Values always travel as arguments.
type Columns map[string]string

// Check reports an error if c lacks a column for a field of s, so that a
// store can refuse to start rather than fail on the first query that uses
// it.
func (c Columns) Check(s *listing.Schema) error {
	for _, fields := range [][]*listing.Field{s.FilterFields(), s.SortFields()} {
		for _, f := range fields {
			if c[f.Name] == "" {
				return fmt.Errorf("sqlitedb: %s.%s has no column", s.Resource(), f.Name)
			}
		}
	}
	return nil
}

// Where returns a condition, with its arguments, that keeps the rows q's
// filter matches and that sort after q.After. It is "TRUE" when q sets
// neither. AND it with the condition that confines the query to its parent.
func (c Columns) Where(q listing.Query) (string, []any, error) {
	w := &writer{cols: c}
	var conds []string
	if q.Filter != nil {
		if err := w.expr(q.Filter); err != nil {
			return "", nil, err
		}
		conds = append(conds, "("+w.flush()+")")
	}
	if q.After != nil {
		if err := w.after(q.Order, q.After); err != nil {
			return "", nil, err
		}
		conds = append(conds, "("+w.flush()+")")
	}
	if len(conds) == 0 {
		return "TRUE", nil, nil
	}
	return strings.Join(conds, " AND "), w.args, nil
}

// Query runs base, a SELECT whose WHERE clause confines it to one parent,
// with q applied: q's filter and cursor ANDed to that WHERE clause, then q's
// order and limit. base must end with its WHERE condition.
func (c Columns) Query(ctx context.Context, db Querier, base string, args []any, q listing.Query) (*sql.Rows, error) {
	where, whereArgs, err := c.Where(q)
	if err != nil {
		return nil, err
	}
	order, err := c.OrderBy(q)
	if err != nil {
		return nil, err
	}
	args = append(append(slices.Clip(args), whereArgs...), q.Limit)
	return db.QueryContext(ctx, base+" AND "+where+" ORDER BY "+order+" LIMIT ?", args...)
}

// OrderBy returns the ORDER BY terms for q.
func (c Columns) OrderBy(q listing.Query) (string, error) {
	terms := make([]string, len(q.Order))
	for i, k := range q.Order {
		col, err := c.column(k.Field)
		if err != nil {
			return "", err
		}
		terms[i] = col
		if k.Desc {
			terms[i] += " DESC"
		}
	}
	return strings.Join(terms, ", "), nil
}

func (c Columns) column(f *listing.Field) (string, error) {
	col := c[f.Name]
	if col == "" {
		return "", fmt.Errorf("sqlitedb: no column for field %s", f.Name)
	}
	return col, nil
}

// arg converts a listing value to how a column stores it.
func arg(v listing.Value) any {
	switch v := v.(type) {
	case bool:
		if v {
			return 1
		}
		return 0
	case time.Time:
		return v.UnixNano()
	}
	return v
}

type writer struct {
	cols Columns
	b    strings.Builder
	args []any
}

func (w *writer) flush() string {
	s := w.b.String()
	w.b.Reset()
	return s
}

func (w *writer) expr(e listing.Expr) error {
	switch e := e.(type) {
	case listing.And:
		return w.list(e, " AND ", "TRUE")
	case listing.Or:
		return w.list(e, " OR ", "FALSE")
	case listing.Not:
		w.b.WriteString("NOT (")
		if err := w.expr(e.X); err != nil {
			return err
		}
		w.b.WriteString(")")
		return nil
	case listing.Has:
		col, err := w.cols.column(e.Field)
		if err != nil {
			return err
		}
		w.b.WriteString("EXISTS (SELECT 1 FROM json_each(" + col + ") WHERE value = ?)")
		w.args = append(w.args, arg(e.Value))
		return nil
	case listing.Compare:
		col, err := w.cols.column(e.Field)
		if err != nil {
			return err
		}
		if e.Field.Kind == listing.Date && e.Op.Ordered() {
			// Unset dates are neither before nor after anything.
			w.b.WriteString("(" + col + " <> '' AND " + col + " " + e.Op.String() + " ?)")
		} else {
			op := e.Op.String()
			if e.Op == listing.Ne {
				op = "<>"
			}
			w.b.WriteString(col + " " + op + " ?")
		}
		w.args = append(w.args, arg(e.Value))
		return nil
	}
	return fmt.Errorf("sqlitedb: unknown filter expression %T", e)
}

func (w *writer) list(list []listing.Expr, sep, empty string) error {
	if len(list) == 0 {
		w.b.WriteString(empty)
		return nil
	}
	for i, x := range list {
		if i > 0 {
			w.b.WriteString(sep)
		}
		w.b.WriteString("(")
		if err := w.expr(x); err != nil {
			return err
		}
		w.b.WriteString(")")
	}
	return nil
}

// after writes the condition for rows that sort after key: for an order
// (a, b, name), a > ? OR (a = ? AND (b > ? OR (b = ? AND name > ?))), with <
// in place of > for descending fields.
func (w *writer) after(order []listing.Key, key []listing.Value) error {
	if len(order) != len(key) {
		return fmt.Errorf("sqlitedb: sort key has %d values for %d fields", len(key), len(order))
	}
	for i, k := range order {
		col, err := w.cols.column(k.Field)
		if err != nil {
			return err
		}
		op := " > ?"
		if k.Desc {
			op = " < ?"
		}
		w.b.WriteString(col + op)
		w.args = append(w.args, arg(key[i]))
		if i < len(order)-1 {
			w.b.WriteString(" OR (" + col + " = ? AND (")
			w.args = append(w.args, arg(key[i]))
		}
	}
	w.b.WriteString(strings.Repeat("))", len(order)-1))
	return nil
}
