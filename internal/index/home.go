package index

import (
	"encoding/json"
	"maps"
)

// Home is where a Compartment's Journal is kept (#424): the Journal Store
// Name on Accounts, and, when there is only one, on the Storage Backend's
// Store Store too.
type Home struct {
	Name     string   `json:"name"`
	Accounts []string `json:"accounts"`
	Store    string   `json:"store,omitempty"`
}

// UnmarshalJSON also reads Store as Indexes wrote it before, as "telegram".
func (home *Home) UnmarshalJSON(raw []byte) error {
	type plain Home
	var read struct {
		plain
		Before string `json:"telegram"`
	}
	if err := json.Unmarshal(raw, &read); err != nil {
		return err
	}
	*home = Home(read.plain)
	if home.Store == "" {
		home.Store = read.Before
	}
	return nil
}

// Homes are where each Compartment's Journal is kept, by Compartment ID,
// for those that moved for their accounts (#424).
func (index *Index) Homes() map[string]Home {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return maps.Clone(index.homes)
}
