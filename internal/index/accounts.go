package index

import (
	"errors"
	"maps"
	"slices"

	"obsignet/internal/journal"
)

// Emails are the login each Storage Account signs in as, by ID (#452).
func (index *Index) Emails() map[string]string {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return maps.Clone(index.emails)
}

// Drained are the Storage Accounts draining from the drive, Telegram's as
// "", sorted (#438).
func (index *Index) Drained() []string {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return slices.Clone(index.drained)
}

// Archive is the drive's archive account, Telegram's as "", and whether
// it has one (#546).
func (index *Index) Archive() (string, bool) {
	index.mu.RLock()
	defer index.mu.RUnlock()
	if index.archive == nil {
		return "", false
	}
	return *index.archive, true
}

// MirrorToArchive says the drive's Mirror goes to its archive account
// rather than to the bucket (#546).
func (index *Index) MirrorToArchive() bool {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return index.mirrorArchive
}

// Names are the names Storage Accounts show as, by ID, Telegram's under
// "" (#457).
func (index *Index) Names() map[string]string {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return maps.Clone(index.names)
}

// Chosen are the only Storage Accounts a Compartment keeps its files on,
// sorted, or nil for every one (#424).
func (index *Index) Chosen() []string {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return slices.Clone(index.chosen)
}

// ChosenSpread says whether a Compartment's One copy files, where no
// folder chose, go to the account holding the least rather than the
// highest in the account order (#573).
func (index *Index) ChosenSpread() bool {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return index.chosenSpread
}

// Order is the drive's account order, highest first, Telegram's as "", or
// nil until the Owner orders them (#543).
func (index *Index) Order() []string {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return slices.Clone(index.order)
}

// Limits are the most Obsignet uses of each Storage Account with a limit,
// in bytes (#443).
func (index *Index) Limits() map[string]int64 {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return maps.Clone(index.limits)
}

// Removed are the Storage Accounts removed for good (#363), sorted.
func (index *Index) Removed() []string {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return slices.Clone(index.removed)
}

func (index *Index) applyAccounts(change journal.Change) (bool, error) {
	if change.Kind == journal.AccountLogin {
		return true, index.applyLogin(change)
	}
	if change.Kind == journal.AccountEmail {
		if change.Account == "" || change.Email == "" {
			return true, errors.New("no account or email")
		}
		emails := maps.Clone(index.emails)
		if emails == nil {
			emails = map[string]string{}
		}
		emails[change.Account] = change.Email
		index.emails = emails
		return true, nil
	}
	if change.Kind == journal.DrainAccount {
		drained := slices.DeleteFunc(slices.Clone(index.drained), func(account string) bool { return account == change.Account })
		if change.Draining {
			drained = append(drained, change.Account)
			slices.Sort(drained)
		}
		if len(drained) == 0 {
			drained = nil
		}
		index.drained = drained
		return true, nil
	}
	if change.Kind == journal.AccountName {
		names := maps.Clone(index.names)
		if names == nil {
			names = map[string]string{}
		}
		names[change.Account] = change.Name
		if change.Name == "" {
			delete(names, change.Account)
		}
		if len(names) == 0 {
			names = nil
		}
		index.names = names
		return true, nil
	}
	if change.Kind == journal.AccountOrder {
		index.order = slices.Clone(change.Accounts)
		return true, nil
	}
	if change.Kind == journal.UseAccounts || change.Kind == journal.CompartmentAccounts {
		return true, index.applyChosen(change)
	}
	return index.applyLimits(change)
}

func (index *Index) applyChosen(change journal.Change) error {
	chosen := change.Accounts
	if change.Kind == journal.UseAccounts && len(chosen) > 0 {
		chosen = append(slices.Clone(chosen), "")
	}
	if change.Where != "" && change.Where != journal.WhereOrder && change.Where != journal.WhereSpread {
		return errors.New("unknown way of sending One copy files")
	}
	index.chosen, index.chosenSpread = nil, change.Where == journal.WhereSpread
	if len(chosen) > 0 {
		index.chosen = slices.Compact(slices.Sorted(slices.Values(chosen)))
	}
	return nil
}

func (index *Index) applyLimits(change journal.Change) (bool, error) {
	if change.Kind == journal.Limit {
		if change.Bytes < 0 {
			return true, errors.New("a limit below 0")
		}
		limits := maps.Clone(index.limits)
		if limits == nil {
			limits = map[string]int64{}
		}
		limits[change.Account] = change.Bytes
		if change.Bytes == 0 {
			delete(limits, change.Account)
		}
		if len(limits) == 0 {
			limits = nil
		}
		index.limits = limits
		return true, nil
	}
	if change.Kind == journal.RemoveAccount {
		if slices.Contains(index.removed, change.Account) {
			return true, errors.New("removed already")
		}
		index.removed = slices.Sorted(slices.Values(append(slices.Clone(index.removed), change.Account)))
		return true, nil
	}
	if change.Kind == journal.ArchiveAccount {
		index.archive = nil
		if change.Archive {
			account := change.Account
			index.archive = &account
		}
		return true, nil
	}
	if change.Kind == journal.MirrorTarget {
		index.mirrorArchive = change.Archive
		return true, nil
	}
	return index.applyCompartmentMirror(change)
}
