package staging

import (
	"testing"

	"obsignet/internal/content"
)

// A copy made before #356 has only source refs; a newer one has the source
// objects whole, so a copy of a Chunk on Storage Accounts finds its pieces.
func TestCopySource(t *testing.T) {
	old := &Copy{Chunks: []string{"7"}, Thumbnail: "8"}
	if old.Source(0).Ref != "7" || old.Source(-1).Ref != "8" || old.Source(0).Placed() {
		t.Errorf("old copy: %+v, %+v", old.Source(0), old.Source(-1))
	}
	placed := content.Chunk{ID: "c", Scheme: &content.Scheme{Copies: 1}, Places: []content.Place{{Account: "a", Ref: "x"}}}
	thumbnail := content.Chunk{ID: "t", Ref: "9"}
	newer := &Copy{Chunks: []string{""}, Thumbnail: "9", Sources: []content.Chunk{placed}, ThumbnailSource: &thumbnail}
	if got := newer.Source(0); !got.Placed() || got.Places[0].Ref != "x" {
		t.Errorf("newer copy's Chunk: %+v", got)
	}
	if newer.Source(-1).ID != "t" {
		t.Errorf("newer copy's thumbnail: %+v", newer.Source(-1))
	}
}
