package listing

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"go.einride.tech/aip/filtering"
	v1alpha1 "google.golang.org/genproto/googleapis/api/expr/v1alpha1"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/lstellway/foundations/platform/errs"
)

// Limits on a filter, so that one request cannot make a costly query.
const (
	MaxFilterLength = 2000 // bytes
	MaxFilterTerms  = 50   // operators and comparisons
	MaxFilterDepth  = 10   // levels of nesting
)

// Expr is a parsed filter: And, Or, Not, Compare or Has. Every field in it
// is filterable in the schema it was parsed with, and every value has its
// field's type.
type Expr interface{ isExpr() }

// And matches when every expression matches.
type And []Expr

// Or matches when any expression matches.
type Or []Expr

// Not matches when X does not.
type Not struct{ X Expr }

// Op is a comparison operator.
type Op int

const (
	Eq Op = iota + 1
	Ne
	Lt
	Le
	Gt
	Ge
)

func (o Op) String() string {
	return map[Op]string{Eq: "=", Ne: "!=", Lt: "<", Le: "<=", Gt: ">", Ge: ">="}[o]
}

// Ordered reports whether o is <, <=, > or >=.
func (o Op) Ordered() bool { return o >= Lt }

// Compare matches when Field compared with Value by Op is true. Field is
// never repeated, and an Enum or Bool field is only compared with = or !=.
type Compare struct {
	Field *Field
	Op    Op
	Value Value
}

// Has matches when repeated Field contains Value.
type Has struct {
	Field *Field
	Value Value
}

func (And) isExpr()     {}
func (Or) isExpr()      {}
func (Not) isExpr()     {}
func (Compare) isExpr() {}
func (Has) isExpr()     {}

// ParseFilter parses an AIP-160 filter. An empty filter returns nil, which
// matches everything. Errors are errs.InvalidArgument and say what to fix.
//
// The supported subset: comparisons (= != < <= > >=) of a field with a
// value, ":" to test whether a list field contains a value, AND, OR, NOT or
// "-", and parentheses. Text values are quoted or bare words; enums are
// written by value name; booleans as true or false. Wildcards, functions and
// nested fields are not supported.
func (s *Schema) ParseFilter(filter string) (Expr, error) {
	if strings.TrimSpace(filter) == "" {
		return nil, nil
	}
	if len(filter) > MaxFilterLength {
		return nil, filterError("is longer than %d bytes", MaxFilterLength)
	}
	var p filtering.Parser
	p.Init(filter)
	parsed, err := p.Parse()
	if err != nil {
		return nil, filterError("%s", syntaxError(err))
	}
	c := converter{s: s}
	return c.expr(parsed.GetExpr(), 1)
}

func filterError(format string, args ...any) error {
	return errs.New(errs.InvalidArgument, "invalid filter: "+format, args...)
}

// syntaxError returns the innermost, most specific message in a parse
// error, with its position.
func syntaxError(err error) string {
	type positioned interface {
		Position() filtering.Position
		Message() string
	}
	msg := "syntax error"
	for ; err != nil; err = errors.Unwrap(err) {
		if p, ok := err.(positioned); ok {
			msg = fmt.Sprintf("%s at column %d", p.Message(), p.Position().Column)
		}
	}
	return msg
}

type converter struct {
	s     *Schema
	terms int
}

func (c *converter) expr(e *v1alpha1.Expr, depth int) (Expr, error) {
	if depth > MaxFilterDepth {
		return nil, filterError("nests more than %d levels deep", MaxFilterDepth)
	}
	if c.terms++; c.terms > MaxFilterTerms {
		return nil, filterError("has more than %d terms", MaxFilterTerms)
	}
	call := e.GetCallExpr()
	if call == nil {
		return nil, filterError("expected a comparison such as field = value, found %s", describe(e))
	}
	args := call.GetArgs()
	switch fn := call.GetFunction(); fn {
	case filtering.FunctionAnd, filtering.FunctionFuzzyAnd, filtering.FunctionOr:
		var out []Expr
		for _, arg := range args {
			// A chain such as a OR b OR c parses as nested calls; it
			// counts as one level.
			next := depth + 1
			if arg.GetCallExpr().GetFunction() == fn {
				next = depth
			}
			x, err := c.expr(arg, next)
			if err != nil {
				return nil, err
			}
			// Flatten a AND (b AND c) into one list.
			switch x := x.(type) {
			case And:
				if fn != filtering.FunctionOr {
					out = append(out, x...)
					continue
				}
			case Or:
				if fn == filtering.FunctionOr {
					out = append(out, x...)
					continue
				}
			}
			out = append(out, x)
		}
		if fn == filtering.FunctionOr {
			return Or(out), nil
		}
		return And(out), nil
	case filtering.FunctionNot:
		x, err := c.expr(args[0], depth+1)
		if err != nil {
			return nil, err
		}
		return Not{x}, nil
	case filtering.FunctionHas:
		return c.has(args[0], args[1])
	case filtering.FunctionEquals, filtering.FunctionNotEquals, filtering.FunctionLessThan,
		filtering.FunctionLessEquals, filtering.FunctionGreaterThan, filtering.FunctionGreaterEquals:
		return c.compare(fn, args[0], args[1])
	default:
		return nil, filterError("functions such as %s() are not supported", fn)
	}
}

