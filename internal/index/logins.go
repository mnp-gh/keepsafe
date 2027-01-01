package index

import (
	"errors"
	"maps"

	"obsignet/internal/journal"
)

// Login is who a Storage Account signs in as (#544): User a stable ID,
// and Login as shown.
type Login struct {
	User  string `json:"user"`
	Login string `json:"login"`
}

func (index *Index) applyLogin(change journal.Change) error {
	if change.Account == "" || change.User == "" {
		return errors.New("no account or user")
	}
	logins := maps.Clone(index.logins)
	if logins == nil {
		logins = map[string]Login{}
	}
	logins[change.Account] = Login{User: change.User, Login: change.Login}
	index.logins = logins
	return nil
}

// Logins are who each Storage Account that records it signs in as, by
// ID (#544).
func (index *Index) Logins() map[string]Login {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return maps.Clone(index.logins)
}
