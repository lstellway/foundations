// Package apitest checks tests against the API's proto definitions, so a
// new RPC cannot be left out of the tests that must cover every method.
package apitest

import (
	"slices"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

// Methods returns the methods of every service in the proto package pkg
// (e.g. "pm.v1"), by method name. The package's Go code must be linked
// into the test. Method names must be unique within the package.
func Methods(t testing.TB, pkg protoreflect.FullName) map[string]protoreflect.MethodDescriptor {
	t.Helper()
	methods := map[string]protoreflect.MethodDescriptor{}
	protoregistry.GlobalFiles.RangeFilesByPackage(pkg, func(fd protoreflect.FileDescriptor) bool {
		for i := range fd.Services().Len() {
			sd := fd.Services().Get(i)
			for j := range sd.Methods().Len() {
				md := sd.Methods().Get(j)
				name := string(md.Name())
				if prev, ok := methods[name]; ok {
					t.Fatalf("apitest: %s and %s share a name", prev.FullName(), md.FullName())
				}
				methods[name] = md
			}
		}
		return true
	})
	if len(methods) == 0 {
		t.Fatalf("apitest: no services in package %s; is its Go code imported?", pkg)
	}
	return methods
}

// ReadOnly reports whether md is marked
// `option idempotency_level = NO_SIDE_EFFECTS;`.
func ReadOnly(md protoreflect.MethodDescriptor) bool {
	opts, _ := md.Options().(*descriptorpb.MethodOptions)
	return opts.GetIdempotencyLevel() == descriptorpb.MethodOptions_NO_SIDE_EFFECTS
}

// CheckCovered fails t unless names lists each of methods exactly once
// and nothing else.
func CheckCovered(t testing.TB, methods map[string]protoreflect.MethodDescriptor, names []string) {
	t.Helper()
	seen := map[string]bool{}
	for _, name := range names {
		switch {
		case methods[name] == nil:
			t.Errorf("%s is not a method of the API", name)
		case seen[name]:
			t.Errorf("%s is listed more than once", name)
		}
		seen[name] = true
	}
	var missing []string
	for name := range methods {
		if !seen[name] {
			missing = append(missing, name)
		}
	}
	slices.Sort(missing)
	for _, name := range missing {
		t.Errorf("%s is not covered", methods[name].FullName())
	}
}
