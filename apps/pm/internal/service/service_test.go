package service

import (
	"context"
	"testing"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/auth"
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
