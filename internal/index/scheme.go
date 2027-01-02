package index

import (
	"errors"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/journal"
)

// Scheme is how new files are kept on the Storage Accounts, as last set
// (#362), or nil if it never was.
func (index *Index) Scheme() *content.Scheme {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return index.scheme
}

// Converting says whether stored files are being converted to Scheme (#626).
func (index *Index) Converting() bool {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return index.converting
}

// OneCopyUntil is when the Compartment last changed from One copy to a
// coded scheme, or zero: its one copies from before are left as they are
// until converted (#626).
func (index *Index) OneCopyUntil() time.Time {
	index.mu.RLock()
	defer index.mu.RUnlock()
	return index.oneCopyUntil
}

func (index *Index) applyScheme(change journal.Change, at time.Time) error {
	if change.Scheme == nil {
		return errors.New("no scheme")
	}
	scheme := *change.Scheme
	if index.scheme != nil && index.scheme.Copies == 1 && scheme.Copies == 0 {
		index.oneCopyUntil = at
	}
	index.scheme, index.converting = &scheme, change.Convert
	return nil
}
