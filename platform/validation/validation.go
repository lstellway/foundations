// Package validation checks messages against the rules written in their
// protos, as protovalidate options such as
// `(buf.validate.field).string.max_len = 200`.
//
// Rules go on resource messages (Issue, User), not on requests: an Update
// request carries only the fields being changed, so the service checks the
// resource it is about to save, after filling defaults or merging the
// update. Rules that a proto can't state (a real calendar date, a time in
// the future, anything that needs storage) stay in the service.
package validation

import (
	"errors"
	"fmt"
	"strings"

	"buf.build/go/protovalidate"
	"google.golang.org/protobuf/proto"

	"github.com/lstellway/foundations/platform/errs"
)

// Check validates m against its rules. On failure it returns an
// errs.InvalidArgument error naming each broken rule's field under field,
// the name of m in the request, such as "issue.title: value is required".
func Check(field string, m proto.Message) error {
	err := protovalidate.Validate(m)
	var invalid *protovalidate.ValidationError
	switch {
	case err == nil:
		return nil
	case !errors.As(err, &invalid):
		// The rules themselves are broken, such as a CEL expression that
		// doesn't compile. That's our bug, not the caller's.
		return fmt.Errorf("validate %s: %w", field, err)
	}
	problems := make([]string, len(invalid.Violations))
	for i, v := range invalid.Violations {
		path := field
		if p := protovalidate.FieldPathString(v.Proto.GetField()); p != "" {
			path += "." + p
		}
		msg := v.Proto.GetMessage()
		if msg == "" {
			msg = "breaks rule " + v.Proto.GetRuleId()
		}
		problems[i] = path + ": " + msg
	}
	return errs.New(errs.InvalidArgument, "%s", strings.Join(problems, "; "))
}
