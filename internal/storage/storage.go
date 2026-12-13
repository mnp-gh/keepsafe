// Package storage is the seam between the Gateway and its Storage Backend
// (Telegram in v1, swappable later).
package storage

import (
	"context"
	"errors"
	"io"
	"time"
)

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

	// Channel finds the Storage Account's private channel with this title,
	// creating it if there is none. It works only while Run is connected.
	Channel(ctx context.Context, title string) (Channel, error)
}

// ErrNotFound means a message is not in the channel, for example because it
// was deleted.
var ErrNotFound = errors.New("storage: message not found")

// Message is one stored object in a Channel.
type Message struct {
	ID   int
	Size int64
	Sent time.Time
}

// Channel is one of the drive's two private channels (ADR-0007). Each
// message holds one sealed object, uploaded under a random name.
type Channel interface {
	// Send uploads size bytes from data as a new message and returns its ID.
	Send(ctx context.Context, name string, data io.Reader, size int64) (messageID int, err error)
	// Read returns length bytes of a message's object starting at offset,
	// fetching only that range. A missing message gives ErrNotFound.
	Read(ctx context.Context, messageID int, offset, length int64) ([]byte, error)
	// Delete removes messages. IDs that are already gone are ignored.
	Delete(ctx context.Context, messageIDs ...int) error
	// List returns the messages newer than afterID, oldest first. Pass 0 for all.
	List(ctx context.Context, afterID int) ([]Message, error)
	// Pin pins a message, replacing any earlier pin.
	Pin(ctx context.Context, messageID int) error
	// Pinned returns the pinned message's ID, or 0 if none is pinned.
	Pinned(ctx context.Context) (int, error)
}
