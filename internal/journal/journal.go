// Package journal keeps the drive's Journal in the Journal Store
// (ADR-0001, ADR-0007).
//
// The Store holds two kinds of sealed object, named so that listing the
// Store gives their order:
//
//   - Journal Records, "r-<n>", each holding the Changes made within a short
//     window. Record n is sealed with n and the previous record's hash in its
//     Context, so it only opens in its place in the chain; the name only
//     finds it.
//   - At most one last record, sealed differently, saying the Journal has
//     moved to the Journal Accounts (#360). Nothing follows it.
//   - Snapshots of the whole State, "s-<n>" for the record n they cover. A
//     rebuild starts from the newest, and everything older than the Snapshot
//     before it is trimmed, so the drive eventually forgets purged files.
//
// Only one Gateway may write.
package journal

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"obsignet/internal/keys"
	"obsignet/internal/progress"
	"obsignet/internal/seal"
	"obsignet/internal/storage"
)

const (
	// Window is how long Append waits for more Changes to share a record.
	Window = 100 * time.Millisecond
)

var (
	// ErrBroken means a record is missing, out of order or altered. The
	// Journal can't be trusted, so it isn't replayed at all.
	ErrBroken = errors.New("journal: a Journal Record is missing, reordered or altered")
	// ErrSecondWriter means something else wrote to the Journal Store since
	// this Gateway last did, so it refuses to write rather than fork the chain.
	ErrSecondWriter = errors.New("journal: another writer has appended to the Journal; Lock and Unlock again")
)

// recordName and snapshotName name objects in the Journal Store. The
// sequence number is padded so that names sort in order.
func recordName(sequence uint64) string   { return fmt.Sprintf("r-%020d", sequence) }
func snapshotName(sequence uint64) string { return fmt.Sprintf("s-%020d", sequence) }

// named is an object in the Journal Store, with what its name says it is.
type named struct {
	storage.Object
	snapshot bool
	sequence uint64
}

