package listing

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/lstellway/foundations/platform/errs"
)

// Query selects records for a List call. Storage applies it within the
// parent it is given; a Query never widens what that parent holds.
type Query struct {
	// Filter keeps only matching records. Nil keeps every record.
	Filter Expr
	// Order is the sort order. It always ends with "name", so no two
	// records tie.
	Order []Key
	// After, when not nil, keeps only records that sort after this sort
	// key: the Order values of the last record on the previous page.
	After []Value
	// Limit is the maximum number of records to return.
	Limit int
}

// Key is one field of a sort order.
type Key struct {
	Field *Field
	Desc  bool
}

// ParseOrderBy parses an AIP-132 order_by: a comma-separated list of field
// names, each optionally followed by " desc". An empty order_by returns the
// schema's default order. The order always ends with "name", which is
// appended if missing.
func (s *Schema) ParseOrderBy(orderBy string) ([]Key, error) {
	if strings.TrimSpace(orderBy) == "" && s.defaultOrder != nil {
		return slices.Clone(s.defaultOrder), nil
	}
	var keys []Key
	seen := map[string]bool{}
	for part := range strings.SplitSeq(orderBy, ",") {
		words := strings.Fields(part)
		if len(words) == 0 && strings.TrimSpace(orderBy) == "" {
			break
		}
		if len(words) == 0 || len(words) > 2 || (len(words) == 2 && words[1] != "desc") {
			return nil, orderByError(`write fields separated by commas, each optionally followed by " desc"`)
		}
		f := s.Field(words[0])
		if f == nil || !f.sort {
			names := make([]string, 0, len(s.names))
			for _, f := range s.SortFields() {
				names = append(names, f.Name)
			}
			return nil, orderByError("cannot sort on %q; fields: %s", words[0], strings.Join(names, ", "))
		}
		if seen[f.Name] {
			return nil, orderByError("%s appears more than once", f.Name)
		}
		seen[f.Name] = true
		keys = append(keys, Key{Field: f, Desc: len(words) == 2})
		if f.Name == "name" {
			break // Names are unique: later keys could never apply.
		}
	}
	if !seen["name"] {
		keys = append(keys, Key{Field: s.fields["name"]})
	}
	return keys, nil
}

// MustParseOrderBy is ParseOrderBy for orders written in code. It panics on
// an invalid order.
func (s *Schema) MustParseOrderBy(orderBy string) []Key {
	keys, err := s.ParseOrderBy(orderBy)
	if err != nil {
		panic(err)
	}
	return keys
}

func orderByError(format string, args ...any) error {
	return errs.New(errs.InvalidArgument, "invalid order_by: "+format, args...)
}

// orderString writes keys in order_by syntax.
func orderString(keys []Key) string {
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k.Field.Name
		if k.Desc {
			parts[i] += " desc"
		}
	}
	return strings.Join(parts, ", ")
}

// OrderString writes q's order in order_by syntax, including the final
// "name". Two queries with the same OrderString sort the same way.
func (q Query) OrderString() string { return orderString(q.Order) }

// SortKey returns m's values for the fields in q's order.
func (q Query) SortKey(m proto.Message) []Value {
	r := m.ProtoReflect()
	key := make([]Value, len(q.Order))
	for i, k := range q.Order {
		key[i] = value(k.Field, r)
	}
	return key
}

// CompareKeys orders two sort keys by q's order.
func (q Query) CompareKeys(a, b []Value) int {
	for i, k := range q.Order {
		if c := compare(a[i], b[i]); c != 0 {
			if k.Desc {
				return -c
			}
			return c
		}
	}
	return 0
}

// Match reports whether m matches filter e. A nil e matches everything.
func Match(e Expr, m proto.Message) bool {
	if e == nil {
		return true
	}
	return match(e, m.ProtoReflect())
}

func match(e Expr, m protoreflect.Message) bool {
	switch e := e.(type) {
	case And:
		for _, x := range e {
			if !match(x, m) {
				return false
			}
		}
		return true
	case Or:
		for _, x := range e {
			if match(x, m) {
				return true
			}
		}
		return false
	case Not:
		return !match(e.X, m)
	case Has:
		return slices.Contains(list(e.Field, m), e.Value.(string))
	case Compare:
		v := value(e.Field, m)
		if e.Field.Kind == Date && e.Op.Ordered() && v == "" {
			return false // Unset dates are neither before nor after anything.
		}
		c := compare(v, e.Value)
		switch e.Op {
		case Eq:
			return c == 0
		case Ne:
			return c != 0
		case Lt:
			return c < 0
		case Le:
			return c <= 0
		case Gt:
			return c > 0
		case Ge:
			return c >= 0
		}
	}
	panic("listing: unknown expression")
}

