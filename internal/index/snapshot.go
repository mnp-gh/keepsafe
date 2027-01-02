package index

import (
	"encoding/json"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/journal"
)

type withSettings struct {
	Entries       map[journal.EntryID]*Entry `json:"entries"`
	Asking        string                     `json:"asking"`
	Root          *journal.Totals            `json:"root,omitempty"`
	Scheme        *content.Scheme            `json:"scheme,omitempty"`
	Converting    bool                       `json:"converting,omitempty"`
	OneCopyUntil  time.Time                  `json:"one_copy_until,omitzero"`
	Removed       []string                   `json:"removed,omitempty"`
	Limits        map[string]int64           `json:"limits,omitempty"`
	Emails        map[string]string          `json:"emails,omitempty"`
	Logins        map[string]Login           `json:"logins,omitempty"`
	Names         map[string]string          `json:"names,omitempty"`
	Drained       []string                   `json:"drained,omitempty"`
	Archive       *string                    `json:"archive,omitempty"`
	Compartments  map[string]bool            `json:"mirrored_compartments,omitempty"`
	MirrorArchive bool                       `json:"mirror_archive,omitempty"`
	Chosen        []string                   `json:"chosen,omitempty"`
	ChosenSpread  bool                       `json:"chosen_spread,omitempty"`
	Order         []string                   `json:"order,omitempty"`
	Homes         map[string]Home            `json:"homes,omitempty"`
	Cold          Cold                       `json:"cold,omitzero"`
}

func (index *Index) Restore(snapshot []byte) error {
	var restored withSettings
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(snapshot, &probe); err != nil {
		return err
	}
	var err error
	if _, withSettingsForm := probe["asking"]; withSettingsForm {
		err = json.Unmarshal(snapshot, &restored)
	} else {
		err = json.Unmarshal(snapshot, &restored.Entries)
	}
	if err != nil {
		return err
	}
	if restored.Entries == nil {
		restored.Entries = map[journal.EntryID]*Entry{}
	}
	index.mu.Lock()
	defer index.mu.Unlock()
	index.entries, index.asking, index.scheme, index.removed, index.limits, index.emails, index.logins, index.names, index.drained, index.archive, index.mirrorArchive, index.compartments, index.chosen, index.chosenSpread, index.order, index.homes, index.cold = restored.Entries, restored.Asking, restored.Scheme, restored.Removed, restored.Limits, restored.Emails, restored.Logins, restored.Names, restored.Drained, restored.Archive, restored.MirrorArchive, restored.Compartments, restored.Chosen, restored.ChosenSpread, restored.Order, restored.Homes, restored.Cold
	index.converting, index.oneCopyUntil = restored.Converting, restored.OneCopyUntil
	if restored.Root != nil {
		index.root = *restored.Root
	} else {
		index.total()
	}
	return nil
}

func (index *Index) total() {
	index.root = journal.Totals{}
	for _, entry := range index.entries {
		entry.Totals = journal.Totals{}
	}
	for _, entry := range index.entries {
		if !entry.Folder && entry.Trashed.IsZero() {
			index.add(entry, entry.own(), nil)
		}
	}
}

func (index *Index) Snapshot() ([]byte, error) {
	index.mu.RLock()
	defer index.mu.RUnlock()
	root := index.root
	return json.Marshal(withSettings{Entries: index.entries, Asking: index.asking, Root: &root, Scheme: index.scheme, Converting: index.converting, OneCopyUntil: index.oneCopyUntil, Removed: index.removed, Limits: index.limits, Emails: index.emails, Logins: index.logins, Names: index.names, Drained: index.drained, Archive: index.archive, MirrorArchive: index.mirrorArchive, Compartments: index.compartments, Chosen: index.chosen, ChosenSpread: index.chosenSpread, Order: index.order, Homes: index.homes, Cold: index.cold})
}
