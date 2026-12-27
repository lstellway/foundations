package resname

import (
	"slices"
	"testing"

	"github.com/lstellway/foundations/platform/errs"
)

func TestParse(t *testing.T) {
	const pattern = "workspaces/{workspace}/projects/{project}"
	ids, err := Parse("name", pattern, "workspaces/w/projects/p")
	if err != nil || !slices.Equal(ids, []string{"w", "p"}) {
		t.Errorf("Parse = %v, %v; want [w p]", ids, err)
	}
	for _, name := range []string{
		"", "workspaces/w", "workspaces/w/projects/", "workspaces//projects/p",
		"workspaces/w/projects/p/issues/1", "spaces/w/projects/p", "workspaces/w/issues/p",
	} {
		_, err := Parse("name", pattern, name)
		if errs.CodeOf(err) != errs.InvalidArgument {
			t.Errorf("Parse(%q) error = %v, want invalid_argument", name, err)
		}
	}
}
