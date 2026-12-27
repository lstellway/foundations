package mcpx

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/lstellway/foundations/platform/protodoc"
)

// testFile is an API with comments, field behaviors, an enum, a oneof and
// methods of each kind, built at run time.
var testFile = func() protoreflect.FileDescriptor {
	str := descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()
	field := func(name string, number int32, behavior annotations.FieldBehavior) *descriptorpb.FieldDescriptorProto {
		opts := &descriptorpb.FieldOptions{}
		proto.SetExtension(opts, annotations.E_FieldBehavior, []annotations.FieldBehavior{behavior})
		return &descriptorpb.FieldDescriptorProto{
			Name: proto.String(name), Number: proto.Int32(number), JsonName: proto.String(name),
			Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: str, Options: opts,
		}
	}
	inOneof := func(f *descriptorpb.FieldDescriptorProto) *descriptorpb.FieldDescriptorProto {
		f.OneofIndex = proto.Int32(0)
		return f
	}
	color := field("color", 6, annotations.FieldBehavior_OPTIONAL)
	color.Type = descriptorpb.FieldDescriptorProto_TYPE_ENUM.Enum()
	color.TypeName = proto.String(".mcpx.test.Color")

	method := func(name string, level descriptorpb.MethodOptions_IdempotencyLevel) *descriptorpb.MethodDescriptorProto {
		return &descriptorpb.MethodDescriptorProto{
			Name: proto.String(name), InputType: proto.String(".mcpx.test.Thing"), OutputType: proto.String(".mcpx.test.Thing"),
			Options: &descriptorpb.MethodOptions{IdempotencyLevel: level.Enum()},
		}
	}
	const (
		unknown    = descriptorpb.MethodOptions_IDEMPOTENCY_UNKNOWN
		idempotent = descriptorpb.MethodOptions_IDEMPOTENT
		readOnly   = descriptorpb.MethodOptions_NO_SIDE_EFFECTS
	)

	file, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
		Name:       proto.String("mcpx_test.proto"),
		Package:    proto.String("mcpx.test"),
		Syntax:     proto.String("proto3"),
		Dependency: []string{"google/api/field_behavior.proto"},
		EnumType: []*descriptorpb.EnumDescriptorProto{{
			Name: proto.String("Color"),
			Value: []*descriptorpb.EnumValueDescriptorProto{
				{Name: proto.String("COLOR_UNSPECIFIED"), Number: proto.Int32(0)},
				{Name: proto.String("RED"), Number: proto.Int32(1)},
			},
		}},
		MessageType: []*descriptorpb.DescriptorProto{{
			Name: proto.String("Thing"),
			Field: []*descriptorpb.FieldDescriptorProto{
				field("title", 1, annotations.FieldBehavior_REQUIRED),
				field("state", 2, annotations.FieldBehavior_OUTPUT_ONLY),
				field("bare", 3, annotations.FieldBehavior_OPTIONAL),
				inOneof(field("before", 4, annotations.FieldBehavior_OPTIONAL)),
				inOneof(field("after", 5, annotations.FieldBehavior_OPTIONAL)),
				color,
			},
			OneofDecl: []*descriptorpb.OneofDescriptorProto{{Name: proto.String("position")}},
		}},
		Service: []*descriptorpb.ServiceDescriptorProto{{
			Name: proto.String("ThingService"),
			Method: []*descriptorpb.MethodDescriptorProto{
				method("GetThing", readOnly),
				method("CreateThing", unknown),
				method("UpdateThing", unknown),
				method("DeleteThing", idempotent),
			},
		}},
	}, protoregistry.GlobalFiles)
	if err != nil {
		panic(err)
	}
	protodoc.Register(map[string]string{
		"mcpx.test.Thing.title":  "Short summary.",
		"mcpx.test.Thing.state":  "Set by the server.",
		"mcpx.test.Thing.before": "Put it before this.",
		"mcpx.test.Thing.color":  "What color it is.",
		"mcpx.test.RED":          "Like a fire truck.",
	})
	return file
}()

func TestMessageSchemaDocs(t *testing.T) {
	props := MessageSchema(testFile.Messages().ByName("Thing"))["properties"].(Schema)

	tests := []struct {
		field, description string
		readOnly           bool
	}{
		{"title", "Short summary.", false},
		{"state", "Set by the server.", true},
		{"bare", "", false},
		{"before", "Put it before this.\n\nCannot be set together with after.", false},
		{"after", "Cannot be set together with before.", false},
		{"color", "What color it is.\n\nRED: Like a fire truck.", false},
	}
	for _, tt := range tests {
		s := props[tt.field].(Schema)
		if got, _ := s["description"].(string); got != tt.description {
			t.Errorf("%s description = %q, want %q", tt.field, got, tt.description)
		}
		if got, _ := s["readOnly"].(bool); got != tt.readOnly {
			t.Errorf("%s readOnly = %v, want %v", tt.field, got, tt.readOnly)
		}
	}
}

func TestHints(t *testing.T) {
	yes, no := true, false
	tests := []struct {
		method string
		want   mcp.ToolAnnotations
	}{
		{"GetThing", mcp.ToolAnnotations{Title: "T", ReadOnlyHint: true}},
		{"CreateThing", mcp.ToolAnnotations{Title: "T", DestructiveHint: &no}},
		{"UpdateThing", mcp.ToolAnnotations{Title: "T", DestructiveHint: &yes}},
		{"DeleteThing", mcp.ToolAnnotations{Title: "T", DestructiveHint: &yes, IdempotentHint: true}},
	}
	for _, tt := range tests {
		md := testFile.Services().Get(0).Methods().ByName(protoreflect.Name(tt.method))
		// Hints the caller set are replaced.
		given := &mcp.ToolAnnotations{Title: "T", ReadOnlyHint: true, DestructiveHint: &yes}
		if diff := cmp.Diff(&tt.want, hints(given, md)); diff != "" {
			t.Errorf("%s (-want +got):\n%s", tt.method, diff)
		}
	}
}