// Select applies q to records, which must already be limited to the parent
// being listed: it keeps those that match the filter and sort after q.After,
// sorts them and returns at most q.Limit. In-memory stores list with it.
// It returns the records themselves, not copies.
func Select[T proto.Message](q Query, records []T) []T {
	type keyed struct {
		r   T
		key []Value
	}
	var kept []keyed
	for _, r := range records {
		if !Match(q.Filter, r) {
			continue
		}
		key := q.SortKey(r)
		if q.After != nil && q.CompareKeys(key, q.After) <= 0 {
			continue
		}
		kept = append(kept, keyed{r, key})
	}
	slices.SortFunc(kept, func(a, b keyed) int { return q.CompareKeys(a.key, b.key) })
	out := make([]T, 0, min(q.Limit, len(kept)))
	for _, k := range kept[:min(q.Limit, len(kept))] {
		out = append(out, k.r)
	}
	return out
}

// MapValues returns e with fn applied to every value compared with the named
// field, for example to replace "users/me" with the caller's name.
func MapValues(e Expr, field string, fn func(Value) (Value, error)) (Expr, error) {
	switch x := e.(type) {
	case nil:
		return nil, nil
	case And:
		out, err := mapAll(x, field, fn)
		return And(out), err
	case Or:
		out, err := mapAll(x, field, fn)
		return Or(out), err
	case Not:
		mapped, err := MapValues(x.X, field, fn)
		if err != nil {
			return nil, err
		}
		return Not{mapped}, nil
	case Compare:
		if x.Field.Name == field {
			v, err := fn(x.Value)
			if err != nil {
				return nil, err
			}
			x.Value = v
		}
		return x, nil
	case Has:
		if x.Field.Name == field {
			v, err := fn(x.Value)
			if err != nil {
				return nil, err
			}
			x.Value = v
		}
		return x, nil
	}
	panic("listing: unknown expression")
}

func mapAll(list []Expr, field string, fn func(Value) (Value, error)) ([]Expr, error) {
	out := make([]Expr, len(list))
	for i, sub := range list {
		mapped, err := MapValues(sub, field, fn)
		if err != nil {
			return nil, err
		}
		out[i] = mapped
	}
	return out, nil
}

// EncodeKey serializes a sort key of q's order, for a page token.
func (q Query) EncodeKey(key []Value) []byte {
	parts := make([]string, len(key))
	for i, v := range key {
		switch v := v.(type) {
		case string:
			parts[i] = v
		case int64:
			parts[i] = strconv.FormatInt(v, 10)
		case bool:
			parts[i] = strconv.FormatBool(v)
		case time.Time:
			parts[i] = v.UTC().Format(time.RFC3339Nano)
		}
	}
	b, _ := json.Marshal(parts) // Marshaling strings cannot fail.
	return b
}

var errBadKey = errors.New("listing: sort key does not fit the order")

// DecodeKey parses a sort key that EncodeKey wrote for the same order.
func (q Query) DecodeKey(b []byte) ([]Value, error) {
	var parts []string
	if err := json.Unmarshal(b, &parts); err != nil || len(parts) != len(q.Order) {
		return nil, errBadKey
	}
	key := make([]Value, len(parts))
	for i, k := range q.Order {
		var err error
		switch k.Field.Kind {
		case String, Date:
			key[i] = parts[i]
		case Int, Enum:
			key[i], err = strconv.ParseInt(parts[i], 10, 64)
		case Bool:
			key[i], err = strconv.ParseBool(parts[i])
		case Timestamp:
			key[i], err = time.Parse(time.RFC3339Nano, parts[i])
		}
		if err != nil {
			return nil, errBadKey
		}
	}
	return key, nil
}

// Format writes a filter in AIP-160 syntax; ParseFilter reads it back as
// the same expression. Format(nil) is "".
func Format(e Expr) string {
	switch e := e.(type) {
	case nil:
		return ""
	case And:
		return join(e, " AND ")
	case Or:
		return join(e, " OR ")
	case Not:
		return "NOT " + group(e.X)
	case Has:
		return e.Field.Name + ":" + formatValue(e.Field, e.Value)
	case Compare:
		return e.Field.Name + " " + e.Op.String() + " " + formatValue(e.Field, e.Value)
	}
	panic("listing: unknown expression")
}

func join(list []Expr, sep string) string {
	parts := make([]string, len(list))
	for i, x := range list {
		parts[i] = group(x)
	}
	return strings.Join(parts, sep)
}

// group parenthesizes compound expressions, so precedence never matters.
func group(e Expr) string {
	switch e.(type) {
	case And, Or:
		return "(" + Format(e) + ")"
	}
	return Format(e)
}

func formatValue(f *Field, v Value) string {
	switch v := v.(type) {
	case string:
		return strconv.Quote(v)
	case int64:
		if f.Kind == Enum {
			if ev := f.desc.Enum().Values().ByNumber(protoreflect.EnumNumber(v)); ev != nil {
				return string(ev.Name())
			}
		}
		return strconv.FormatInt(v, 10)
	case bool:
		return strconv.FormatBool(v)
	case time.Time:
		return strconv.Quote(v.UTC().Format(time.RFC3339Nano))
	}
	panic("listing: unknown value")
}
