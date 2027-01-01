package compartment

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"

	"obsignet/internal/index"
	"obsignet/internal/journal"
)

// Guest is someone a Compartment is shared with. Its JSON form is part of
// the Snapshot format.
type Guest struct {
	Email     string   `json:"email"`
	BackendID string   `json:"backend_id,omitempty"` // whom the Stores were handed to, once any were
	Handed    []string `json:"handed,omitempty"`     // the IDs of the Stores handed to them
}

// UnmarshalJSON also reads BackendID as Journals wrote it before, as "telegram".
func (guest *Guest) UnmarshalJSON(raw []byte) error {
	type plain Guest
	var read struct {
		plain
		Before string `json:"telegram"`
	}
	if err := json.Unmarshal(raw, &read); err != nil {
		return err
	}
	*guest = Guest(read.plain)
	if guest.BackendID == "" {
		guest.BackendID = read.Before
	}
	return nil
}

func (guest Guest) handed(id string) bool { return slices.Contains(guest.Handed, id) }

// state is what a Compartment's Journal rebuilds: its Index, and its Guests.
// It implements journal.State.
type state struct {
	index *index.Index

	mu     sync.Mutex
	guests []Guest
}

// snapshot is the Snapshot format of a Compartment's Journal.
type snapshot struct {
	Index  json.RawMessage `json:"index"`
	Guests []Guest         `json:"guests"`
}

func (s *state) Restore(saved []byte) error {
	var restored snapshot
	if err := json.Unmarshal(saved, &restored); err != nil {
		return err
	}
	if err := s.index.Restore(restored.Index); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.guests = restored.Guests
	return nil
}

func (s *state) Snapshot() ([]byte, error) {
	saved, err := s.index.Snapshot()
	if err != nil {
		return nil, err
	}
	return json.Marshal(snapshot{Index: saved, Guests: s.list()})
}

// Apply takes the Guest Changes itself and gives the rest to the Index.
func (s *state) Apply(record journal.Record) error {
	var rest []journal.Change
	s.mu.Lock()
	for _, change := range record.Changes {
		switch change.Kind {
		case journal.Guest:
			s.at(change.Email)
		case journal.Handed:
			guest := s.at(change.Email)
			guest.BackendID = change.To
			if !guest.handed(change.Store) {
				guest.Handed = append(guest.Handed, change.Store)
			}
		default:
			rest = append(rest, change)
		}
	}
	s.mu.Unlock()
	return s.index.Apply(journal.Record{Time: record.Time, Changes: rest})
}

// at returns email's Guest, adding them if needed. Callers hold mu.
func (s *state) at(email string) *Guest {
	for i := range s.guests {
		if strings.EqualFold(s.guests[i].Email, email) {
			return &s.guests[i]
		}
	}
	s.guests = append(s.guests, Guest{Email: email})
	return &s.guests[len(s.guests)-1]
}

func (s *state) find(email string) (Guest, bool) {
	for _, guest := range s.list() {
		if strings.EqualFold(guest.Email, email) {
			return guest, true
		}
	}
	return Guest{}, false
}

// handedAny says whether any of its Stores was handed to a Guest.
func (s *state) handedAny() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.guests, func(guest Guest) bool { return len(guest.Handed) > 0 })
}

func (s *state) list() []Guest {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := slices.Clone(s.guests)
	for i := range list {
		list[i].Handed = slices.Clone(list[i].Handed)
	}
	return list
}
