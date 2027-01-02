package index

import (
	"errors"
	"slices"

	"obsignet/internal/content"
)

func (index *Index) replace(with *content.Chunk) error {
	if with == nil {
		return errors.New("no Chunk")
	}
	found := false
	for _, entry := range index.entries {
		var versions []Version
		for i, version := range entry.Versions {
			at := slices.IndexFunc(version.Objects(), func(chunk content.Chunk) bool { return chunk.ID == with.ID && chunk.Size == with.Size })
			if at < 0 {
				continue
			}
			if versions == nil {
				versions = slices.Clone(entry.Versions)
			}
			if at == len(version.Chunks) {
				thumbnail := *with
				versions[i].Thumbnail = &thumbnail
				continue
			}
			versions[i].Chunks = slices.Clone(version.Chunks)
			versions[i].Chunks[at] = *with
		}
		if versions != nil {
			entry.Versions, found = versions, true
		}
	}
	if !found {
		return errors.New("no such Chunk")
	}
	return nil
}
