// Package fieldmask implements the update mask convention that every Update
// method follows. Masks name top-level fields by their proto names, e.g.
// "display_name".
package fieldmask

import (
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/lstellway/foundations/platform/errs"
)

// Resolve returns the fields an update changes, given the update_mask paths
// from the request and the fields callers may update:
//
//   - No paths: every updatable field that is set in msg (non-zero scalars,
//     non-empty lists, present messages).
//   - "*": every updatable field, so fields left unset in msg are cleared.
//   - Otherwise: the paths given, each of which must be updatable.
func Resolve(msg proto.Message, paths, updatable []string) ([]string, error) {
	switch {
	case len(paths) == 0:
		m := msg.ProtoReflect()
		fields := m.Descriptor().Fields()
		var set []string
		for _, name := range updatable {
			if m.Has(field(fields, name)) {
				set = append(set, name)
			}
		}
		return set, nil
	case slices.Contains(paths, "*"):
		if len(paths) > 1 {
			return nil, errs.New(errs.InvalidArgument, `update_mask "*" cannot be combined with other fields`)
		}
		return slices.Clone(updatable), nil
	}
	for _, path := range paths {
		if !slices.Contains(updatable, path) {
			return nil, errs.New(errs.InvalidArgument, "field %q cannot be updated; updatable fields: %s",
				path, strings.Join(updatable, ", "))
		}
	}
	return slices.Compact(slices.Sorted(slices.Values(paths))), nil
}

// Apply copies the named fields from src to dst, clearing in dst any that
// are unset in src. src and dst must be the same message type, and paths
// must come from Resolve. dst never shares memory with src afterwards.
func Apply(dst, src proto.Message, paths []string) {
	s := proto.Clone(src).ProtoReflect()
	d := dst.ProtoReflect()
	fields := d.Descriptor().Fields()
	for _, path := range paths {
		fd := field(fields, path)
		if s.Has(fd) {
			d.Set(fd, s.Get(fd))
		} else {
			d.Clear(fd)
		}
	}
}

// field looks up a field the caller has named in code; a typo is a bug.
func field(fields protoreflect.FieldDescriptors, name string) protoreflect.FieldDescriptor {
	fd := fields.ByName(protoreflect.Name(name))
	if fd == nil {
		panic("fieldmask: no field " + name)
	}
	return fd
}
