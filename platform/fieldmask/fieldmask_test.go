package fieldmask

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/testing/protocmp"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/apipb"
	"google.golang.org/protobuf/types/known/sourcecontextpb"

	"github.com/lstellway/foundations/platform/errs"
)

// thing is a resource with every kind of field behavior.
var thing = func() protoreflect.MessageDescriptor {
	field := func(name string, number int32, label descriptorpb.FieldDescriptorProto_Label, behaviors ...annotations.FieldBehavior) *descriptorpb.FieldDescriptorProto {
		opts := &descriptorpb.FieldOptions{}
		if len(behaviors) > 0 {
			proto.SetExtension(opts, annotations.E_FieldBehavior, behaviors)
		}
		return &descriptorpb.FieldDescriptorProto{
			Name: proto.String(name), Number: proto.Int32(number), Label: label.Enum(),
			Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(), JsonName: proto.String(name), Options: opts,
		}
	}
	const (
		one  = descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL
		many = descriptorpb.FieldDescriptorProto_LABEL_REPEATED
	)
	file, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
		Name:    proto.String("fieldmask_test.proto"),
		Package: proto.String("fieldmask.test"),
		Syntax:  proto.String("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{{
			Name: proto.String("Thing"),
			Field: []*descriptorpb.FieldDescriptorProto{
				field("name", 1, one, annotations.FieldBehavior_IDENTIFIER),
				field("title", 2, one, annotations.FieldBehavior_REQUIRED),
				field("notes", 3, one, annotations.FieldBehavior_OPTIONAL),
				field("tags", 4, many, annotations.FieldBehavior_OPTIONAL),
				field("owner", 5, one, annotations.FieldBehavior_REQUIRED, annotations.FieldBehavior_IMMUTABLE),
				field("state", 6, one, annotations.FieldBehavior_OUTPUT_ONLY),
				field("etag", 7, one, annotations.FieldBehavior_OPTIONAL),
				field("unmarked", 8, one),
			},
		}},
	}, nil)
	if err != nil {
		panic(err)
	}
	return file.Messages().Get(0)
}()

// newThing returns a Thing with the given string fields set.
func newThing(fields map[string]string) proto.Message {
	m := dynamicpb.NewMessage(thing)
	for name, v := range fields {
		fd := thing.Fields().ByName(protoreflect.Name(name))
		if fd.IsList() {
			m.Mutable(fd).List().Append(protoreflect.ValueOfString(v))
		} else {
			m.Set(fd, protoreflect.ValueOfString(v))
		}
	}
	return m
}

func TestUpdatable(t *testing.T) {
	want := []string{"title", "notes", "tags"}
	if diff := cmp.Diff(want, Updatable(thing)); diff != "" {
		t.Errorf("mismatch (-want +got):\n%s", diff)
	}
}

func TestResolve(t *testing.T) {
	// Every field is set, so only the updatable ones are picked.
	msg := newThing(map[string]string{
		"name": "n", "title": "t", "tags": "x", "owner": "o", "state": "s", "etag": "e", "unmarked": "u",
	})
	tests := []struct {
		name  string
		paths []string
		want  []string
	}{
		{"empty mask picks set updatable fields", nil, []string{"title", "tags"}},
		{"star picks all updatable", []string{"*"}, []string{"title", "notes", "tags"}},
		{"explicit", []string{"tags", "notes"}, []string{"notes", "tags"}},
		{"duplicates removed", []string{"title", "title"}, []string{"title"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Resolve(msg, tt.paths)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestResolveErrors(t *testing.T) {
	for _, paths := range [][]string{
		{"name"},     // identifier
		{"owner"},    // immutable
		{"state"},    // output only
		{"etag"},     // concurrency check, not data
		{"unmarked"}, // no behavior annotated
		{"unknown"},  // no such field
		{"*", "title"},
		{"title.text"}, // nested paths are not supported
	} {
		_, err := Resolve(newThing(nil), paths)
		if errs.CodeOf(err) != errs.InvalidArgument {
			t.Errorf("Resolve(%q) error = %v, want invalid_argument", paths, err)
		}
	}
}

func TestApply(t *testing.T) {
	// apipb.Api has scalar, list and message fields.
	dst := &apipb.Api{
		Name:          "old",
		Version:       "v1",
		Methods:       []*apipb.Method{{Name: "old"}},
		SourceContext: &sourcecontextpb.SourceContext{FileName: "old.proto"},
	}
	src := &apipb.Api{
		Name:          "new",
		Methods:       []*apipb.Method{{Name: "new"}},
		SourceContext: &sourcecontextpb.SourceContext{FileName: "new.proto"},
	}
	Apply(dst, src, []string{"name", "version", "methods"})

	want := &apipb.Api{
		Name:          "new",
		Version:       "", // unset in src, so cleared
		Methods:       []*apipb.Method{{Name: "new"}},
		SourceContext: &sourcecontextpb.SourceContext{FileName: "old.proto"}, // not in paths
	}
	if diff := cmp.Diff(want, dst, protocmp.Transform()); diff != "" {
		t.Errorf("mismatch (-want +got):\n%s", diff)
	}

	// dst must not share memory with src.
	src.Methods[0].Name = "changed"
	if dst.Methods[0].Name != "new" {
		t.Error("dst aliases src")
	}
}