var ops = map[string]Op{
	filtering.FunctionEquals:        Eq,
	filtering.FunctionNotEquals:     Ne,
	filtering.FunctionLessThan:      Lt,
	filtering.FunctionLessEquals:    Le,
	filtering.FunctionGreaterThan:   Gt,
	filtering.FunctionGreaterEquals: Ge,
}

func (c *converter) compare(fn string, lhs, rhs *v1alpha1.Expr) (Expr, error) {
	op := ops[fn]
	f, err := c.field(lhs)
	if err != nil {
		return nil, err
	}
	switch {
	case f.Repeated:
		return nil, filterError(`%s is a list: test it with %s:"value"`, f.Name, f.Name)
	case op.Ordered() && (f.Kind == Enum || f.Kind == Bool):
		return nil, filterError("%s can only be compared with = or !=", f.Name)
	}
	v, err := c.value(f, rhs)
	if err != nil {
		return nil, err
	}
	if f.Kind == Date && op.Ordered() && v == "" {
		return nil, filterError(`compare %s with a date such as "2026-01-31"`, f.Name)
	}
	return Compare{Field: f, Op: op, Value: v}, nil
}

func (c *converter) has(lhs, rhs *v1alpha1.Expr) (Expr, error) {
	f, err := c.field(lhs)
	if err != nil {
		return nil, err
	}
	if !f.Repeated {
		return nil, filterError(`":" works on list fields only: use %s = value`, f.Name)
	}
	v, err := c.value(f, rhs)
	if err != nil {
		return nil, err
	}
	return Has{Field: f, Value: v}, nil
}

// field returns the filterable field that e names.
func (c *converter) field(e *v1alpha1.Expr) (*Field, error) {
	if e.GetSelectExpr() != nil {
		return nil, filterError("nested fields such as %s are not supported", path(e))
	}
	ident := e.GetIdentExpr()
	if ident == nil {
		return nil, filterError("expected a field name, found %s", describe(e))
	}
	f := c.s.Field(ident.GetName())
	if f == nil || !f.filter {
		names := make([]string, 0, len(c.s.names))
		for _, f := range c.s.FilterFields() {
			names = append(names, f.Name)
		}
		return nil, filterError("cannot filter on %q; fields: %s", ident.GetName(), strings.Join(names, ", "))
	}
	return f, nil
}

// value converts e to a value of f's kind.
func (c *converter) value(f *Field, e *v1alpha1.Expr) (Value, error) {
	if call := e.GetCallExpr(); call != nil {
		return nil, filterError("functions such as %s() are not supported", call.GetFunction())
	}
	// A bare word, such as TODO in status = TODO, is text.
	text, isText := "", false
	if ident := e.GetIdentExpr(); ident != nil {
		text, isText = ident.GetName(), true
	} else if k, ok := e.GetConstExpr().GetConstantKind().(*v1alpha1.Constant_StringValue); ok {
		text, isText = k.StringValue, true
	}

	switch f.Kind {
	case String:
		if !isText {
			return nil, filterError("%s is text: put the value in quotes", f.Name)
		}
		if strings.Contains(text, "*") {
			return nil, filterError("wildcards (*) are not supported")
		}
		return text, nil
	case Date:
		if !isText {
			return nil, filterError(`%s is a date: write it as "2026-01-31"`, f.Name)
		}
		if text != "" {
			if _, err := time.Parse(time.DateOnly, text); err != nil {
				return nil, filterError(`%s is a date: write it as "2026-01-31", not %q`, f.Name, text)
			}
		}
		return text, nil
	case Timestamp:
		if isText {
			if t, err := time.Parse(time.RFC3339Nano, text); err == nil {
				return t.UTC(), nil
			}
		}
		return nil, filterError(`%s is a timestamp: write it as "2026-01-31T09:00:00Z"`, f.Name)
	case Int:
		if k, ok := e.GetConstExpr().GetConstantKind().(*v1alpha1.Constant_Int64Value); ok {
			return k.Int64Value, nil
		}
		return nil, filterError("%s is an integer", f.Name)
	case Bool:
		switch {
		case isText && text == "true":
			return true, nil
		case isText && text == "false":
			return false, nil
		}
		return nil, filterError("%s is true or false", f.Name)
	case Enum:
		if isText {
			if v := f.desc.Enum().Values().ByName(protoreflect.Name(text)); v != nil {
				return int64(v.Number()), nil
			}
		}
		return nil, filterError("%s must be one of %s", f.Name, strings.Join(f.EnumValues(), ", "))
	}
	return nil, filterError("%s cannot be filtered on", f.Name)
}

// path writes a field path such as a.b.
func path(e *v1alpha1.Expr) string {
	if sel := e.GetSelectExpr(); sel != nil {
		return path(sel.GetOperand()) + "." + sel.GetField()
	}
	return e.GetIdentExpr().GetName()
}

// describe names an expression in an error message.
func describe(e *v1alpha1.Expr) string {
	switch {
	case e.GetIdentExpr() != nil:
		return fmt.Sprintf("%q", e.GetIdentExpr().GetName())
	case e.GetSelectExpr() != nil:
		return path(e)
	case e.GetConstExpr() != nil:
		return "a value on its own"
	case e.GetCallExpr() != nil:
		return e.GetCallExpr().GetFunction() + "()"
	}
	return "an expression"
}
