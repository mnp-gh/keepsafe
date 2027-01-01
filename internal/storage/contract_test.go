package storage_test

import (
	"testing"

	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

func TestByNameKeepsTheContract(t *testing.T) {
	storagetest.TestNamedStore(t, func(*testing.T) storage.Store { return storage.ByName(&storagetest.Store{}) })
}

func TestBothKeepsTheContract(t *testing.T) {
	storagetest.TestNamedStore(t, func(*testing.T) storage.Store { return storage.Both(&storagetest.Named{}, &storagetest.Named{}) })
}
