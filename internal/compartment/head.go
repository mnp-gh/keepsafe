package compartment

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"

	"obsignet/internal/keys"
	"obsignet/internal/seal"
	"obsignet/internal/storage"
)

// ResealHeader seals "h" and "n" again if either is in an older format than
// key seals (#266): the new ones are put first, then the old ones deleted,
// so the Compartment is always found with its name.
func (compartment *Compartment) ResealHeader(ctx context.Context, key keys.MasterKeys) error {
	compartment.headMu.Lock()
	defer compartment.headMu.Unlock()
	journalStore := compartment.journalStore()
	objects, err := journalStore.List(ctx)
	if err != nil {
		return err
	}
	var old []string
	hasName := false
	for _, object := range objects {
		if object.Name != headerName && object.Name != nameName {
			continue
		}
		first, err := journalStore.Get(ctx, object.Ref, 0, 1)
		if err != nil {
			return err
		}
		if key.CompartmentHeaderKeys().Outdated(first) {
			old = append(old, object.Ref)
			hasName = hasName || object.Name == nameName
		}
	}
	if len(old) == 0 {
		return nil
	}
	if hasName {
		if err := put(ctx, journalStore, key.CompartmentNameKeys(), nameName, nameContext(compartment.ID), []byte(compartment.sealedName())); err != nil {
			return err
		}
	}
	plaintext, err := json.Marshal(compartment.closed.header)
	if err != nil {
		return err
	}
	if err := put(ctx, journalStore, key.CompartmentHeaderKeys(), headerName, headerContext, plaintext); err != nil {
		return err
	}
	return journalStore.Delete(ctx, replaced(old, headerName, nameName)...)
}

func copyHead(ctx context.Context, from, to storage.Store) error {
	objects, err := from.List(ctx)
	if err != nil {
		return err
	}
	for _, object := range objects {
		if object.Name != headerName && object.Name != nameName {
			continue
		}
		data, err := from.Get(ctx, object.Ref, 0, object.Size)
		if err != nil {
			return err
		}
		if _, err := to.Put(ctx, object.Name, bytes.NewReader(data), int64(len(data))); err != nil {
			return err
		}
	}
	return nil
}

func put(ctx context.Context, store storage.Store, sealKeys seal.Keys, object string, context, plaintext []byte) error {
	sealed, err := seal.Seal(sealKeys, keys.Epoch, context, plaintext)
	if err != nil {
		return err
	}
	_, err = store.Put(ctx, object, bytes.NewReader(sealed), int64(len(sealed)))
	return err
}

func drivesOwn(key keys.MasterKeys, title string) bool {
	return slices.Contains([]string{key.ContentStoreName(), key.JournalStoreName(), key.JournalCopyStoreName()}, title)
}
