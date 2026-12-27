package mcpx

import (
	"testing"

	"buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go/buf/validate"
	"github.com/google/go-cmp/cmp"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	validatev1 "github.com/lstellway/foundations/gen/validate/v1"
	"github.com/lstellway/foundations/platform/protodoc"
)

// testFile is an API with comments, field behaviors, validation rules, an
// enum, a oneof and methods of each kind, built at run time.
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
	withRules := func(f *descriptorpb.FieldDescriptorProto, rules *validate.FieldRules) *descriptorpb.FieldDescriptorProto {
		proto.SetExtension(f.Options, validate.E_Field, rules)
		return f
	}
	notBlank := validate.Rule_builder{
		Id: proto.String("not_blank"), Message: proto.String("must not be blank"), Expression: proto.String("this.trim() != ''"),
	}.Build()
	title := withRules(field("title", 1, annotations.FieldBehavior_REQUIRED), validate.FieldRules_builder{
		Required: proto.Bool(true),
		String:   validate.StringRules_builder{MinLen: proto.Uint64(2), MaxLen: proto.Uint64(50)}.Build(),
		Cel:      []*validate.Rule{notBlank},
	}.Build())
	email := withRules(field("email", 7, annotations.FieldBehavior_OPTIONAL), validate.FieldRules_builder{
		String: validate.StringRules_builder{Email: proto.Bool(true)}.Build(),
	}.Build())
	tags := withRules(field("tags", 8, annotations.FieldBehavior_OPTIONAL), validate.FieldRules_builder{
		Repeated: validate.RepeatedRules_builder{
			MaxItems: proto.Uint64(3),
			Unique:   proto.Bool(true),
			Items: validate.FieldRules_builder{
				String: validate.StringRules_builder{MaxLen: proto.Uint64(10)}.Build(),
				Cel:    []*validate.Rule{notBlank},
			}.Build(),
		}.Build(),
	}.Build())
	tags.Label = descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum()
	colors := withRules(field("colors", 9, annotations.FieldBehavior_OPTIONAL), validate.FieldRules_builder{
		Repeated: validate.RepeatedRules_builder{
			Items: validate.FieldRules_builder{Enum: validate.EnumRules_builder{DefinedOnly: proto.Bool(true)}.Build()}.Build(),
		}.Build(),
	}.Build())
	// Predefined rules: one set, one turned off.
	date := func(on bool) *validate.FieldRules {
		r := &validate.StringRules{}
		proto.SetExtension(r, validatev1.E_Date, on)
		return validate.FieldRules_builder{String: r}.Build()
	}
	due := withRules(field("due", 10, annotations.FieldBehavior_OPTIONAL), date(true))
	start := withRules(field("start", 11, annotations.FieldBehavior_OPTIONAL), date(false))
	colors.Label = descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum()
	colors.Type = descriptorpb.FieldDescriptorProto_TYPE_ENUM.Enum()
	colors.TypeName = proto.String(".mcpx.test.Color")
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
		Dependency: []string{"google/api/field_behavior.proto", "buf/validate/validate.proto"},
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
				title,
				field("state", 2, annotations.FieldBehavior_OUTPUT_ONLY),
				field("bare", 3, annotations.FieldBehavior_OPTIONAL),
				inOneof(field("before", 4, annotations.FieldBehavior_OPTIONAL)),
				inOneof(field("after", 5, annotations.FieldBehavior_OPTIONAL)),
				color,
				email,
				tags,
				colors,
				due,
				start,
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
		{"title", "Short summary.\n\nMust not be blank.", false},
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

func TestMessageSchemaRules(t *testing.T) {
	props := MessageSchema(testFile.Messages().ByName("Thing"))["properties"].(Schema)
	enum := enumSchema(testFile.Enums().ByName("Color"))
	want := Schema{
		// No minLength: an Update request may leave title out.
		"title": Schema{"type": "string", "maxLength": uint64(50), "description": "Short summary.\n\nMust not be blank."},
		"email": Schema{"type": "string", "format": "email"},
		"tags": Schema{
			"type": "array", "maxItems": uint64(3), "uniqueItems": true,
			"items": Schema{"type": "string", "maxLength": uint64(10), "description": "Must not be blank."},
		},
		// Rules without a schema keyword keep the type's description.
		"colors": Schema{"type": "array", "items": enum},
		"due":    Schema{"type": "string", "description": `Must be a date like "2026-12-31".`},
		"start":  Schema{"type": "string"},
	}
	for field, w := range want {
		if diff := cmp.Diff(w, props[field]); diff != "" {
			t.Errorf("%s (-want +got):\n%s", field, diff)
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
