// Package storagetest is an in-memory storage.Channel for tests.
package storagetest

import (
	"bytes"
	"context"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/mnp-gh/keepsafe/internal/storage"
)

// Channel keeps messages in memory. Tests can reach in to tamper with them,
// and BytesRead counts what Read returned, to check range reads.
type Channel struct {
	// Now dates new messages; it defaults to time.Now.
	Now func() time.Time

	mu        sync.Mutex
	messages  []message // oldest first
	lastID    int
	pinned    int
	bytesRead int64
}

type message struct {
	id   int
	data []byte
	sent time.Time
}

func (channel *Channel) Send(_ context.Context, _ string, data io.Reader, size int64) (int, error) {
	body, err := io.ReadAll(data)
	if err != nil {
		return 0, err
	}
	if int64(len(body)) != size {
		return 0, io.ErrUnexpectedEOF
	}
	now := time.Now
	if channel.Now != nil {
		now = channel.Now
	}

	channel.mu.Lock()
	defer channel.mu.Unlock()
	channel.lastID++
	channel.messages = append(channel.messages, message{channel.lastID, body, now()})
	return channel.lastID, nil
}

func (channel *Channel) Read(_ context.Context, messageID int, offset, length int64) ([]byte, error) {
	channel.mu.Lock()
	defer channel.mu.Unlock()
	position := channel.find(messageID)
	if position < 0 {
		return nil, storage.ErrNotFound
	}
	data := channel.messages[position].data
	if offset < 0 || length < 0 || offset+length > int64(len(data)) {
		return nil, io.ErrUnexpectedEOF
	}
	channel.bytesRead += length
	return bytes.Clone(data[offset : offset+length]), nil
}

func (channel *Channel) Delete(_ context.Context, messageIDs ...int) error {
	channel.mu.Lock()
	defer channel.mu.Unlock()
	channel.messages = slices.DeleteFunc(channel.messages, func(m message) bool {
		return slices.Contains(messageIDs, m.id)
	})
	return nil
}

func (channel *Channel) List(_ context.Context, afterID int) ([]storage.Message, error) {
	channel.mu.Lock()
	defer channel.mu.Unlock()
	var list []storage.Message
	for _, m := range channel.messages {
		if m.id > afterID {
			list = append(list, storage.Message{ID: m.id, Size: int64(len(m.data)), Sent: m.sent})
		}
	}
	return list, nil
}

func (channel *Channel) Pin(_ context.Context, messageID int) error {
	channel.mu.Lock()
	defer channel.mu.Unlock()
	channel.pinned = messageID
	return nil
}

func (channel *Channel) Pinned(context.Context) (int, error) {
	channel.mu.Lock()
	defer channel.mu.Unlock()
	return channel.pinned, nil
}

// Data returns a message's stored bytes, or nil if it is gone.
func (channel *Channel) Data(messageID int) []byte {
	channel.mu.Lock()
	defer channel.mu.Unlock()
	if position := channel.find(messageID); position >= 0 {
		return channel.messages[position].data
	}
	return nil
}

// SetData replaces a message's stored bytes, as an attacker could.
func (channel *Channel) SetData(messageID int, data []byte) {
	channel.mu.Lock()
	defer channel.mu.Unlock()
	if position := channel.find(messageID); position >= 0 {
		channel.messages[position].data = data
	}
}

// BytesRead is how many bytes Read has returned so far.
func (channel *Channel) BytesRead() int64 {
	channel.mu.Lock()
	defer channel.mu.Unlock()
	return channel.bytesRead
}

func (channel *Channel) find(messageID int) int {
	return slices.IndexFunc(channel.messages, func(m message) bool { return m.id == messageID })
}
