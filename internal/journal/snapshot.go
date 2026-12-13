package journal

import (
	"context"
	"encoding/binary"
	"log"
	"slices"
	"time"

	"github.com/mnp-gh/keepsafe/internal/keys"
	"github.com/mnp-gh/keepsafe/internal/seal"
	"github.com/mnp-gh/keepsafe/internal/storage"
)

const (
	// A Snapshot is taken after SnapshotChanges Changes, or SnapshotAge after
	// the first Change no Snapshot covers, whichever comes first.
	SnapshotChanges = 1000
	SnapshotAge     = 24 * time.Hour
)

var snapshotContext = seal.Context("journal-snapshot")

// restoreNewestSnapshot restores state from the pinned Snapshot or, if the
// pin is missing, the newest message that opens as one. It returns that
// message's position, or -1 if there is no Snapshot yet and replay starts at
// the first record.
func (journal *Journal) restoreNewestSnapshot(ctx context.Context, messages []storage.Message, sealed [][]byte) (int, error) {
	pinned, err := journal.channel.Pinned(ctx)
	if err != nil {
		return -1, err
	}
	var candidates []int
	if position := slices.IndexFunc(messages, func(m storage.Message) bool { return m.ID == pinned }); position >= 0 {
		candidates = append(candidates, position)
	}
	for position := len(messages) - 1; position >= 0; position-- {
		candidates = append(candidates, position)
	}

	for _, position := range candidates {
		sequence, hash, state, ok := journal.openSnapshot(sealed[position])
		if !ok {
			continue
		}
		if err := journal.state.Restore(state); err != nil {
			return -1, err
		}
		journal.sequence, journal.lastHash, journal.snapshotID = sequence, hash, messages[position].ID
		return position, nil
	}
	return -1, nil
}

// snapshotIfDue takes a Snapshot when enough Changes or time have built up
// since the last one. A failure is only logged: the records are safe, and
// the next write tries again. Callers hold writeMu.
func (journal *Journal) snapshotIfDue(ctx context.Context) {
	due := journal.uncovered >= SnapshotChanges ||
		journal.uncovered > 0 && journal.now().Sub(journal.firstUncovered) >= SnapshotAge
	if !due {
		return
	}
	if err := journal.snapshot(ctx); err != nil {
		log.Printf("Journal: Snapshot: %v", err)
	}
}

// snapshot saves state as of the newest record, pins it, and trims
// everything older than the Snapshot before it. Callers hold writeMu.
func (journal *Journal) snapshot(ctx context.Context) error {
	state, err := journal.state.Snapshot()
	if err != nil {
		return err
	}
	plaintext := binary.BigEndian.AppendUint64(nil, journal.sequence)
	plaintext = append(plaintext, journal.lastHash[:]...)
	sealed, err := seal.Seal(journal.key, keys.Epoch, snapshotContext, append(plaintext, state...))
	if err != nil {
		return err
	}
	messageID, err := journal.send(ctx, sealed)
	if err != nil {
		return err
	}
	previous := journal.snapshotID
	journal.snapshotID, journal.uncovered = messageID, 0
	if err := journal.channel.Pin(ctx, messageID); err != nil {
		return err
	}
	return journal.trimBefore(ctx, previous)
}

// trimBefore deletes every message older than messageID.
func (journal *Journal) trimBefore(ctx context.Context, messageID int) error {
	if messageID == 0 {
		return nil
	}
	messages, err := journal.channel.List(ctx, 0)
	if err != nil {
		return err
	}
	var older []int
	for _, message := range messages {
		if message.ID < messageID {
			older = append(older, message.ID)
		}
	}
	return journal.channel.Delete(ctx, older...)
}

// openSnapshot reports whether sealed is a Snapshot and, if so, the record
// it covers and the State it saved.
func (journal *Journal) openSnapshot(sealed []byte) (sequence uint64, hash [32]byte, state []byte, ok bool) {
	plaintext, err := seal.OpenBytes(journal.key, snapshotContext, sealed)
	if err != nil || len(plaintext) < 8+32 {
		return 0, hash, nil, false
	}
	copy(hash[:], plaintext[8:40])
	return binary.BigEndian.Uint64(plaintext[:8]), hash, plaintext[40:], true
}
