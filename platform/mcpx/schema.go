package mcpx

import (
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Schema is a JSON Schema document.
type Schema = map[string]any

// MessageSchema returns a JSON Schema describing the protojson form of a
// message. Field names use their JSON names (lowerCamelCase); protojson also
// accepts the original snake_case names on input.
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
	switch {
	case fd.IsMap():
		return Schema{
			"type":                 "object",
			"additionalProperties": valueSchema(fd.MapValue(), visiting),
		}
	case fd.IsList():
		return Schema{"type": "array", "items": valueSchema(fd, visiting)}
	default:
		return valueSchema(fd, visiting)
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
	for i := range values.Len() {
		names[i] = string(values.Get(i).Name())
	}
	return Schema{"type": "string", "enum": names}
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
