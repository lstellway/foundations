// Package listing describes what a List method returns: which records
// (filter), in what order (order_by) and from where (a cursor). It is the one
// way every app finds resources.
//
// A Schema says which fields of a resource can be filtered and sorted on. The
// service layer parses a request's filter and order_by against it into a
// Query, and storage applies the Query: in-memory stores with Select, SQL
// stores by translating it (see platform/sqlitedb). Both read the same
// expression tree, and listingtest checks that they agree.
package listing

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Kind is how a field's values compare.
type Kind int

const (
	// String compares text byte by byte.
	String Kind = iota + 1
	// Int compares integers.
	Int
	// Bool compares booleans; false sorts before true.
	Bool
	// Enum compares enum values. Filters allow only = and !=; sorting uses
	// the values' numbers.
	Enum
	// Timestamp compares points in time. Filters write them in RFC 3339,
	// such as "2026-01-31T09:00:00Z".
	Timestamp
	// Date is text holding a "YYYY-MM-DD" date, or "" when unset. Unset
	// dates never match <, <=, > or >=; they sort first.
	Date
)

func (k Kind) String() string {
	switch k {
	case String:
		return "text"
	case Int:
		return "integer"
	case Bool:
		return "true or false"
	case Enum:
		return "enum"
	case Timestamp:
		return "timestamp"
	case Date:
		return "date"
	}
	return fmt.Sprintf("kind(%d)", int(k))
}

// Value is a field value: a string (String, Date), int64 (Int, and Enum
// numbers), bool (Bool) or time.Time (Timestamp).
type Value = any

// Field is a field of a resource that a Schema allows in filters or
// order_by.
type Field struct {
	// Name is the proto field name, such as "create_time".
	Name string
	Kind Kind
	// Repeated fields hold a list of values. Filters test them with ":"
	// (has); they cannot be sorted on.
	Repeated bool

	filter, sort bool
	desc         protoreflect.FieldDescriptor
}

// Filterable reports whether filters may use the field.
func (f *Field) Filterable() bool { return f.filter }

// Sortable reports whether order_by may use the field.
func (f *Field) Sortable() bool { return f.sort }

// EnumValues returns the names of an Enum field's values.
func (f *Field) EnumValues() []string {
	if f.Kind != Enum {
		return nil
	}
	values := f.desc.Enum().Values()
	names := make([]string, values.Len())
	for i := range names {
		names[i] = string(values.Get(i).Name())
	}
	return names
}

// Get returns the field's value in m. It panics if f is repeated.
func (f *Field) Get(m proto.Message) Value {
	if f.Repeated {
		panic("listing: Get on repeated field " + f.Name)
	}
	return value(f, m.ProtoReflect())
}

// GetList returns the values of repeated field f in m.
func (f *Field) GetList(m proto.Message) []string { return list(f, m.ProtoReflect()) }

// Options configure a Schema. Fields are named as in the proto.
type Options struct {
	// Filter names the fields that filters may use.
	Filter []string
	// Sort names the fields that order_by may use. "name" always may.
	Sort []string
	// DefaultOrder is the order_by used when a request has none. Empty
	// means "name".
	DefaultOrder string
	// Dates names string fields that hold "YYYY-MM-DD" dates.
	Dates []string
}

// Schema is what a List method can filter and sort a resource on.
type Schema struct {
	msg          protoreflect.MessageDescriptor
	fields       map[string]*Field // by proto name
	aliases      map[string]*Field // by JSON name, where it differs
	names        []string          // fields in proto order
	defaultOrder []Key
}

// NewSchema returns the schema for a resource message. Every resource has a
// string field "name", which is always sortable and ends every order so that
// it is total. NewSchema panics on a field that does not exist or whose type
// is not supported, since that is a programming error.
func NewSchema(msg proto.Message, o Options) *Schema {
	s := &Schema{msg: msg.ProtoReflect().Descriptor(), fields: map[string]*Field{}, aliases: map[string]*Field{}}
	field := func(name string) *Field {
		if f, ok := s.fields[name]; ok {
			return f
		}
		fd := s.msg.Fields().ByName(protoreflect.Name(name))
		if fd == nil {
			panic(fmt.Sprintf("listing: %s has no field %q", s.msg.FullName(), name))
		}
		f := &Field{Name: name, Kind: kindOf(fd, slices.Contains(o.Dates, name)), Repeated: fd.IsList(), desc: fd}
		if f.Repeated && f.Kind != String {
			panic(fmt.Sprintf("listing: %s.%s: only repeated strings are supported", s.msg.FullName(), name))
		}
		s.fields[name] = f
		return f
	}
	for _, name := range o.Filter {
		field(name).filter = true
	}
	for _, name := range append([]string{"name"}, o.Sort...) {
		f := field(name)
		if f.Repeated {
			panic(fmt.Sprintf("listing: %s.%s: repeated fields cannot be sorted on", s.msg.FullName(), name))
		}
		f.sort = true
	}
	if f := s.fields["name"]; f.Kind != String {
		panic(fmt.Sprintf("listing: %s.name must be a string", s.msg.FullName()))
	}
	for _, name := range o.Dates {
		if field(name).Kind != Date {
			panic(fmt.Sprintf("listing: %s.%s: only string fields hold dates", s.msg.FullName(), name))
		}
	}
	for i := range s.msg.Fields().Len() {
		fd := s.msg.Fields().Get(i)
		if f := s.fields[string(fd.Name())]; f != nil {
			s.names = append(s.names, f.Name)
			if json := fd.JSONName(); json != f.Name {
				s.aliases[json] = f
			}
		}
	}
	order, err := s.ParseOrderBy(o.DefaultOrder)
	if err != nil {
		panic(fmt.Sprintf("listing: %s: default order: %v", s.msg.FullName(), err))
	}
	s.defaultOrder = order
	return s
}