// parseNames sorts out the objects named like records or Snapshots, in
// order: by sequence number, each Snapshot after the record it covers.
// Anything else in the Store is ignored.
func parseNames(objects []storage.Object) []named {
	var parsed []named
	for _, object := range objects {
		kind, number, found := strings.Cut(object.Name, "-")
		sequence, err := strconv.ParseUint(number, 10, 64)
		if found && err == nil && (kind == "r" || kind == "s") {
			parsed = append(parsed, named{object, kind == "s", sequence})
		}
	}
	slices.SortStableFunc(parsed, func(a, b named) int {
		if a.sequence != b.sequence {
			return cmp.Compare(a.sequence, b.sequence)
		}
		return cmp.Compare(boolInt(a.snapshot), boolInt(b.snapshot))
	})
	return parsed
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// recordContext binds a record to its place in the chain.
func recordContext(sequence uint64, previousHash [32]byte) []byte {
	return seal.Context("journal-record", binary.BigEndian.AppendUint64(nil, sequence), previousHash[:])
}

// State is what replaying the Journal rebuilds: in Obsignet, the Index.
type State interface {
	// Restore replaces the State with one saved by Snapshot.
	Restore(snapshot []byte) error
	// Apply applies a record's Changes. It must be deterministic, and apply
	// every valid Change even when it rejects others, because replay applies
	// the same record again and must end in the same State.
	Apply(Record) error
	Snapshot() ([]byte, error)
}

// Journal appends to the Journal Store and keeps State in step with it.
type Journal struct {
	store  storage.Store
	key    seal.Keys
	state  State
	window time.Duration
	now    func() time.Time

	mu      sync.Mutex // guards pending
	pending *batch     // Changes waiting for the current window to close

	writeMu        sync.Mutex // one write at a time; guards everything below
	sequence       uint64     // of the newest record
	lastHash       [32]byte   // of the newest record's sealed bytes
	snapshotAt     uint64     // the record the newest Snapshot covers, 0 if none
	uncovered      int        // Changes since that Snapshot
	firstUncovered time.Time
}

type batch struct {
	changes []Change
	done    chan struct{}
	err     error
}

// Open rebuilds state from the newest Snapshot and the records after it.
func Open(ctx context.Context, store storage.Store, key seal.Keys, state State) (*Journal, error) {
	journal := &Journal{store: store, key: key, state: state, window: Window, now: time.Now}

	objects, err := store.List(ctx)
	if err != nil {
		return nil, err
	}
	parsed := parseNames(objects)
	progress.Step(ctx, "snapshot", 0, 0)
	if err := journal.restoreNewestSnapshot(ctx, parsed); err != nil {
		return nil, err
	}
	var records []named
	for _, object := range parsed {
		if object.snapshot || object.sequence <= journal.snapshotAt {
			continue // a Snapshot, or a record the Snapshot covers that trimming left behind
		}
		records = append(records, object)
	}
	fetched, stop := fetchRecords(ctx, store, records)
	defer stop()
	for i := range records {
		progress.Step(ctx, "journal", i, len(records))
		sealed, err := fetched(i)
		if err != nil {
			return nil, err
		}
		if err := journal.replay(sealed); err != nil {
			return nil, err
		}
	}
	progress.Step(ctx, "journal", len(records), len(records))

	journal.writeMu.Lock()
	defer journal.writeMu.Unlock()
	journal.snapshotIfDue(ctx)
	return journal, nil
}

// recordsAtOnce is how many records Open fetches ahead of the one it
// applies (#479): each is a round trip to a Journal Account.
const recordsAtOnce = 16

type fetchedRecord struct {
	sealed []byte
	err    error
}

// fetchRecords fetches records, recordsAtOnce ahead of the one asked for,
// so they can be applied in order while the next ones come. fetched(i)
// waits for record i, asked for in order; stop ends the rest.
func fetchRecords(ctx context.Context, store storage.Store, records []named) (fetched func(i int) ([]byte, error), stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	results := make([]chan fetchedRecord, len(records))
	for i := range results {
		results[i] = make(chan fetchedRecord, 1)
	}
	slots := make(chan struct{}, recordsAtOnce)
	go func() {
		for i, object := range records {
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return
			}
			go func() {
				sealed, err := store.Get(ctx, object.Ref, 0, object.Size)
				results[i] <- fetchedRecord{sealed, err}
			}()
		}
	}()
	fetched = func(i int) ([]byte, error) {
		select {
		case got := <-results[i]:
			<-slots // one more may be fetched ahead
			return got.sealed, got.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return fetched, cancel
}

// replay applies the next record after the starting Snapshot.
func (journal *Journal) replay(sealed []byte) error {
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
		return nil // the same record put twice by a retried Put
	}
	if _, err := seal.OpenBytes(journal.key, movedContext(journal.sequence+1), sealed); err == nil {
		return ErrMoved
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

// Append records Changes and returns once the Storage Backend has confirmed
// the record holding them, so a Device is only told a Change is saved once
// it is.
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
	return journal.writeLocked(ctx, changes)
}

// writeLocked is write for callers holding writeMu.
func (journal *Journal) writeLocked(ctx context.Context, changes []Change) error {
	record := Record{Time: journal.now().UTC(), Changes: changes}
	plaintext, err := json.Marshal(record)
	if err != nil {
		return err
	}
	sequence := journal.sequence + 1
	sealed, err := seal.Seal(journal.key, keys.Epoch, recordContext(sequence, journal.lastHash), plaintext)
	if err != nil {
		return err
	}
	if err := journal.put(ctx, recordName(sequence), sealed); err != nil {
		return err
	}
	err = journal.advance(sealed, record)
	journal.snapshotIfDue(ctx)
	return err
}

// put adds a sealed object, unless another writer has added a record this
// Gateway hasn't seen. Callers hold writeMu.
func (journal *Journal) put(ctx context.Context, name string, sealed []byte) error {
	objects, err := journal.store.List(ctx)
	if err != nil {
		return err
	}
	for _, object := range parseNames(objects) {
		if !object.snapshot && object.sequence > journal.sequence {
			return ErrSecondWriter
		}
	}
	_, err = journal.store.Put(ctx, name, bytes.NewReader(sealed), int64(len(sealed)))
	return err
}

// Last is the newest record or Snapshot among a Journal Store's objects,
// and false for none.
func Last(objects []storage.Object) (storage.Object, bool) {
	parsed := parseNames(objects)
	if len(parsed) == 0 {
		return storage.Object{}, false
	}
	return parsed[len(parsed)-1].Object, true
}

// Newest is the sequence number of the newest record or Snapshot among a
// Journal Store's objects, 0 for none.
func Newest(objects []storage.Object) uint64 {
	parsed := parseNames(objects)
	if len(parsed) == 0 {
		return 0
	}
	return parsed[len(parsed)-1].sequence
}
