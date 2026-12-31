package journal

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"

	"keepsafe/internal/keys"
	"keepsafe/internal/progress"
	"keepsafe/internal/seal"
	"keepsafe/internal/storage"
)

// ErrMoved means the Journal Store's Journal has moved to the Journal
// Accounts (#360): its last record says so, and nothing more is written there.
var ErrMoved = errors.New("journal: the Journal has moved to the Journal Accounts")

// movedContext binds the record that ends a moved Journal to its place.
// Being unlike recordContext, it is also what stops an older Gateway, which
// can't open it and so refuses the Journal as altered, instead of carrying on
// where no one reads.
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
		return nil, nil // an ordinary record
	}
	var record moved
	if err := json.Unmarshal(plaintext, &record); err != nil {
		return nil, err
	}
	return record.To, nil
}

// errMismatch means the copy didn't rebuild the same State.
var errMismatch = errors.New("journal: the copied Journal rebuilds a different State")

// MoveTo copies a Journal to another Store, and once a State rebuilt from the
// copy matches one rebuilt from the original, ends the original with a
// record naming accounts, the copy's home (#360). Cut short, it can run
// again: what was copied stays and isn't copied twice.
func MoveTo(ctx context.Context, from, to storage.Store, key seal.Keys, accounts []string, newState func() State) error {
	quiet := progress.With(ctx, func(string, int, int) {})
	before := newState()
	original, err := Open(quiet, readOnly{from}, key, before)
	if err != nil {
		return err
	}
	report := func(done, total int) { progress.Step(ctx, "moving", done, total) }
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

	plaintext, err := json.Marshal(moved{accounts})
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

// readOnly keeps Open from writing a Snapshot into a Journal being moved.
type readOnly struct{ storage.Store }

var errReadOnly = errors.New("journal: read-only while moving")

func (readOnly) Put(context.Context, string, io.Reader, int64) (string, error) {
	return "", errReadOnly
}

func (readOnly) Delete(context.Context, ...string) error { return errReadOnly }
