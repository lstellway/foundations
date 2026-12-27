package listingtest

import (
	"time"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/lstellway/foundations/platform/listing"
)

// Task is a message type with a field of every kind listing supports, for
// testing listing code without depending on any app's protos. Its fields:
// name, title (String), state (Enum), points (Int), done (Bool), due_date
// (Date), tags (repeated String), create_time (Timestamp), and secret, which
// TaskSchema does not allow in filters or order_by.
var Task = func() protoreflect.MessageDescriptor {
	var fdp descriptorpb.FileDescriptorProto
	err := prototext.Unmarshal([]byte(`
		name: "listingtest/task.proto" package: "listingtest" syntax: "proto3"
		dependency: "google/protobuf/timestamp.proto"
		message_type {
			name: "Task"
			field { name: "name" number: 1 type: TYPE_STRING }
			field { name: "title" number: 2 type: TYPE_STRING }
			field { name: "state" number: 3 type: TYPE_ENUM type_name: ".listingtest.Task.State" }
			field { name: "points" number: 4 type: TYPE_INT32 }
			field { name: "done" number: 5 type: TYPE_BOOL }
			field { name: "due_date" number: 6 type: TYPE_STRING }
			field { name: "tags" number: 7 type: TYPE_STRING label: LABEL_REPEATED }
			field { name: "create_time" number: 8 type: TYPE_MESSAGE type_name: ".google.protobuf.Timestamp" }
			field { name: "secret" number: 9 type: TYPE_STRING }
			enum_type {
				name: "State"
				value { name: "STATE_UNSPECIFIED" number: 0 }
				value { name: "STATE_OPEN" number: 1 }
				value { name: "STATE_CLOSED" number: 2 }
			}
		}`), &fdp)
	if err != nil {
		panic(err)
	}
	fd, err := protodesc.NewFile(&fdp, protoregistry.GlobalFiles)
	if err != nil {
		panic(err)
	}
	return fd.Messages().Get(0)
}()

// TaskSchema allows every Task field but secret, and sorts by create_time
// desc by default.
var TaskSchema = listing.NewSchema(dynamicpb.NewMessage(Task), listing.Options{
	Filter:       []string{"title", "state", "points", "done", "due_date", "tags", "create_time"},
	Sort:         []string{"title", "state", "points", "done", "due_date", "create_time"},
	DefaultOrder: "create_time desc",
	Dates:        []string{"due_date"},
})

// TaskEpoch is the create_time of a Task created at offset 0.
var TaskEpoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// TaskFields are the values of a Task.
type TaskFields struct {
	Name, Title, State, DueDate string
	Points                      int32
	Done                        bool
	Tags                        []string
	Created                     time.Duration // after TaskEpoch
}

// NewTask returns a Task with the given values.
func NewTask(f TaskFields) proto.Message {
	m := dynamicpb.NewMessage(Task)
	fields := Task.Fields()
	set := func(name string, v protoreflect.Value) { m.Set(fields.ByName(protoreflect.Name(name)), v) }
	set("name", protoreflect.ValueOfString(f.Name))
	set("title", protoreflect.ValueOfString(f.Title))
	if f.State != "" {
		set("state", protoreflect.ValueOfEnum(fields.ByName("state").Enum().Values().ByName(protoreflect.Name(f.State)).Number()))
	}
	set("points", protoreflect.ValueOfInt32(f.Points))
	set("done", protoreflect.ValueOfBool(f.Done))
	set("due_date", protoreflect.ValueOfString(f.DueDate))
	tags := m.Mutable(fields.ByName("tags")).List()
	for _, tag := range f.Tags {
		tags.Append(protoreflect.ValueOfString(tag))
	}
	set("create_time", protoreflect.ValueOfMessage(timestamppb.New(TaskEpoch.Add(f.Created)).ProtoReflect()))
	set("secret", protoreflect.ValueOfString("hidden"))
	return m
}

// Tasks returns six tasks with ties in every field, unset values and empty
// lists.
func Tasks() []proto.Message {
	return []proto.Message{
		NewTask(TaskFields{Name: "tasks/01", Title: "Write", State: "STATE_OPEN", Points: 3, DueDate: "2026-02-01", Tags: []string{"docs"}, Created: 1}),
		NewTask(TaskFields{Name: "tasks/02", Title: "Review", State: "STATE_OPEN", Points: 1, Tags: []string{"docs", "urgent"}, Created: 2}),
		NewTask(TaskFields{Name: "tasks/03", Title: "Write", State: "STATE_CLOSED", Points: 5, Done: true, DueDate: "2026-01-15", Created: 2}),
		NewTask(TaskFields{Name: "tasks/04", Title: "Ship", Points: 1, DueDate: "2026-02-01", Tags: []string{"release"}, Created: 3}),
		NewTask(TaskFields{Name: "tasks/05", Title: "", State: "STATE_CLOSED", Points: -2, Done: true, Tags: []string{"urgent"}, Created: 4}),
		NewTask(TaskFields{Name: "tasks/06", Title: "review", State: "STATE_OPEN", Points: 3, DueDate: "2026-03-10", Created: time.Hour}),
	}
}
