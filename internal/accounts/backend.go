package accounts

import "obsignet/internal/placement"

// BackendRoom is what the Storage Backend may still take: Unlimited without a limit.
func (open *Open) BackendRoom() int64 {
	open.mu.Lock()
	defer open.mu.Unlock()
	return open.withinLimit(placement.Overflow, placement.Unlimited)
}

// BackendLimit is the Storage Backend's limit, 0 for none.
func (open *Open) BackendLimit() int64 {
	open.mu.Lock()
	defer open.mu.Unlock()
	return open.limits[placement.Overflow]
}
