package memory

import (
	"testing"

	"github.com/lstellway/foundations/platform/accounts/storage"
	"github.com/lstellway/foundations/platform/accounts/storage/storagetest"
	"github.com/lstellway/foundations/platform/memdb"
)

func TestStore(t *testing.T) {
	storagetest.Run(t, func(t *testing.T) storage.Store { return New(new(memdb.DB)) })
}
