package journal

import (
	"bytes"
	"context"
	"encoding/binary"
	"log"
	"slices"
	"time"

	"obsignet/internal/keys"
	"obsignet/internal/seal"
	"obsignet/internal/storage"
)

const (
	// A Snapshot is taken after SnapshotChanges Changes, or SnapshotAge after
	// the first Change no Snapshot covers, whichever comes first.
	SnapshotChanges = 1000
	SnapshotAge     = 24 * time.Hour
)

var snapshotContext = seal.Context("journal-snapshot")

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

func (journal *Journal) snapshotIfDue(ctx context.Context) {
	due := journal.uncovered >= SnapshotChanges ||
		journal.uncovered > 0 && journal.now().Sub(journal.firstUncovered) >= SnapshotAge
	if !due || journal.snapshotting {
		return
	}
	sealed, err := journal.sealSnapshot()
	if err != nil {
		log.Printf("Journal: Snapshot: %v", err)
		return
	}
	sequence, covered := journal.sequence, journal.uncovered
	journal.snapshotting, journal.uncovered = true, 0
	journal.uploads.Add(1)
	go journal.upload(context.WithoutCancel(ctx), sequence, covered, sealed)
}

func (journal *Journal) upload(ctx context.Context, sequence uint64, covered int, sealed []byte) {
	defer journal.uploads.Done()
	err := journal.waitUp(ctx, sequence)
	if err == nil {
		_, err = journal.store.Put(ctx, snapshotName(sequence), bytes.NewReader(sealed), int64(len(sealed)))
	}
	journal.writeMu.Lock()
	previous := journal.snapshotAt
	if err != nil {
		log.Printf("Journal: Snapshot: %v", err)
		journal.uncovered += covered
	} else {
		journal.snapshotAt = sequence
	}
	journal.writeMu.Unlock()
	if err == nil {
		if err := journal.trimBefore(ctx, previous); err != nil {
			log.Printf("Journal: trimming before Snapshot %d: %v", sequence, err)
		}
	}
	journal.writeMu.Lock()
	journal.snapshotting = false
	journal.writeMu.Unlock()
}

// SnapshotSettled returns once no Snapshot is uploading in the
// background, or when ctx ends (#191).
func (journal *Journal) SnapshotSettled(ctx context.Context) error {
	settled := make(chan struct{})
	go func() {
		journal.uploads.Wait()
		close(settled)
	}()
	select {
	case <-settled:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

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
// row, it trims every record and Snapshot from before the first. It waits
// for the records staged before it to go up first, and for a Move under way.
func (journal *Journal) Snapshot(ctx context.Context) error {
	journal.moveMu.Lock()
	defer journal.moveMu.Unlock()
	for {
		var err error
		journal.writeMu.Lock()
		switch {
		case journal.snapshotting:
			journal.writeMu.Unlock()
			err = journal.SnapshotSettled(ctx)
		case journal.uploaded < journal.sequence:
			journal.writeMu.Unlock()
			err = journal.RecordsSettled(ctx)
		case journal.sequence == journal.snapshotAt:
			err = journal.writeLocked(ctx, nil)
			journal.writeMu.Unlock()
		default:
			defer journal.writeMu.Unlock()
			return journal.snapshot(ctx)
		}
		if err != nil {
			return err
		}
	}
}

// SnapshotTo saves state as of the newest record into another, empty
// Journal Store, which then continues this Journal's chain. `obsignet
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

func (journal *Journal) openSnapshot(sealed []byte) (sequence uint64, hash [32]byte, state []byte, ok bool) {
	plaintext, err := seal.OpenBytes(journal.key, snapshotContext, sealed)
	if err != nil || len(plaintext) < 8+32 {
		return 0, hash, nil, false
	}
	copy(hash[:], plaintext[8:40])
	return binary.BigEndian.Uint64(plaintext[:8]), hash, plaintext[40:], true
}
