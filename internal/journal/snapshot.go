package journal

import (
	"bytes"
	"context"
	"encoding/binary"
	"log"
	"slices"
	"time"

	"keepsafe/internal/keys"
	"keepsafe/internal/seal"
	"keepsafe/internal/storage"
)

const (
	// A Snapshot is taken after SnapshotChanges Changes, or SnapshotAge after
	// the first Change no Snapshot covers, whichever comes first.
	SnapshotChanges = 1000
	SnapshotAge     = 24 * time.Hour
)

var snapshotContext = seal.Context("journal-snapshot")

// restoreNewestSnapshot restores state from the newest Snapshot that opens,
// trying older ones if a newer one is damaged. With none, replay starts at
// the first record.
func (journal *Journal) restoreNewestSnapshot(ctx context.Context, parsed []named) error {
	for _, object := range slices.Backward(parsed) {
		if !object.snapshot {
			continue
		}
		sealed, err := journal.store.Get(ctx, object.Ref, 0, object.Size)
		if err != nil {
			return err
		}
		sequence, hash, state, ok := journal.openSnapshot(sealed)
		if !ok || sequence != object.sequence {
			continue
		}
		if err := journal.state.Restore(state); err != nil {
			return err
		}
		journal.sequence, journal.lastHash, journal.snapshotAt = sequence, hash, sequence
		return nil
	}
	return nil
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

// snapshot saves state as of the newest record, then trims everything older
// than the Snapshot before it. Callers hold writeMu.
func (journal *Journal) snapshot(ctx context.Context) error {
	sealed, err := journal.sealSnapshot()
	if err != nil {
		return err
	}
	if err := journal.put(ctx, snapshotName(journal.sequence), sealed); err != nil {
		return err
	}
	previous := journal.snapshotAt
	journal.snapshotAt, journal.uncovered = journal.sequence, 0
	return journal.trimBefore(ctx, previous)
}

// sealSnapshot seals state as of the newest record. Callers hold writeMu.
func (journal *Journal) sealSnapshot() ([]byte, error) {
	state, err := journal.state.Snapshot()
	if err != nil {
		return nil, err
	}
	plaintext := binary.BigEndian.AppendUint64(nil, journal.sequence)
	plaintext = append(plaintext, journal.lastHash[:]...)
	return seal.Seal(journal.key, keys.Epoch, snapshotContext, append(plaintext, state...))
}

// Outdated says whether the Journal Store still holds a record or Snapshot
// sealed in an older format than the Journal writes now (#266). It reads
// only each object's first byte.
func (journal *Journal) Outdated(ctx context.Context) (bool, error) {
	objects, err := journal.store.List(ctx)
	if err != nil {
		return false, err
	}
	for _, object := range parseNames(objects) {
		first, err := journal.store.Get(ctx, object.Ref, 0, 1)
		if err != nil {
			return false, err
		}
		if journal.key.Outdated(first) {
			return true, nil
		}
	}
	return false, nil
}

// Snapshot takes a Snapshot now, after an empty record if no record has
// come since the last one, so it never reuses that one's name. Twice in a
// row, it trims every record and Snapshot from before the first.
func (journal *Journal) Snapshot(ctx context.Context) error {
	journal.writeMu.Lock()
	defer journal.writeMu.Unlock()
	if journal.sequence == journal.snapshotAt {
		if err := journal.writeLocked(ctx, nil); err != nil {
			return err
		}
	}
	return journal.snapshot(ctx)
}

// SnapshotTo saves state as of the newest record into another, empty
// Journal Store, which then continues this Journal's chain. `keepsafe
// restore` uses it to move the drive to a new Storage Backend.
func (journal *Journal) SnapshotTo(ctx context.Context, store storage.Store) error {
	journal.writeMu.Lock()
	defer journal.writeMu.Unlock()
	sealed, err := journal.sealSnapshot()
	if err != nil {
		return err
	}
	_, err = store.Put(ctx, snapshotName(journal.sequence), bytes.NewReader(sealed), int64(len(sealed)))
	return err
}

// trimBefore deletes the records the Snapshot at sequence covers, and the
// Snapshots older than it.
func (journal *Journal) trimBefore(ctx context.Context, sequence uint64) error {
	if sequence == 0 {
		return nil
	}
	objects, err := journal.store.List(ctx)
	if err != nil {
		return err
	}
	var older []string
	for _, object := range parseNames(objects) {
		if object.sequence < sequence || !object.snapshot && object.sequence == sequence {
			older = append(older, object.Ref)
		}
	}
	return journal.store.Delete(ctx, older...)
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
