package mcpx

import (
	"slices"
	"strings"

	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/lstellway/foundations/platform/protodoc"
)

// Schema is a JSON Schema document.
type Schema = map[string]any

// MessageSchema returns a JSON Schema describing the protojson form of a
// message. Field names use their JSON names (lowerCamelCase); protojson also
// accepts the original snake_case names on input.
//
// Each field is described by its proto comment (see platform/protodoc), with
// enum values' comments and a note for fields in a oneof. OUTPUT_ONLY fields
// are marked readOnly. Validation rules add the limits JSON Schema can state
// (see applyRules).
func MessageSchema(md protoreflect.MessageDescriptor) Schema {
	return messageSchema(md, map[protoreflect.FullName]bool{})
}

func messageSchema(md protoreflect.MessageDescriptor, visiting map[protoreflect.FullName]bool) Schema {
	if wkt, ok := wellKnownSchema(md); ok {
		return wkt
	}
	if visiting[md.FullName()] {
		// Recursive message: stop expanding rather than loop forever.
		return Schema{"type": "object"}
	}
	visiting[md.FullName()] = true
	defer delete(visiting, md.FullName())

	props := Schema{}
	fields := md.Fields()
	for i := range fields.Len() {
		fd := fields.Get(i)
		props[fd.JSONName()] = fieldSchema(fd, visiting)
	}
	return Schema{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
	}
}

func fieldSchema(fd protoreflect.FieldDescriptor, visiting map[protoreflect.FullName]bool) Schema {
	var s Schema
	switch {
	case fd.IsMap():
		s = Schema{
			"type":                 "object",
			"additionalProperties": valueSchema(fd.MapValue(), visiting),
		}
	case fd.IsList():
		s = Schema{"type": "array", "items": valueSchema(fd, visiting)}
	default:
		s = valueSchema(fd, visiting)
	}

	// The field's own description comes first, then its rules; the type's
	// (such as an enum's values) follows.
	doc := append([]string{protodoc.Comment(fd)}, applyRules(s, fd)...)
	if o := fd.ContainingOneof(); o != nil && !o.IsSynthetic() {
		doc = append(doc, oneofNote(fd, o))
	}
	if d, ok := s["description"].(string); ok {
		doc = append(doc, d)
	}
	describe(s, doc...)

	if slices.Contains(behaviors(fd), annotations.FieldBehavior_OUTPUT_ONLY) {
		s["readOnly"] = true
	}
	return s
}

// oneofNote says which other fields fd excludes.
func oneofNote(fd protoreflect.FieldDescriptor, o protoreflect.OneofDescriptor) string {
	var others []string
	fields := o.Fields()
	for i := range fields.Len() {
		if f := fields.Get(i); f != fd {
			others = append(others, f.JSONName())
		}
	}
	return "Cannot be set together with " + strings.Join(others, " or ") + "."
}

func behaviors(fd protoreflect.FieldDescriptor) []annotations.FieldBehavior {
	return proto.GetExtension(fd.Options(), annotations.E_FieldBehavior).([]annotations.FieldBehavior)
}

// describe sets s's description to the non-empty parts of doc, one per
// paragraph.
func describe(s Schema, doc ...string) {
	doc = slices.DeleteFunc(doc, func(d string) bool { return d == "" })
	if len(doc) > 0 {
		s["description"] = strings.Join(doc, "\n\n")
	} else {
		delete(s, "description")
	}
}

func valueSchema(fd protoreflect.FieldDescriptor, visiting map[protoreflect.FullName]bool) Schema {
	switch fd.Kind() {
	case protoreflect.BoolKind:
		return Schema{"type": "boolean"}
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		return Schema{"type": "integer"}
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind,
		protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		// protojson writes 64-bit integers as strings and accepts either form.
		return Schema{"type": []string{"integer", "string"}}
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return Schema{"type": "number"}
	case protoreflect.StringKind:
		return Schema{"type": "string"}
	case protoreflect.BytesKind:
		return Schema{"type": "string", "contentEncoding": "base64"}
	case protoreflect.EnumKind:
		return enumSchema(fd.Enum())
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return messageSchema(fd.Message(), visiting)
	default:
		return Schema{}
	}
}

func enumSchema(ed protoreflect.EnumDescriptor) Schema {
	if ed.FullName() == "google.protobuf.NullValue" {
		return Schema{"type": "null"}
	}
	values := ed.Values()
	names := make([]string, values.Len())
	var docs []string
	for i := range values.Len() {
		v := values.Get(i)
		names[i] = string(v.Name())
		if doc := protodoc.Comment(v); doc != "" {
			docs = append(docs, names[i]+": "+doc)
		}
	}
	s := Schema{"type": "string", "enum": names}
	describe(s, strings.Join(docs, "\n"))
	return s
}

// wellKnownSchema covers the google.protobuf types whose JSON form differs
// from their message structure.
func wellKnownSchema(md protoreflect.MessageDescriptor) (Schema, bool) {
	switch md.FullName() {
	case "google.protobuf.Timestamp":
		return Schema{"type": "string", "format": "date-time"}, true
	case "google.protobuf.Duration":
		return Schema{"type": "string", "description": `Seconds with an "s" suffix, e.g. "1.5s".`}, true
	case "google.protobuf.FieldMask":
		return Schema{"type": "string", "description": `Comma-separated field names, e.g. "displayName,description".`}, true
	case "google.protobuf.Struct":
		return Schema{"type": "object"}, true
	case "google.protobuf.ListValue":
		return Schema{"type": "array"}, true
	case "google.protobuf.Value", "google.protobuf.Any":
		return Schema{}, true
	case "google.protobuf.Empty":
		return Schema{"type": "object", "additionalProperties": false}, true
	case "google.protobuf.BoolValue":
		return Schema{"type": "boolean"}, true
	case "google.protobuf.Int32Value", "google.protobuf.UInt32Value":
		return Schema{"type": "integer"}, true
	case "google.protobuf.Int64Value", "google.protobuf.UInt64Value":
		return Schema{"type": []string{"integer", "string"}}, true
	case "google.protobuf.FloatValue", "google.protobuf.DoubleValue":
		return Schema{"type": "number"}, true
	case "google.protobuf.StringValue":
		return Schema{"type": "string"}, true
	case "google.protobuf.BytesValue":
		return Schema{"type": "string", "contentEncoding": "base64"}, true
	default:
		return nil, false
	}
}
