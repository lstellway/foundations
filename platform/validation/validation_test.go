package validation

import (
	"errors"
	"testing"

	"buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go/buf/validate"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/lstellway/foundations/platform/errs"
)

// thing has a string field with each rule given, plus a list of tags.
func thing(t *testing.T, title *validate.FieldRules) protoreflect.MessageDescriptor {
	t.Helper()
	field := func(name string, number int32, label descriptorpb.FieldDescriptorProto_Label, rules *validate.FieldRules) *descriptorpb.FieldDescriptorProto {
		opts := &descriptorpb.FieldOptions{}
		proto.SetExtension(opts, validate.E_Field, rules)
		return &descriptorpb.FieldDescriptorProto{
			Name: proto.String(name), Number: proto.Int32(number), Label: label.Enum(),
			Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(), JsonName: proto.String(name), Options: opts,
		}
	}
	tags := validate.FieldRules_builder{
		Repeated: validate.RepeatedRules_builder{
			Items: validate.FieldRules_builder{
				String: validate.StringRules_builder{MaxLen: proto.Uint64(3)}.Build(),
			}.Build(),
		}.Build(),
	}.Build()
	file, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
		Name:       proto.String(t.Name() + ".proto"),
		Package:    proto.String("validation.test"),
		Syntax:     proto.String("proto3"),
		Dependency: []string{"buf/validate/validate.proto"},
		MessageType: []*descriptorpb.DescriptorProto{{
			Name: proto.String("Thing"),
			Field: []*descriptorpb.FieldDescriptorProto{
				field("title", 1, descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL, title),
				field("tags", 2, descriptorpb.FieldDescriptorProto_LABEL_REPEATED, tags),
			},
		}},
	}, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatal(err)
	}
	return file.Messages().Get(0)
}

func newThing(md protoreflect.MessageDescriptor, title string, tags ...string) proto.Message {
	m := dynamicpb.NewMessage(md)
	m.Set(md.Fields().ByName("title"), protoreflect.ValueOfString(title))
	list := m.Mutable(md.Fields().ByName("tags")).List()
	for _, tag := range tags {
		list.Append(protoreflect.ValueOfString(tag))
	}
	return m
}

func TestCheck(t *testing.T) {
	maxLen := validate.FieldRules_builder{
		Required: proto.Bool(true),
		String:   validate.StringRules_builder{MaxLen: proto.Uint64(5)}.Build(),
	}.Build()
	md := thing(t, maxLen)
	tests := []struct {
		name  string
		msg   proto.Message
		error string // Empty for none.
	}{
		{"valid", newThing(md, "hello", "a", "abc"), ""},
		{"missing", newThing(md, ""), "thing.title: value is required"},
		{"too long", newThing(md, "hello!"), "thing.title: must be at most 5 characters"},
		{"in a list", newThing(md, "hi", "a", "abcd"), "thing.tags[1]: must be at most 3 characters"},
		{"several", newThing(md, "hello!", "abcd"),
			"thing.title: must be at most 5 characters; thing.tags[0]: must be at most 3 characters"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Check("thing", tt.msg)
			if tt.error == "" {
				if err != nil {
					t.Fatalf("Check: %v", err)
				}
				return
			}
			var e *errs.Error
			if !errors.As(err, &e) || e.Code != errs.InvalidArgument || e.Message != tt.error {
				t.Errorf("Check = %v; want invalid_argument: %s", err, tt.error)
			}
		})
	}
}

// A rule that can't run is a bug in the proto, not a bad request.
func TestCheckBrokenRule(t *testing.T) {
	broken := validate.FieldRules_builder{
		Cel: []*validate.Rule{validate.Rule_builder{
			Id: proto.String("broken"), Expression: proto.String("this.nope()"),
		}.Build()},
	}.Build()
	err := Check("thing", newThing(thing(t, broken), "x"))
	if err == nil || errs.CodeOf(err) != errs.Internal {
		t.Errorf("Check = %v; want an internal error", err)
	}
}
