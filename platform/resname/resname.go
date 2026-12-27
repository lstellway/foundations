// Package resname parses resource names such as
// "workspaces/{workspace}/projects/{project}".
package resname

import (
	"strings"

	"github.com/lstellway/foundations/platform/errs"
)

// Parse matches name against pattern, in which each "{...}" segment stands
// for one ID, and returns the IDs in order. IDs must be non-empty and
// contain no "/". It returns an errs.InvalidArgument error that names field
// if name does not match.
func Parse(field, pattern, name string) ([]string, error) {
	want := strings.Split(pattern, "/")
	got := strings.Split(name, "/")
	ok := len(got) == len(want)
	var ids []string
	for i := 0; ok && i < len(want); i++ {
		if strings.HasPrefix(want[i], "{") {
			ok = got[i] != ""
			ids = append(ids, got[i])
		} else {
			ok = got[i] == want[i]
		}
	}
	if !ok {
		return nil, errs.New(errs.InvalidArgument, "%s must look like %q, got %q", field, pattern, name)
	}
	return ids, nil
}