func kindOf(fd protoreflect.FieldDescriptor, date bool) Kind {
	switch fd.Kind() {
	case protoreflect.StringKind:
		if date {
			return Date
		}
		return String
	case protoreflect.Int32Kind, protoreflect.Int64Kind, protoreflect.Sint32Kind, protoreflect.Sint64Kind,
		protoreflect.Sfixed32Kind, protoreflect.Sfixed64Kind:
		return Int
	case protoreflect.BoolKind:
		return Bool
	case protoreflect.EnumKind:
		return Enum
	case protoreflect.MessageKind:
		if fd.Message().FullName() == "google.protobuf.Timestamp" {
			return Timestamp
		}
	}
	panic(fmt.Sprintf("listing: field %s: type %s is not supported", fd.FullName(), fd.Kind()))
}

// Resource is the full name of the schema's message, such as "pm.v1.Issue".
func (s *Schema) Resource() string { return string(s.msg.FullName()) }

// Field returns the named field, or nil if the schema does not use it.
// Filters and orders name fields as in the proto ("due_date") or as in JSON
// ("dueDate").
func (s *Schema) Field(name string) *Field {
	if f, ok := s.fields[name]; ok {
		return f
	}
	return s.aliases[name]
}

// FilterFields returns the fields filters may use, in proto order.
func (s *Schema) FilterFields() []*Field { return s.fieldsWhere((*Field).Filterable) }

// SortFields returns the fields order_by may use, in proto order.
func (s *Schema) SortFields() []*Field { return s.fieldsWhere((*Field).Sortable) }

func (s *Schema) fieldsWhere(keep func(*Field) bool) []*Field {
	var out []*Field
	for _, name := range s.names {
		if f := s.fields[name]; keep(f) {
			out = append(out, f)
		}
	}
	return out
}

// Describe explains in a few lines what filter and order_by accept, for tool
// descriptions that proto comments do not reach.
func (s *Schema) Describe() string {
	var b strings.Builder
	b.WriteString("filter uses AIP-160 syntax, such as a = \"x\" AND (b = Y OR NOT c:\"z\"). Fields: ")
	for i, f := range s.FilterFields() {
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(f.Name)
		switch {
		case f.Repeated:
			b.WriteString(` (list: use ` + f.Name + `:"value")`)
		case f.Kind == Enum:
			b.WriteString(" (= or != one of " + strings.Join(f.EnumValues(), ", ") + ")")
		case f.Kind == Timestamp:
			b.WriteString(` (RFC 3339, e.g. "2026-01-31T09:00:00Z")`)
		case f.Kind == Date:
			b.WriteString(` (date, e.g. "2026-01-31"; "" when unset)`)
		default:
			b.WriteString(" (" + f.Kind.String() + ")")
		}
	}
	b.WriteString(".\norder_by is a comma-separated list of fields, each optionally followed by \" desc\". Fields: ")
	for i, f := range s.SortFields() {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(f.Name)
	}
	b.WriteString(". Default: " + orderString(s.defaultOrder) + ".")
	return b.String()
}

// value returns field f of m.
func value(f *Field, m protoreflect.Message) Value {
	v := m.Get(f.desc)
	switch f.Kind {
	case String, Date:
		return v.String()
	case Int:
		return v.Int()
	case Bool:
		return v.Bool()
	case Enum:
		return int64(v.Enum())
	case Timestamp:
		// An unset timestamp reads as the Unix epoch, as storage keeps it.
		var ts *timestamppb.Timestamp
		if m.Has(f.desc) {
			ts, _ = v.Message().Interface().(*timestamppb.Timestamp)
			if ts == nil { // A dynamic message: copy the two fields.
				fields := v.Message().Descriptor().Fields()
				ts = &timestamppb.Timestamp{
					Seconds: v.Message().Get(fields.ByName("seconds")).Int(),
					Nanos:   int32(v.Message().Get(fields.ByName("nanos")).Int()),
				}
			}
		}
		return ts.AsTime()
	}
	panic("listing: unknown kind")
}

// list returns repeated string field f of m.
func list(f *Field, m protoreflect.Message) []string {
	l := m.Get(f.desc).List()
	out := make([]string, l.Len())
	for i := range out {
		out[i] = l.Get(i).String()
	}
	return out
}

// compare orders two values of the same kind.
func compare(a, b Value) int {
	switch a := a.(type) {
	case string:
		return strings.Compare(a, b.(string))
	case int64:
		b := b.(int64)
		switch {
		case a < b:
			return -1
		case a > b:
			return 1
		}
		return 0
	case bool:
		b := b.(bool)
		switch {
		case a == b:
			return 0
		case !a:
			return -1
		}
		return 1
	case time.Time:
		return a.Compare(b.(time.Time))
	}
	panic(fmt.Sprintf("listing: cannot compare %T", a))
}
