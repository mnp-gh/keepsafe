package files

import (
	"slices"

	"obsignet/internal/content"
	"obsignet/internal/placement"
)

// Movement is a kind of move the repair pass makes between accounts
// (#574): each Chunk that moves is of one.
type Movement string

const (
	// Onto moves Chunks from before Storage Accounts off Telegram onto
	// them (#445).
	Onto Movement = "onto"
	// Drain moves pieces and copies off a draining account (#363).
	Drain Movement = "drain"
	// Leave moves them off accounts a Compartment no longer keeps its
	// files on (#424).
	Leave Movement = "accounts"
	// ToArchive moves archived files onto the archive account (#547).
	ToArchive Movement = "archive"
	// ToCold moves cold files onto the archive account (#548).
	ToCold Movement = "cold"
	// Convert codes stored files anew by a changed scheme (#626).
	Convert Movement = "convert"
)

// Left is what a Movement still has to move: the accounts it moves off,
// "" for Telegram, how many Versions have a Chunk or their thumbnail still
// to move, and the bytes those accounts still hold of them. For Convert,
// Bytes are the files' own, and Of those of every file it covers, converted
// or not.
type Left struct {
	From     []string
	Versions int
	Bytes    int64
	Of       int64
}

func (files *Files) movement(chunk content.Chunk, toArchive bool, wanted wanted) (kind Movement, from []string, bytes int64) {
	archive := wanted.archive[chunk.ID]
	switch {
	case toArchive && old(chunk):
		return archive, []string{placement.Overflow}, chunk.Size
	case toArchive:
		return archive, accountsOf(chunk), chunk.Size
	case old(chunk):
		return Onto, []string{placement.Overflow}, chunk.Size
	}
	size := chunk.Size
	if chunk.Scheme != nil && chunk.Scheme.Data > 0 {
		size = chunk.PieceSize()
	}
	for _, place := range chunk.Places {
		switch {
		case files.Placement.Draining(place.Account):
			kind = Drain
		case files.draining(place.Account):
			if kind == "" {
				kind = Leave
			}
		default:
			continue
		}
		bytes += size
		if !slices.Contains(from, place.Account) {
			from = append(from, place.Account)
		}
	}
	if kind == "" && files.converts(chunk, wanted) {
		return Convert, accountsOf(chunk), chunk.Size
	}
	return kind, from, bytes
}

func accountsOf(chunk content.Chunk) []string {
	var accounts []string
	for _, place := range chunk.Places {
		if !slices.Contains(accounts, place.Account) {
			accounts = append(accounts, place.Account)
		}
	}
	return accounts
}

func (files *Files) storedVersions() [][]content.Chunk {
	var versions [][]content.Chunk
	for _, version := range files.drive.Index.Versions() {
		if objects := version.Objects(); slices.ContainsFunc(objects, content.Chunk.Stored) {
			versions = append(versions, objects)
		}
	}
	return versions
}

func (files *Files) countLeft(chunks []content.Chunk, wanted wanted, versions [][]content.Chunk) map[Movement]Left {
	left := map[Movement]Left{}
	kinds := map[string]Movement{}
	var of int64
	for _, chunk := range chunks {
		if !chunk.Stored() {
			continue
		}
		if wanted.convertible(chunk) {
			of += chunk.Size
		}
		toArchive := wanted.archive[chunk.ID] != "" && !files.archived(chunk)
		if wanted.archive[chunk.ID] != "" && !toArchive {
			continue
		}
		kind, from, bytes := files.movement(chunk, toArchive, wanted)
		if kind == "" {
			continue
		}
		kinds[chunk.ID] = kind
		each := left[kind]
		each.Bytes += bytes
		for _, account := range from {
			if !slices.Contains(each.From, account) {
				each.From = append(each.From, account)
			}
		}
		left[kind] = each
	}
	for _, chunks := range versions {
		counted := map[Movement]bool{}
		for _, chunk := range chunks {
			if kind, ok := kinds[chunk.ID]; ok && !counted[kind] {
				counted[kind] = true
				each := left[kind]
				each.Versions++
				left[kind] = each
			}
		}
	}
	for kind, each := range left {
		slices.Sort(each.From)
		if kind == Convert {
			each.Of = of
		}
		left[kind] = each
	}
	return left
}

const noRoom = "not enough room on the accounts they go to"

type tries struct {
	failed map[Movement]string
	moved  map[Movement]bool
}

func (tried *tries) note(kind Movement, moved bool, why func() string, err error) {
	if kind == "" {
		return
	}
	if tried.failed == nil {
		tried.failed, tried.moved = map[Movement]string{}, map[Movement]bool{}
	}
	switch {
	case moved:
		tried.moved[kind] = true
	case err != nil:
		tried.failed[kind] = err.Error()
	default:
		tried.failed[kind] = why()
	}
}

func (tried *tries) stuck() map[Movement]string {
	for kind := range tried.moved {
		delete(tried.failed, kind)
	}
	if len(tried.failed) == 0 {
		return nil
	}
	return tried.failed
}
