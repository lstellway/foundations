package fieldmask

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"google.golang.org/protobuf/testing/protocmp"
	"google.golang.org/protobuf/types/known/apipb"
	"google.golang.org/protobuf/types/known/sourcecontextpb"

	"github.com/lstellway/foundations/platform/errs"
)

// apipb.Api stands in for an API resource: it has scalar, list and message
// fields.
var updatable = []string{"name", "version", "methods", "source_context"}

func TestResolve(t *testing.T) {
	msg := &apipb.Api{Name: "n", Methods: []*apipb.Method{{Name: "m"}}}
	tests := []struct {
		name  string
		paths []string
		want  []string
	}{
		{"empty mask picks set fields", nil, []string{"name", "methods"}},
		{"star picks all", []string{"*"}, updatable},
		{"explicit", []string{"version", "name"}, []string{"name", "version"}},
		{"duplicates removed", []string{"name", "name"}, []string{"name"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Resolve(msg, tt.paths, updatable)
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
		{"syntax"},                   // not updatable
		{"unknown"},                  // no such field
		{"*", "name"},                // star combined
		{"source_context.file_name"}, // nested paths are not supported
	} {
		_, err := Resolve(&apipb.Api{}, paths, updatable)
		if errs.CodeOf(err) != errs.InvalidArgument {
			t.Errorf("Resolve(%q) error = %v, want invalid_argument", paths, err)
		}
	}
}

func TestApply(t *testing.T) {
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
