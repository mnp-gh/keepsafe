package mirror

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"

	"keepsafe/internal/content"
	"keepsafe/internal/index"
	"keepsafe/internal/journal"
	"keepsafe/internal/keys"
	"keepsafe/internal/storage"
)

// Restore moves the drive from the Mirror into a new Storage Backend
// (ADR-0011): it rebuilds the Index from the Mirror's Journal, uploads the
// Chunks the Mirror holds, and starts the new Journal Store with a Snapshot
// recording where they are now, continuing the same chain. It returns how
// many Versions are left damaged, their Chunks having been only in the lost
// Storage Backend. Run again after a failure, it reuses the Chunks already
// uploaded.
func Restore(ctx context.Context, key keys.MasterKeys, fromContent, fromJournal, toContent, toJournal storage.Store) (damaged int, err error) {
	if existing, err := toJournal.List(ctx); err != nil || len(existing) > 0 {
		return 0, cmp.Or(err, errors.New("mirror: the new Storage Backend already holds a Journal"))
	}
	listed, err := fromJournal.List(ctx)
	if err != nil {
		return 0, err
	}
	if journal.Newest(listed) == 0 {
		return 0, errors.New("mirror: the Mirror holds no Journal")
	}
	state := index.New()
	opened, err := journal.Open(ctx, readOnly{fromJournal}, key.JournalKeys(), state)
	if err != nil {
		return 0, err
	}

	mirrored, err := byName(ctx, fromContent)
	if err != nil {
		return 0, err
	}
	refs, err := byName(ctx, toContent)
	if err != nil {
		return 0, err
	}
	for _, version := range state.Versions() {
		for _, chunk := range version.Objects() {
			from, ok := mirrored[chunk.ID]
			if _, done := refs[chunk.ID]; done || !ok {
				continue
			}
			data, err := fromContent.Get(ctx, from, 0, chunk.Size)
			if err != nil {
				return 0, err
			}
			if refs[chunk.ID], err = toContent.Put(ctx, chunk.ID, bytes.NewReader(data), chunk.Size); err != nil {
				return 0, err
			}
		}
	}
	for _, version := range state.Versions() {
		for _, chunk := range version.Chunks {
			if _, ok := refs[chunk.ID]; !ok {
				damaged++
				break
			}
		}
	}
	state.Relocate(func(chunk content.Chunk) string { return refs[chunk.ID] }) // "" for a lost one, which no Store holds
	return damaged, opened.SnapshotTo(ctx, toJournal)
}

// byName maps each object's name in store to its ref.
func byName(ctx context.Context, store storage.Store) (map[string]string, error) {
	listed, err := store.List(ctx)
	refs := map[string]string{}
	for _, object := range listed {
		refs[object.Name] = object.Ref
	}
	return refs, err
}

// readOnly keeps journal.Open from writing a Snapshot into the Mirror while
// restoring from it; the Gateway's next pass copies the new Journal there.
type readOnly struct{ storage.Store }

var errReadOnly = errors.New("mirror: read-only while restoring")

func (readOnly) Put(context.Context, string, io.Reader, int64) (string, error) {
	return "", errReadOnly
}

func (readOnly) Delete(context.Context, ...string) error { return errReadOnly }
