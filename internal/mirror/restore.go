package mirror

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"

	"obsignet/internal/content"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/storage"
)

// Target is where a restore puts the Chunks it finds in the Mirror.
type Target interface {
	// Have are the Chunks already there from an earlier run, by ID, with
	// where they are: Ref, Scheme and Places.
	Have(ctx context.Context) (map[string]content.Chunk, error)
	// Put uploads a Chunk's sealed bytes and returns it with where it is
	// now.
	Put(ctx context.Context, chunk content.Chunk, sealed []byte) (content.Chunk, error)
}

// Restore moves the drive from the Mirror into a new Storage Backend
// (ADR-0011): it rebuilds the Index from the Mirror's Journal, puts the
// Chunks the Mirror holds into the Target made from that Index, and starts the
// new Journal Store with a Snapshot recording where they are now,
// continuing the same chain. It returns how many Versions are left damaged,
// their Chunks having been only in the lost Storage Backend. Run again after
// a failure, it reuses the Chunks already put.
func Restore(ctx context.Context, key keys.MasterKeys, fromContent, fromJournal storage.Store, to func(*index.Index) (Target, error), toJournal storage.Store) (damaged int, err error) {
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
	target, err := to(state)
	if err != nil {
		return 0, err
	}
	mirrored, err := byName(ctx, fromContent)
	if err != nil {
		return 0, err
	}
	put, err := target.Have(ctx)
	if err != nil {
		return 0, err
	}
	for _, version := range state.Versions() {
		for _, chunk := range version.Objects() {
			from, ok := mirrored[chunk.ID]
			if _, done := put[chunk.ID]; done || !ok {
				continue
			}
			data, err := fromContent.Get(ctx, from, 0, chunk.Size)
			if err != nil {
				return 0, err
			}
			if put[chunk.ID], err = target.Put(ctx, chunk, data); err != nil {
				return 0, err
			}
		}
	}
	for _, version := range state.Versions() {
		for _, chunk := range version.Chunks {
			if _, ok := put[chunk.ID]; !ok {
				damaged++
				break
			}
		}
	}
	state.Relocate(func(chunk content.Chunk) content.Chunk {
		moved := put[chunk.ID]
		chunk.Ref, chunk.Scheme, chunk.Places = moved.Ref, moved.Scheme, moved.Places
		return chunk
	})
	return damaged, opened.SnapshotTo(ctx, toJournal)
}

// Whole puts every Chunk whole into one Store, as the drive's own Content
// Store keeps them.
func Whole(store storage.Store) func(*index.Index) (Target, error) {
	return func(*index.Index) (Target, error) { return whole{store}, nil }
}

type whole struct{ store storage.Store }

func (to whole) Have(ctx context.Context) (map[string]content.Chunk, error) {
	refs, err := byName(ctx, to.store)
	have := map[string]content.Chunk{}
	for id, ref := range refs {
		have[id] = content.Chunk{ID: id, Ref: ref}
	}
	return have, err
}

func (to whole) Put(ctx context.Context, chunk content.Chunk, sealed []byte) (content.Chunk, error) {
	ref, err := to.store.Put(ctx, chunk.ID, bytes.NewReader(sealed), chunk.Size)
	chunk.Ref, chunk.Scheme, chunk.Places = ref, nil, nil
	return chunk, err
}

func byName(ctx context.Context, store storage.Store) (map[string]string, error) {
	listed, err := store.List(ctx)
	refs := map[string]string{}
	for _, object := range listed {
		refs[object.Name] = object.Ref
	}
	return refs, err
}

type readOnly struct{ storage.Store }

var errReadOnly = errors.New("mirror: read-only while restoring")

func (readOnly) Put(context.Context, string, io.Reader, int64) (string, error) {
	return "", errReadOnly
}

func (readOnly) Delete(context.Context, ...string) error { return errReadOnly }
