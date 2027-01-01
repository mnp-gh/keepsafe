package files

import (
	"context"
	"crypto/rand"
	"log"
	"slices"

	"obsignet/internal/content"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/staging"
)

// Reseal is how Copy seals again what it copies between spaces sealed
// differently: Keys gives the source's and this space's keys when a file's
// turn comes (clear both), and Run runs each file's copy in the background.
type Reseal struct {
	Keys func() (from, to keys.MasterKeys, err error)
	Run  func(func(context.Context))
}

const resealPiece = 4 << 20

type copier struct{ files *Files }

func (c copier) copy(ctx context.Context, from *Files, space string, id, parent journal.EntryID, name string, reseal *Reseal) (journal.EntryID, []journal.EntryID, error) {
	files := c.files
	entry, ok := from.Entry(id)
	if !ok || !entry.Trashed.IsZero() {
		return "", nil, ErrNotFound
	}
	if !entry.Folder {
		if len(entry.Versions) == 0 {
			return "", []journal.EntryID{id}, nil
		}
		if !files.isFolder(parent) {
			return "", nil, ErrNotFolder
		}
		newest := entry.Versions[len(entry.Versions)-1].Version
		if reseal != nil {
			copyID := journal.EntryID(rand.Text())
			reseal.Run(func(ctx context.Context) {
				if err := c.resealed(ctx, from, reseal, id, newest, copyID, parent, name); err != nil {
					log.Printf("Copy of %s, sealed again: %v", id, err)
				}
			})
			return copyID, nil, nil
		}
		copied := &staging.Copy{From: space}
		version := staging.Version{Version: newest.Shared(rand.Text()), Entry: journal.EntryID(rand.Text()), New: true, Parent: parent, Name: name, Copy: copied}
		version.Chunks = slices.Clone(version.Chunks)
		for i, chunk := range version.Chunks {
			copied.Chunks = append(copied.Chunks, chunk.Ref)
			copied.Sources = append(copied.Sources, chunk)
			version.Chunks[i] = unstored(chunk)
		}
		if version.Thumbnail != nil {
			source := *version.Thumbnail
			copied.Thumbnail, copied.ThumbnailSource = source.Ref, &source
			thumbnail := unstored(source)
			version.Thumbnail = &thumbnail
		}
		return version.Entry, nil, files.staging.AddCopy(version)
	}
	folder, err := files.MakeFolder(ctx, parent, name, "")
	if err != nil {
		return "", nil, err
	}
	children, err := from.Children(id)
	if err != nil {
		return "", nil, err
	}
	var leftOut []journal.EntryID
	for _, child := range children {
		_, left, err := c.copy(ctx, from, space, child.ID, folder, child.Name, reseal)
		if err != nil {
			return "", nil, err
		}
		leftOut = append(leftOut, left...)
	}
	return folder, leftOut, nil
}

func (c copier) resealed(ctx context.Context, from *Files, reseal *Reseal, id journal.EntryID, version content.Version, copyID, parent journal.EntryID, name string) error {
	files := c.files
	fromKey, toKey, err := reseal.Keys()
	if err != nil {
		return err
	}
	defer fromKey.Clear()
	defer toKey.Clear()
	thumbnail, err := from.Thumbnail(ctx, fromKey, id, version.ID)
	if err != nil {
		thumbnail = nil
	}
	if !files.isFolder(parent) {
		return ErrNotFolder
	}
	upload, err := files.staging.Begin(toKey, staging.Version{Entry: copyID, New: true, Parent: parent, Name: name, Version: content.Version{Protected: version.Protected}}, version.Size, thumbnail)
	if err != nil {
		return err
	}
	for offset := int64(0); offset < version.Size; offset += resealPiece {
		plaintext, err := content.ReadFrom(from.Chunks(ctx, version.ID), fromKey, version, offset, min(resealPiece, version.Size-offset))
		if err == nil {
			_, err = upload.Write(plaintext)
		}
		clear(plaintext)
		if err != nil {
			upload.Abort()
			return err
		}
	}
	return upload.Commit()
}

func unstored(chunk content.Chunk) content.Chunk {
	chunk.Ref, chunk.Scheme, chunk.Places, chunk.SHA256 = "", nil, nil, ""
	return chunk
}
