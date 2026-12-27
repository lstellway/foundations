package service

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"
	"google.golang.org/protobuf/proto"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	pmv1 "github.com/lstellway/foundations/gen/pm/v1"
	"github.com/lstellway/foundations/platform/auth"
	"github.com/lstellway/foundations/platform/fieldmask"
	"github.com/lstellway/foundations/platform/pagination"
)

// ws is the workspace the business-rule tests work in.
const ws = "workspaces/w1"

// tester is the caller in the business-rule tests.
const tester = "users/tester"

// newPager returns a pager with a fresh key.
func newPager(t *testing.T) *pagination.Pager {
	t.Helper()
	p, err := pagination.NewPager(pagination.NewKey())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// allowAll lets tester do anything, so tests of business rules need not set
// up accounts. authz_test.go tests access with the real accounts service.
type allowAll struct{}

func (allowAll) Authorize(context.Context, string, accountsv1.Member_Role) (auth.Caller, error) {
	return auth.Caller{User: tester}, nil
}

// TestUpdatableFields pins the fields Update methods may change, which
// come from the protos' field_behavior annotations. Widening one is a
// decision, not a side effect of editing a proto.
func TestUpdatableFields(t *testing.T) {
	for _, tt := range []struct {
		resource proto.Message
		want     []string
	}{
		{&pmv1.Project{}, []string{"display_name", "description"}},
		{&pmv1.Issue{}, []string{"title", "description", "status", "priority", "due_date", "labels"}},
	} {
		md := tt.resource.ProtoReflect().Descriptor()
		if diff := cmp.Diff(tt.want, fieldmask.Updatable(md)); diff != "" {
			t.Errorf("%s updatable fields (-want +got):\n%s", md.FullName(), diff)
		}
	}
}
