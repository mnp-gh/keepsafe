package files

import (
	"slices"

	"obsignet/internal/content"
	"obsignet/internal/index"
	"obsignet/internal/placement"
)

// LessProtected says whether a file's newest Stored Version is kept with
// less protection than chosen for it, as far as the Index knows: a piece
// gone from an account that still answers is only found by the repair pass.
// Archived and cold files never are (#662).
func (files *Files) LessProtected(entry index.Entry) bool {
	if !files.Placing() || len(entry.Versions) == 0 {
		return false
	}
	newest := entry.Versions[len(entry.Versions)-1]
	if files.ArchivedByChoice(entry, newest) || files.Cold(entry) {
		return false
	}
	target, seen := files.schemeIn(entry.Parent), files.unlisted()
	return slices.ContainsFunc(newest.Chunks, func(chunk content.Chunk) bool { return seen.lessProtected(chunk, target) })
}

// Kept is how a file's newest Stored Version is kept, each Scheme its
// Chunks have once, and the one chosen for it: a small file's is copies
// where others are coded, and an archived or cold one's a single copy
// (#662). There is none for a folder, or a file not Stored yet.
func (files *Files) Kept(entry index.Entry) (kept []content.Scheme, chosen *content.Scheme) {
	if !files.Placing() || len(entry.Versions) == 0 {
		return nil, nil
	}
	newest := entry.Versions[len(entry.Versions)-1]
	var size int64
	for _, chunk := range newest.Chunks {
		size += chunk.Size
		scheme := placement.OneCopy
		if chunk.Placed() {
			scheme = *chunk.Scheme
		}
		if !slices.Contains(kept, scheme) {
			kept = append(kept, scheme)
		}
	}
	target := files.schemeIn(entry.Parent)
	switch {
	case files.ArchivedByChoice(entry, newest) || files.Cold(entry):
		target = placement.OneCopy
	case target.Data > 0 && size < placement.SmallFile:
		target = content.Scheme{Copies: placement.SmallCopies}
	}
	return kept, &target
}
