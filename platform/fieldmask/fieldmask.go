// Package fieldmask implements the update mask convention that every Update
// method follows. Masks name top-level fields by their proto names, e.g.
// "display_name".
package fieldmask

import (
	"slices"
	"strings"

	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/lstellway/foundations/platform/errs"
)

// Resolve returns the fields an update changes, given the resource from
// the request and the update_mask paths:
//
//   - No paths: every updatable field that is set in msg (non-zero scalars,
//     non-empty lists, present messages).
//   - Otherwise: the paths given, each of which must be updatable. Naming
//     a field that is unset in msg clears it.
//
// The wildcard "*" is refused: protojson rejects it in a FieldMask, so it
// would work over gRPC but not over Connect JSON or MCP.
//
// Which fields are updatable comes from the resource's proto; see
// Updatable.
func Resolve(msg proto.Message, paths []string) ([]string, error) {
	m := msg.ProtoReflect()
	updatable := Updatable(m.Descriptor())
	switch {
	case len(paths) == 0:
		fields := m.Descriptor().Fields()
		var set []string
		for _, name := range updatable {
			if m.Has(field(fields, name)) {
				set = append(set, name)
			}
		}
		return set, nil
	case slices.Contains(paths, "*"):
		return nil, errs.New(errs.InvalidArgument, `update_mask "*" is not supported; name the fields to change: %s`,
			strings.Join(updatable, ", "))
	}
	for _, path := range paths {
		if !slices.Contains(updatable, path) {
			return nil, errs.New(errs.InvalidArgument, "field %q cannot be updated; updatable fields: %s",
				path, strings.Join(updatable, ", "))
		}
	}
	return slices.Compact(slices.Sorted(slices.Values(paths))), nil
}

// Updatable returns the fields of a resource that an Update method may
// change, in field number order: those annotated REQUIRED or OPTIONAL
// (google.api.field_behavior) and not also IDENTIFIER, OUTPUT_ONLY or
// IMMUTABLE. etag is never updatable: it is sent only to check for
// conflicting changes. A field with no annotation is not updatable, so
// forgetting one cannot expose a field.
func Updatable(md protoreflect.MessageDescriptor) []string {
	var names []string
	fields := md.Fields()
	for i := range fields.Len() {
		fd := fields.Get(i)
		if fd.Name() == "etag" {
			continue
		}
		behaviors, _ := proto.GetExtension(fd.Options(), annotations.E_FieldBehavior).([]annotations.FieldBehavior)
		input, settable := false, true
		for _, b := range behaviors {
			switch b {
			case annotations.FieldBehavior_REQUIRED, annotations.FieldBehavior_OPTIONAL:
				input = true
			case annotations.FieldBehavior_IDENTIFIER, annotations.FieldBehavior_OUTPUT_ONLY, annotations.FieldBehavior_IMMUTABLE:
				settable = false
			}
		}
		if input && settable {
			names = append(names, string(fd.Name()))
		}
	}
	return names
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
