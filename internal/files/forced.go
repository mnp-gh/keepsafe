package files

import (
	"fmt"
	"slices"

	"obsignet/internal/content"
	"obsignet/internal/placement"
)

func (files *Files) mergeForced(chunk content.Chunk, target content.Scheme, targets []string, from []int, seen seen) (to []string, kept []int, ok bool) {
	if target != placement.OneCopy || len(chunk.Places) < 2 {
		return nil, nil, false
	}
	homeless := func(place content.Place) bool { return seen.lost(place) || seen.draining(place.Account) }
	unmoved := false
	for i, place := range chunk.Places {
		unmoved = unmoved || from[i] >= 0 && targets[i] == place.Account && homeless(place)
	}
	if !unmoved {
		return nil, nil, false
	}
	if chunk.Scheme.Copies > 0 {
		if i := slices.IndexFunc(chunk.Places, func(place content.Place) bool { return !homeless(place) }); i >= 0 {
			return []string{chunk.Places[i].Account}, []int{i}, true
		}
	}
	for _, room := range files.Rooms() {
		if room.Room >= chunk.Size && !seen.delisted(room.ID) && !seen.draining(room.ID) {
			return []string{room.ID}, []int{-1}, true
		}
	}
	return nil, nil, false
}

func (files *Files) whyUnmoved(chunk content.Chunk, target content.Scheme, kind Movement, toArchive bool) string {
	if toArchive {
		return noRoom
	}
	if kind == Convert {
		chunk, target = content.Chunk{Size: chunk.Size}, files.Scheme()
	}
	needs, each := accountsFor(chunk, target)
	if chosen := files.Chosen(); chosen != nil {
		usable := 0
		for _, id := range chosen {
			if (id == placement.Overflow || files.Placement.Listed(id)) && !files.Placement.Draining(id) {
				usable++
			}
		}
		if usable < needs {
			return fmt.Sprintf("needs %s, only %d chosen", counted(needs), usable)
		}
	}
	with := 0
	for _, room := range files.Rooms() {
		if room.Room >= each {
			with++
		}
	}
	switch {
	case with == 0 || with >= needs:
		return noRoom
	case with == 1:
		return fmt.Sprintf("needs %s with room, only 1 has it", counted(needs))
	}
	return fmt.Sprintf("needs %s with room, only %d have it", counted(needs), with)
}

func accountsFor(chunk content.Chunk, target content.Scheme) (needs int, each int64) {
	scheme := target
	if chunk.Placed() {
		scheme = *chunk.Scheme
	} else if target.Data > 0 && chunk.Size < placement.SmallFile {
		scheme = content.Scheme{Copies: placement.SmallCopies}
	}
	if scheme.Data > 0 {
		return placement.Needs(scheme), (chunk.Size + int64(scheme.Data) - 1) / int64(scheme.Data)
	}
	return scheme.Copies, chunk.Size
}

func counted(accounts int) string {
	if accounts == 1 {
		return "1 account"
	}
	return fmt.Sprintf("%d accounts", accounts)
}
