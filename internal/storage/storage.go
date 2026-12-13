// Package storage is the seam between the Gateway and its Storage Backend
// (Telegram in v1, swappable later).
package storage

import "context"

// Identity is who the Storage Backend says the Gateway is logged in as.
type Identity struct {
	ID       int64
	Username string
}

// Backend is a connection to the Storage Backend.
type Backend interface {
	// Run connects, calls connected once the Storage Account's identity is
	// known, and then blocks until ctx ends or the connection fails.
	Run(ctx context.Context, connected func(Identity)) error
}
