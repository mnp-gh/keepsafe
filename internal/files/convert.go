package files

import (
	"context"

	"obsignet/internal/content"
	"obsignet/internal/journal"
	"obsignet/internal/placement"
)

type wanted struct {
	targets map[string]content.Scheme
	archive map[string]Movement
	follows map[string]bool
	folders map[string]journal.EntryID
	left    map[string]bool
}

// Converting says whether files already stored are being converted to
// Scheme (#626).
func (files *Files) Converting() bool { return files.drive.Index.Converting() }

// SetScheme records how new files here are kept, and whether those already
// stored are converted to it by the repair pass (#626). Without convert
// they stay as they are, unless One copy and a forced move make them one
// (#607). Folders with their own choice, and archived and cold files, stay
// as they are either way.
func (files *Files) SetScheme(ctx context.Context, scheme content.Scheme, convert bool) error {
	files.converting.Lock()
	defer files.converting.Unlock()
	return files.drive.Record(ctx, journal.Change{Kind: journal.Protect, Scheme: &scheme, Convert: convert})
}

// ConvertBytes is how many bytes of stored files converting to each of
// schemes would convert (#626).
func (files *Files) ConvertBytes(schemes []content.Scheme) []int64 {
	bytes := make([]int64, len(schemes))
	chunks, wanted := files.chunksAndSchemes()
	for _, chunk := range chunks {
		for i, scheme := range schemes {
			if wanted.convertible(chunk) && otherwise(chunk, scheme) {
				bytes[i] += chunk.Size
			}
		}
	}
	return bytes
}

func (files *Files) doneConverting(ctx context.Context) error {
	files.converting.Lock()
	defer files.converting.Unlock()
	scheme := files.Scheme()
	if !files.Converting() || files.ConvertBytes([]content.Scheme{scheme})[0] > 0 {
		return nil
	}
	return files.drive.Record(ctx, journal.Change{Kind: journal.Protect, Scheme: &scheme})
}

func (wanted wanted) convertible(chunk content.Chunk) bool {
	return chunk.Placed() && wanted.follows[chunk.ID] && wanted.archive[chunk.ID] == ""
}

func (files *Files) converts(chunk content.Chunk, wanted wanted) bool {
	return wanted.convertible(chunk) && files.Converting() && otherwise(chunk, files.Scheme())
}

func otherwise(chunk content.Chunk, scheme content.Scheme) bool {
	if scheme.Data > 0 && chunk.Size < placement.SmallFile && chunk.Scheme.Copies == placement.SmallCopies {
		return false
	}
	return *chunk.Scheme != scheme
}

func (files *Files) convertLayout(chunk content.Chunk, folder journal.EntryID) (scheme content.Scheme, targets []string, from []int, ok bool) {
	target := files.Scheme()
	plan, err := files.choose([]int64{chunk.Size}, files.Rooms(), folder, target)
	if err != nil || target != placement.OneCopy && !achieves(plan, target, chunk.Size) {
		return
	}
	return *plan.Scheme, plan.Accounts, anew(len(plan.Accounts)), true
}
