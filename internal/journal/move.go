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

var errBehind = errors.New("journal: its Store doesn't list the newest records yet")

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
	// Joins says the copy joins the Stores it was copied from, which stay
	// as they are, rather than take over from them (#554): Switch adds it.
	Joins bool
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
// record naming the accounts that are the copy's home (#360). Nothing may
// write to the original meanwhile. Cut short, it can run again: what was
// copied stays and isn't copied twice.
func MoveTo(ctx context.Context, from, to storage.Store, key seal.Keys, moving Moving) error {
	move, err := startMove(ctx, from, to, key, moving)
	if err != nil {
		return err
	}
	return move.finish(ctx)
}

type move struct {
	Moving
	from, to         storage.Store
	original, copied *Journal
	before, after    State
}

func startMove(ctx context.Context, from, to storage.Store, key seal.Keys, moving Moving) (*move, error) {
	started := &move{Moving: moving, from: from, to: to, before: moving.NewState(), after: moving.NewState()}
	var err error
	if started.original, err = Open(started.quiet(ctx), readOnly{from}, key, started.before); err != nil {
		return nil, err
	}
	if moving.Allow != nil {
		if err := moving.Allow(started.before); err != nil {
			return nil, err
		}
	}
	if err := started.copyMissing(ctx); err != nil {
		return nil, err
	}
	if started.copied, err = Open(started.quiet(ctx), readOnly{to}, key, started.after); err != nil {
		return nil, err
	}
	return started, nil
}

func (move *move) quiet(ctx context.Context) context.Context {
	return progress.With(ctx, func(string, int, int) { move.alive() })
}

func (move *move) copyMissing(ctx context.Context) error {
	return storage.CopyMissing(ctx, move.from, move.to, func(done, total int) {
		move.alive()
		progress.Step(ctx, "moving", done, total)
	})
}

func (move *move) catchUp(ctx context.Context) error {
	if err := move.copyMissing(ctx); err != nil {
		return err
	}
	if err := move.original.follow(move.quiet(ctx)); err != nil {
		return err
	}
	return move.copied.follow(move.quiet(ctx))
}

func (journal *Journal) follow(ctx context.Context) error {
	objects, err := journal.store.List(ctx)
	if err != nil {
		return err
	}
	journal.writeMu.Lock()
	defer journal.writeMu.Unlock()
	_, err = journal.replayNew(ctx, parseNames(objects))
	return err
}

func (journal *Journal) at() (sequence uint64, hash [32]byte) {
	journal.writeMu.Lock()
	defer journal.writeMu.Unlock()
	return journal.sequence, journal.lastHash
}

func sameEnd(a, b *Journal) bool {
	sequence, hash := a.at()
	otherSequence, otherHash := b.at()
	return sequence == otherSequence && hash == otherHash
}

func (move *move) finish(ctx context.Context) error {
	want, err := move.before.Snapshot()
	if err != nil {
		return err
	}
	got, err := move.after.Snapshot()
	if err != nil {
		return err
	}
	if !sameEnd(move.copied, move.original) || !bytes.Equal(got, want) {
		return errMismatch
	}
	if move.Switch != nil {
		if err := move.Switch(ctx); err != nil {
			return err
		}
	}
	if move.Joins {
		return nil
	}
	return move.original.end(ctx, move.from, move.Accounts)
}

func (journal *Journal) end(ctx context.Context, store storage.Store, to []string) error {
	plaintext, err := json.Marshal(moved{to})
	if err != nil {
		return err
	}
	journal.writeMu.Lock()
	defer journal.writeMu.Unlock()
	sequence := journal.sequence + 1
	sealed, err := seal.Seal(journal.key, keys.Epoch, movedContext(sequence), plaintext)
	if err != nil {
		return err
	}
	journal.store = store
	return journal.put(ctx, recordName(sequence), sealed)
}

// Move moves this open Journal to another Store as MoveTo does; from then
// on it writes there (#424). Changes are still taken while it is copied and
// checked, and are held off only while the last few records follow and
// Switch runs (#612). No Snapshot is taken meanwhile, as it would trim what
// is being copied. A failure leaves it writing where it was, unless Switch
// had already said where it now is: then it has moved, and the original is
// only left without its final record (#610). With Joins, it goes on writing
// to its own Store, which to has joined.
func (journal *Journal) Move(ctx context.Context, to storage.Store, moving Moving) error {
	journal.moveMu.Lock()
	defer journal.moveMu.Unlock()
	if err := journal.holdSnapshots(ctx); err != nil {
		return err
	}
	defer journal.allowSnapshots()
	switched := false
	if point := moving.Switch; point != nil {
		moving.Switch = func(ctx context.Context) error {
			err := point(ctx)
			switched = err == nil
			return err
		}
	}
	started, err := startMove(ctx, journal.store, to, journal.key, moving)
	if err != nil {
		return err
	}
	if err := journal.bringOver(ctx, started); err != nil {
		return err
	}

	journal.gate.Lock()
	defer journal.gate.Unlock()
	if err := journal.bringOver(ctx, started); err != nil {
		return err
	}
	if !sameEnd(started.original, journal) {
		return errBehind
	}
	if err := started.finish(ctx); err != nil {
		if !switched {
			return err
		}
		log.Printf("Journal: moved, but the one it left couldn't be ended: %v", err)
	}
	if moving.Joins {
		return nil
	}
	journal.writeMu.Lock()
	defer journal.writeMu.Unlock()
	journal.store = to
	return nil
}

func (journal *Journal) bringOver(ctx context.Context, started *move) error {
	sequence, _ := journal.at()
	for {
		journal.writeMu.Lock()
		uploaded := journal.uploaded
		journal.writeMu.Unlock()
		if uploaded >= sequence {
			return started.catchUp(ctx)
		}
		if err := journal.waitUp(ctx, uploaded+1); err != nil {
			return err
		}
		started.alive()
	}
}

func (journal *Journal) holdSnapshots(ctx context.Context) error {
	for {
		journal.writeMu.Lock()
		if !journal.snapshotting {
			journal.snapshotting = true
			journal.writeMu.Unlock()
			return nil
		}
		journal.writeMu.Unlock()
		if err := journal.SnapshotSettled(ctx); err != nil {
			return err
		}
	}
}

func (journal *Journal) allowSnapshots() {
	journal.writeMu.Lock()
	defer journal.writeMu.Unlock()
	journal.snapshotting = false
}

type readOnly struct{ storage.Store }

var errReadOnly = errors.New("journal: read-only while moving")

func (readOnly) Put(context.Context, string, io.Reader, int64) (string, error) {
	return "", errReadOnly
}

func (readOnly) Delete(context.Context, ...string) error { return errReadOnly }
