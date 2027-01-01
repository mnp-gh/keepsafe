package index

import (
	"errors"
	"slices"

	"obsignet/internal/content"
)

func (index *Index) addThumbnail(with *content.Version) error {
	if with == nil || with.Thumbnail == nil {
		return errors.New("no thumbnail")
	}
	found := false
	for _, entry := range index.entries {
		versions := slices.Clone(entry.Versions)
		matched := false
		for i := range versions {
			if versions[i].SealedID() == with.SealedID() {
				versions[i].Thumbnail, matched = with.Thumbnail, true
			}
		}
		if matched {
			entry.Versions, found = versions, true
		}
	}
	if !found {
		return errors.New("no such Version")
	}
	return nil
}
