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

func recordName(sequence uint64) string   { return fmt.Sprintf("r-%020d", sequence) }
func snapshotName(sequence uint64) string { return fmt.Sprintf("s-%020d", sequence) }

type named struct {
	storage.Object
	snapshot bool
	sequence uint64
}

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

	mu      sync.Mutex
	pending *batch

	moveMu sync.Mutex
	gate   sync.RWMutex

	writeMu        sync.Mutex
	sequence       uint64
	lastHash       [32]byte
	snapshotAt     uint64
	uncovered      int
	firstUncovered time.Time
	snapshotting   bool
	uploads        sync.WaitGroup

	dir        string
	uploaded   uint64
	waiting    []stagedRecord
	whenUp     []afterUp
	stopped    error
	finished   bool
	wake       chan struct{}
	progressed chan struct{}
}

type batch struct {
	changes []Change
	done    chan struct{}
	err     error
}

// Open rebuilds state from the newest Snapshot and the records after it.
func Open(ctx context.Context, store storage.Store, key seal.Keys, state State) (*Journal, error) {
	return openJournal(ctx, store, key, state, "")
}

func openJournal(ctx context.Context, store storage.Store, key seal.Keys, state State, dir string) (*Journal, error) {
	journal := &Journal{store: store, key: key, state: state, window: Window, now: time.Now, dir: dir, wake: make(chan struct{}, 1), progressed: make(chan struct{})}
	staged, err := readStaged(dir)
	if err != nil {
		return nil, err
	}

	objects, err := store.List(ctx)
	if err != nil {
		return nil, err
	}
	parsed := parseNames(objects)
	progress.Step(ctx, "snapshot", 0, 0)
	if err := journal.restoreNewestSnapshot(ctx, parsed); err != nil {
		return nil, err
	}
	journal.writeMu.Lock()
	defer journal.writeMu.Unlock()
	hashes, err := journal.replayNew(ctx, parsed)
	if err != nil {
		return nil, err
	}
	if err := journal.restage(staged, hashes); err != nil {
		return nil, err
	}
	journal.snapshotIfDue(ctx)
	return journal, nil
}

func (journal *Journal) replayNew(ctx context.Context, parsed []named) (hashes map[uint64][32]byte, err error) {
	hashes = map[uint64][32]byte{journal.sequence: journal.lastHash}
	var records []named
	for _, object := range parsed {
		if !object.snapshot && object.sequence > journal.sequence {
			records = append(records, object)
		}
	}
	fetched, stop := fetchRecords(ctx, journal.store, records)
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
		hashes[journal.sequence] = journal.lastHash
	}
	progress.Step(ctx, "journal", len(records), len(records))
	journal.uploaded = journal.sequence
	return hashes, nil
}

const recordsAtOnce = 16

type fetchedRecord struct {
	sealed []byte
	err    error
}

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
			<-slots
			return got.sealed, got.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return fetched, cancel
}

func (journal *Journal) replay(sealed []byte) error {
	if plaintext, err := seal.OpenBytes(journal.key, recordContext(journal.sequence+1, journal.lastHash), sealed); err == nil {
		var record Record
		if err := json.Unmarshal(plaintext, &record); err != nil {
			return err
		}
		if err := journal.advance(sealed, record); err != nil {
			log.Printf("Journal: record %d: %v", journal.sequence, err)
		}
		return nil
	}
	if sha256.Sum256(sealed) == journal.lastHash {
		return nil
	}
	if _, err := seal.OpenBytes(journal.key, movedContext(journal.sequence+1), sealed); err == nil {
		return ErrMoved
	}
	return ErrBroken
}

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
// A Journal opened with OpenStaged returns as soon as the record is on the
// Gateway's disk, with no Window (ADR-0018).
//
// The error is State's if it rejected a Change: the record is still stored.
func (journal *Journal) Append(ctx context.Context, changes ...Change) error {
	if journal.dir != "" {
		return journal.write(ctx, changes)
	}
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
	journal.gate.RLock()
	defer journal.gate.RUnlock()
	journal.writeMu.Lock()
	defer journal.writeMu.Unlock()
	return journal.writeLocked(ctx, changes)
}

func (journal *Journal) writeLocked(ctx context.Context, changes []Change) error {
	if journal.stopped != nil {
		return journal.stopped
	}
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
	if journal.dir != "" {
		err = journal.stage(sequence, sealed)
	} else {
		err = journal.put(ctx, recordName(sequence), sealed)
	}
	if err != nil {
		return err
	}
	err = journal.advance(sealed, record)
	if journal.dir == "" {
		journal.uploaded = journal.sequence
	}
	journal.snapshotIfDue(ctx)
	return err
}

func (journal *Journal) put(ctx context.Context, name string, sealed []byte) error {
	objects, err := journal.store.List(ctx)
	if err != nil {
		return err
	}
	for _, object := range parseNames(objects) {
		if !object.snapshot && object.sequence > journal.uploaded {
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
