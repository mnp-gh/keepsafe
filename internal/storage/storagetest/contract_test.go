package storagetest

import (
	"testing"

	"obsignet/internal/storage"
)

func TestStoreKeepsTheContract(t *testing.T) {
	TestStore(t, func(*testing.T) storage.Store { return &Store{} })
}

func TestNamedKeepsTheContract(t *testing.T) {
	TestNamedStore(t, func(*testing.T) storage.NamedStore { return &Named{} })
}
