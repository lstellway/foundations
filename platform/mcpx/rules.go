package mcpx

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go/buf/validate"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// applyRules adds to s, fd's schema, what JSON Schema can say of the field's
// protovalidate rules (see platform/validation): maximum lengths and counts,
// uniqueness and formats. It returns the messages of custom (CEL) rules on
// the field, as sentences for its description.
//
// Rules that would reject a partial resource, such as required fields and
// minimum lengths, are left out: an Update request carries only the fields
// being changed. The server checks every rule either way.
func applyRules(s Schema, fd protoreflect.FieldDescriptor) []string {
	rules, _ := proto.GetExtension(fd.Options(), validate.E_Field).(*validate.FieldRules)
	if rules == nil {
		return nil
	}
	if fd.IsList() {
		r := rules.GetRepeated()
		if r.HasMaxItems() {
			s["maxItems"] = r.GetMaxItems()
		}
		if r.GetUnique() {
			s["uniqueItems"] = true
		}
		if items, ok := s["items"].(Schema); ok && r.HasItems() {
			doc := applyValueRules(items, r.GetItems())
			if d, ok := items["description"].(string); ok {
				doc = append(doc, d) // Such as an enum's values.
			}
			describe(items, doc...)
		}
		return celDocs(rules)
	}
	return applyValueRules(s, rules)
}

// applyValueRules applies the rules for a single value (not a list) to s.
func applyValueRules(s Schema, rules *validate.FieldRules) []string {
	if r := rules.GetString(); r != nil {
		if r.HasMaxLen() {
			s["maxLength"] = r.GetMaxLen()
		}
		if r.GetEmail() {
			s["format"] = "email"
		}
	}
	return celDocs(rules)
}

// celDocs returns the messages of rules' custom rules, as sentences: those
// written on the field, then those of predefined rules it sets, such as
// `(buf.validate.field).string.(validate.v1.date) = true`.
func celDocs(rules *validate.FieldRules) []string {
	cel := rules.GetCel()
	m := rules.ProtoReflect()
	if typed := m.WhichOneof(m.Descriptor().Oneofs().ByName("type")); typed != nil {
		m.Get(typed).Message().Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
			if fd.IsExtension() && (fd.Kind() != protoreflect.BoolKind || v.Bool()) {
				pre, _ := proto.GetExtension(fd.Options(), validate.E_Predefined).(*validate.PredefinedRules)
				cel = append(cel, pre.GetCel()...)
			}
			return true
		})
	}
	var docs []string
	for _, r := range cel {
		msg := r.GetMessage()
		if msg == "" {
			continue // The expression builds its message; nothing fixed to say.
		}
		first, size := utf8.DecodeRuneInString(msg)
		msg = string(unicode.ToUpper(first)) + msg[size:]
		if !strings.HasSuffix(msg, ".") {
			msg += "."
		}
		docs = append(docs, msg)
	}
	return docs
}
