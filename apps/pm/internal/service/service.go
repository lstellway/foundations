// Package service is the pm app's API layer. It implements the methods
// defined in proto/pm/v1 and holds every business rule: validation,
// defaults, resource names, update masks, ordering and concurrency checks.
//
// It does not know which protocol is calling it. It reports problems as
// errs.Error values, which each protocol adapter translates.
package service

import (
	"crypto/rand"

	"github.com/lstellway/foundations/platform/errs"
)

// resource is what every API resource has.
type resource interface {
	GetName() string
	GetEtag() string
}

// checkEtag fails if the caller sent an etag that no longer matches.
func checkEtag(etag string, current resource) error {
	if etag != "" && etag != current.GetEtag() {
		return errs.New(errs.Aborted, "%q was changed by another request; fetch it and retry", current.GetName())
	}
	return nil
}

// newEtag returns a random value; etags are compared, never parsed.
func newEtag() string { return rand.Text() }
