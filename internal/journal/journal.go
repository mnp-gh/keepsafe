// Package journal keeps the drive's Journal in the Journal Channel
// (ADR-0001, ADR-0007).
//
// The channel holds two kinds of sealed message:
//
//   - Journal Records, each holding the Changes made within a short window.
//     Record n is sealed with n and the previous record's hash in its
//     Context, so it only opens in its place in the chain.
//   - Snapshots of the whole State, each naming the record it covers. The
//     newest is pinned, and everything older than the Snapshot before it is
//     trimmed, so the drive eventually forgets purged files.
//
// Telegram message IDs are only used to find messages, never to order the
// chain, and only one Gateway may write.
package journal

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/mnp-gh/keepsafe/internal/keys"
	"github.com/mnp-gh/keepsafe/internal/seal"
	"github.com/mnp-gh/keepsafe/internal/storage"
)

const (
	// Window is how long Append waits for more Changes to share a record.
	Window = 100 * time.Millisecond
)

var (
	// ErrBroken means a record is missing, out of order or altered. The
	// Journal can't be trusted, so it isn't replayed at all.
	ErrBroken = errors.New("journal: a Journal Record is missing, reordered or altered")
	// ErrSecondWriter means something else wrote to the Journal Channel since
	// this Gateway last did, so it refuses to write rather than fork the chain.
	ErrSecondWriter = errors.New("journal: another writer has appended to the Journal; Lock and Unlock again")
)

// recordContext binds a record to its place in the chain.
func recordContext(sequence uint64, previousHash [32]byte) []byte {
	return seal.Context("journal-record", binary.BigEndian.AppendUint64(nil, sequence), previousHash[:])
}

// State is what replaying the Journal rebuilds: in Keepsafe, the Index.
type State interface {
	// Restore replaces the State with one saved by Snapshot.
	Restore(snapshot []byte) error
	// Apply applies a record's Changes. It must be deterministic, and apply
	// every valid Change even when it rejects others, because replay applies
	// the same record again and must end in the same State.
	Apply(Record) error
	Snapshot() ([]byte, error)
}

// Journal appends to the Journal Channel and keeps State in step with it.
type Journal struct {
	channel storage.Channel
	key     []byte
	state   State
	window  time.Duration
	now     func() time.Time

	mu      sync.Mutex // guards pending
	pending *batch     // Changes waiting for the current window to close

	writeMu        sync.Mutex // one write at a time; guards everything below
	sequence       uint64     // of the newest record
	lastHash       [32]byte   // of the newest record's sealed bytes
	lastMessageID  int        // the channel's newest message, which this Gateway wrote
	snapshotID     int        // message ID of the newest Snapshot, 0 if none
	uncovered      int        // Changes since that Snapshot
	firstUncovered time.Time
}

type batch struct {
	changes []Change
	done    chan struct{}
	err     error
}

// Open rebuilds state from the newest Snapshot and the records after it.
func Open(ctx context.Context, channel storage.Channel, key []byte, state State) (*Journal, error) {
	journal := &Journal{channel: channel, key: key, state: state, window: Window, now: time.Now}

	messages, err := channel.List(ctx, 0)
	if err != nil {
		return nil, err
	}
	// The Journal Channel is small (it is trimmed), so read it all once.
	sealed := make([][]byte, len(messages))
	for i, message := range messages {
		if sealed[i], err = channel.Read(ctx, message.ID, 0, message.Size); err != nil {
			return nil, err
		}
	}

	start, err := journal.restoreNewestSnapshot(ctx, messages, sealed)
	if err != nil {
		return nil, err
	}
	for i := start + 1; i < len(messages); i++ {
		if err := journal.replay(messages[i].ID, sealed[i]); err != nil {
			return nil, err
		}
	}
	if len(messages) > 0 {
		journal.lastMessageID = messages[len(messages)-1].ID
	}

	journal.writeMu.Lock()
	defer journal.writeMu.Unlock()
	journal.snapshotIfDue(ctx)
	return journal, nil
}

// replay applies one message that comes after the starting Snapshot.
func (journal *Journal) replay(messageID int, sealed []byte) error {
	if plaintext, err := seal.OpenBytes(journal.key, recordContext(journal.sequence+1, journal.lastHash), sealed); err == nil {
		var record Record
		if err := json.Unmarshal(plaintext, &record); err != nil {
			return err
		}
		if err := journal.advance(sealed, record); err != nil {
			log.Printf("Journal: record %d: %v", journal.sequence, err) // it went the same way when first written
		}
		return nil
	}
	if sha256.Sum256(sealed) == journal.lastHash {
		return nil // the same record sent twice by a retried send
	}
	if sequence, hash, _, ok := journal.openSnapshot(sealed); ok && sequence == journal.sequence && hash == journal.lastHash {
		journal.snapshotID, journal.uncovered = messageID, 0 // a newer Snapshot than the pinned one
		return nil
	}
	return ErrBroken
}

// advance makes a record the newest in the chain and applies it to state.
func (journal *Journal) advance(sealed []byte, record Record) error {
	journal.sequence++
	journal.lastHash = sha256.Sum256(sealed)
	if journal.uncovered == 0 {
		journal.firstUncovered = record.Time
	}
	journal.uncovered += len(record.Changes)
	return journal.state.Apply(record)
}

// Append records Changes and returns once Telegram has confirmed the record
// holding them, so a Device is only told a Change is saved once it is.
// Changes appended by others within the same Window share one record.
//
// The error is State's if it rejected a Change: the record is still stored.
func (journal *Journal) Append(ctx context.Context, changes ...Change) error {
	journal.mu.Lock()
	group := journal.pending
	leader := group == nil
	if leader {
		group = &batch{done: make(chan struct{})}
		journal.pending = group
	}
	group.changes = append(group.changes, changes...)
	journal.mu.Unlock()

	if !leader {
		select {
		case <-group.done:
			return group.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	// The first caller of a window waits for the others, then writes for all.
	select {
	case <-time.After(journal.window):
	case <-ctx.Done():
	}
	journal.mu.Lock()
	journal.pending = nil
	journal.mu.Unlock()

	group.err = ctx.Err()
	if group.err == nil {
		group.err = journal.write(ctx, group.changes)
	}
	close(group.done)
	return group.err
}

func (journal *Journal) write(ctx context.Context, changes []Change) error {
	journal.writeMu.Lock()
	defer journal.writeMu.Unlock()

	record := Record{Time: journal.now().UTC(), Changes: changes}
	plaintext, err := json.Marshal(record)
	if err != nil {
		return err
	}
	sealed, err := seal.Seal(journal.key, keys.Epoch, recordContext(journal.sequence+1, journal.lastHash), plaintext)
	if err != nil {
		return err
	}
	if _, err := journal.send(ctx, sealed); err != nil {
		return err
	}
	err = journal.advance(sealed, record)
	journal.snapshotIfDue(ctx)
	return err
}

// send appends a sealed message, unless another writer got there first.
// Callers hold writeMu.
func (journal *Journal) send(ctx context.Context, sealed []byte) (int, error) {
	newer, err := journal.channel.List(ctx, journal.lastMessageID)
	if err != nil {
		return 0, err
	}
	if len(newer) > 0 {
		return 0, ErrSecondWriter
	}
	messageID, err := journal.channel.Send(ctx, rand.Text(), bytes.NewReader(sealed), int64(len(sealed)))
	if err != nil {
		return 0, err
	}
	journal.lastMessageID = messageID
	return messageID, nil
}
