package accounts

// SetArchive notes the drive's archive account, as the drive's Journal
// records it (#546): it takes no new pieces, and the repair pass moves off
// what it holds, as from a draining one.
func (open *Open) SetArchive(account string, ok bool) {
	open.mu.Lock()
	defer open.mu.Unlock()
	var archive *string
	if ok {
		archive = &account
	}
	if !equalArchive(open.archive, archive) && open.changed != nil {
		close(open.changed)
		open.changed = make(chan struct{})
	}
	open.archive = archive
}

func equalArchive(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

// Archive is the drive's archive account, Telegram's as "", and whether it
// has one (#546).
func (open *Open) Archive() (string, bool) {
	open.mu.Lock()
	defer open.mu.Unlock()
	if open.archive == nil {
		return "", false
	}
	return *open.archive, true
}

func (open *Open) archived(id string) bool {
	return open.archive != nil && *open.archive == id
}
