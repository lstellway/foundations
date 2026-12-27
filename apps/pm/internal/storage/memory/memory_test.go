package memory

import (
	"testing"

	"github.com/lstellway/foundations/apps/pm/internal/storage"
	"github.com/lstellway/foundations/apps/pm/internal/storage/storagetest"
	"github.com/lstellway/foundations/platform/memdb"
)

func TestStore(t *testing.T) {
	storagetest.Run(t, func(t *testing.T) storage.Store { return New(new(memdb.DB)) })
}
