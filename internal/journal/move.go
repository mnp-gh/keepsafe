package journal

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log"

	"obsignet/internal/keys"
	"obsignet/internal/progress"
	"obsignet/internal/seal"
	"obsignet/internal/storage"
)

// ErrMoved means the Journal Store's Journal has moved to the Journal
// Accounts (#360): its last record says so, and nothing more is written there.
var ErrMoved = errors.New("journal: the Journal has moved to the Journal Accounts")

func movedContext(sequence uint64) []byte {
	return seal.Context("journal-moved", binary.BigEndian.AppendUint64(nil, sequence))
}

type moved struct {
	To []string `json:"moved_to"`
}

// MovedTo is the accounts a Journal Store's Journal has moved to, or nil if
// it is still kept there.
func MovedTo(ctx context.Context, store storage.Store, key seal.Keys) ([]string, error) {
	objects, err := store.List(ctx)
	if err != nil {
		return nil, err
	}
	parsed := parseNames(objects)
	if len(parsed) == 0 || parsed[len(parsed)-1].snapshot {
		return nil, nil
	}
	last := parsed[len(parsed)-1]
	sealed, err := store.Get(ctx, last.Ref, 0, last.Size)
	if err != nil {
		return nil, err
	}
	plaintext, err := seal.OpenBytes(key, movedContext(last.sequence), sealed)
	if err != nil {
		return nil, nil
	}
	var record moved
	if err := json.Unmarshal(plaintext, &record); err != nil {
		return nil, err
	}
	return record.To, nil
}

var errMismatch = errors.New("journal: the copied Journal rebuilds a different State")

// Moving is how MoveTo moves a Journal.
type Moving struct {
	// Accounts are the copy's home, named in the record that ends the
	// original.
	Accounts []string
	// NewState makes an empty State to rebuild, twice.
	NewState func() State
	// Allow, if set, may refuse the move given the State rebuilt from the
	// original, before anything is copied.
	Allow func(State) error
	// Switch, if set, runs once the copy checks out, just before the
	// original is ended: a failure leaves the original as it was.
	Switch func(ctx context.Context) error
	// Alive, if set, is called whenever the move gets further, in copying or
	// in rebuilding either State (#608).
	Alive func()
}

func (moving Moving) alive() {
	if moving.Alive != nil {
		moving.Alive()
	}
}

// MoveTo copies a Journal to another Store, and once a State rebuilt from the
// copy matches one rebuilt from the original, ends the original with a
// record naming the accounts that are the copy's home (#360). Cut short, it
// can run again: what was copied stays and isn't copied twice.
func MoveTo(ctx context.Context, from, to storage.Store, key seal.Keys, moving Moving) error {
	quiet := progress.With(ctx, func(string, int, int) { moving.alive() })
	newState := moving.NewState
	before := newState()
	original, err := Open(quiet, readOnly{from}, key, before)
	if err != nil {
		return err
	}
	if moving.Allow != nil {
		if err := moving.Allow(before); err != nil {
			return err
		}
	}
	report := func(done, total int) {
		moving.alive()
		progress.Step(ctx, "moving", done, total)
	}
	if err := storage.CopyMissing(ctx, from, to, report); err != nil {
		return err
	}
	after := newState()
	copied, err := Open(quiet, to, key, after)
	if err != nil {
		return err
	}
	want, err := before.Snapshot()
	if err != nil {
		return err
	}
	got, err := after.Snapshot()
	if err != nil {
		return err
	}
	if copied.sequence != original.sequence || copied.lastHash != original.lastHash || !bytes.Equal(got, want) {
		return errMismatch
	}

	if moving.Switch != nil {
		if err := moving.Switch(ctx); err != nil {
			return err
		}
	}
	plaintext, err := json.Marshal(moved{moving.Accounts})
	if err != nil {
		return err
	}
	sequence := original.sequence + 1
	sealed, err := seal.Seal(key, keys.Epoch, movedContext(sequence), plaintext)
	if err != nil {
		return err
	}
	original.writeMu.Lock()
	defer original.writeMu.Unlock()
	original.store = from
	return original.put(ctx, recordName(sequence), sealed)
}

// Move moves this open Journal to another Store as MoveTo does, holding
// off every write until it is done; from then on it writes there (#424).
// Records staged on the Gateway's disk go up to the old Store first
// (ADR-0018). A failure leaves it writing where it was, unless Switch had
// already said where it now is: then it has moved, and the original is only
// left without its final record (#610).
func (journal *Journal) Move(ctx context.Context, to storage.Store, moving Moving) error {
	for {
		journal.writeMu.Lock()
		if journal.uploaded == journal.sequence {
			break
		}
		journal.writeMu.Unlock()
		if err := journal.RecordsSettled(ctx); err != nil {
			return err
		}
		moving.alive()
	}
	defer journal.writeMu.Unlock()
	switched := false
	if point := moving.Switch; point != nil {
		moving.Switch = func(ctx context.Context) error {
			err := point(ctx)
			switched = err == nil
			return err
		}
	}
	if err := MoveTo(ctx, journal.store, to, journal.key, moving); err != nil {
		if !switched {
			return err
		}
		log.Printf("Journal: moved, but the one it left couldn't be ended: %v", err)
	}
	journal.store = to
	return nil
}

type readOnly struct{ storage.Store }

var errReadOnly = errors.New("journal: read-only while moving")

func (readOnly) Put(context.Context, string, io.Reader, int64) (string, error) {
	return "", errReadOnly
}

func (readOnly) Delete(context.Context, ...string) error { return errReadOnly }
