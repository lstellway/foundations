// Package protodoc makes the comments in proto/ available at run time.
//
// Generated Go code keeps no proto comments, so protoc-gen-go-doc writes a
// file next to each .pb.go file that registers them here. Importing a
// generated package is enough to make its comments available.
package protodoc

import (
	"fmt"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// docs maps full names to comments. It is written only by init functions,
// which finish before any other code runs, so reads need no lock.
var docs = map[protoreflect.FullName]string{}

// Comment returns the comment above d in its proto file, with api-linter
// notes removed, or "" if it has none.
func Comment(d protoreflect.Descriptor) string {
	return docs[d.FullName()]
}

// Register records comments by full name. Only generated code calls it, from
// an init function.
func Register(comments map[string]string) {
	for name, doc := range comments {
		if _, ok := docs[protoreflect.FullName(name)]; ok {
			panic(fmt.Sprintf("protodoc: %s registered twice", name))
		}
		docs[protoreflect.FullName(name)] = doc
	}
}
