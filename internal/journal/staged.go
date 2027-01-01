package journal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"obsignet/internal/atomicfile"
	"obsignet/internal/seal"
	"obsignet/internal/storage"
)

const (
	retryFirst = time.Second
	retryMost  = time.Minute
)

var (
	// ErrSetAside means Journal Records staged on the Gateway's disk no
	// longer fit the Journal Store's chain, so they were moved aside for
	// recovery by hand and the Journal takes no more Changes until the next
	// Unlock (ADR-0018).
	ErrSetAside = errors.New("journal: changes staged on this Gateway no longer fit the Journal and were set aside; Lock and Unlock again")
	errHalted   = errors.New("journal: no longer saving changes")
)

type stagedRecord struct {
	sequence uint64
	sealed   []byte
	at       time.Time
}

type afterUp struct {
	sequence uint64
	run      func(context.Context)
}

// Saving is what a Journal has staged and not yet saved to its Store.
type Saving struct {
	// Records is how many Journal Records wait, and Since is when the
	// oldest of them was staged.
	Records int
	Since   time.Time
	// Stopped, if set, is why the Journal takes no more Changes until the
	// next Unlock.
	Stopped error
}

// OpenStaged is Open for a Journal that stages its records in dir, on the
// Gateway's disk, and answers before they reach the Journal Store; Run
// uploads them (ADR-0018). Records a restart left in dir are replayed after
// the Journal Store's and go up first. If they no longer fit, they are moved
// to dir/aside and the Journal takes no more Changes.
func OpenStaged(ctx context.Context, store storage.Store, key seal.Keys, state State, dir string) (*Journal, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return openJournal(ctx, store, key, state, dir)
}

// HasStaged says whether dir holds Journal Records not yet in the Journal
// Store.
func HasStaged(dir string) bool {
	found, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(found, func(entry os.DirEntry) bool {
		_, ok := stagedSequence(entry)
		return ok
	})
}

func stagedSequence(entry os.DirEntry) (uint64, bool) {
	number, found := strings.CutPrefix(entry.Name(), "r-")
	sequence, err := strconv.ParseUint(number, 10, 64)
	return sequence, found && err == nil && entry.Type().IsRegular() && entry.Name() == recordName(sequence)
}

func readStaged(dir string) ([]stagedRecord, error) {
	if dir == "" {
		return nil, nil
	}
	found, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var staged []stagedRecord
	for _, entry := range found {
		sequence, ok := stagedSequence(entry)
		if !ok {
			continue
		}
		sealed, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		staged = append(staged, stagedRecord{sequence, sealed, info.ModTime()})
	}
	return staged, nil
}

func (journal *Journal) stagedPath(sequence uint64) string {
	return filepath.Join(journal.dir, recordName(sequence))
}

func (journal *Journal) restage(staged []stagedRecord, hashes map[uint64][32]byte) error {
	for len(staged) > 0 && staged[0].sequence <= journal.sequence {
		if hash, ok := hashes[staged[0].sequence]; !ok || hash != sha256.Sum256(staged[0].sealed) {
			return journal.setAside(staged)
		}
		if err := os.Remove(journal.stagedPath(staged[0].sequence)); err != nil {
			return err
		}
		staged = staged[1:]
	}
	records, fit := journal.openStaged(staged)
	if !fit {
		return journal.setAside(staged)
	}
	for i, record := range records {
		if err := journal.advance(staged[i].sealed, record); err != nil {
			log.Printf("Journal: staged record %d: %v", journal.sequence, err)
		}
	}
	journal.waiting = staged
	return nil
}

func (journal *Journal) openStaged(staged []stagedRecord) ([]Record, bool) {
	sequence, previous := journal.sequence, journal.lastHash
	var records []Record
	for _, each := range staged {
		sequence++
		if each.sequence != sequence {
			return nil, false
		}
		plaintext, err := seal.OpenBytes(journal.key, recordContext(sequence, previous), each.sealed)
		if err != nil {
			return nil, false
		}
		var record Record
		if err := json.Unmarshal(plaintext, &record); err != nil {
			return nil, false
		}
		records = append(records, record)
		previous = sha256.Sum256(each.sealed)
	}
	return records, true
}

func (journal *Journal) setAside(staged []stagedRecord) error {
	aside := filepath.Join(journal.dir, "aside", journal.now().UTC().Format("20060102T150405.000000000Z"))
	if err := os.MkdirAll(aside, 0o700); err != nil {
		return err
	}
	for _, each := range staged {
		if err := os.Rename(journal.stagedPath(each.sequence), filepath.Join(aside, recordName(each.sequence))); err != nil {
			return err
		}
	}
	journal.stopped = ErrSetAside
	log.Printf("Journal: %d staged records no longer fit the Journal and are kept in %s", len(staged), aside)
	return nil
}

func (journal *Journal) stage(sequence uint64, sealed []byte) error {
	if err := atomicfile.Write(journal.stagedPath(sequence), sealed); err != nil {
		return err
	}
	journal.waiting = append(journal.waiting, stagedRecord{sequence, sealed, journal.now()})
	select {
	case journal.wake <- struct{}{}:
	default:
	}
	return nil
}

// Run uploads the records staged on the Gateway's disk to the Journal
// Store, oldest first, until ctx ends (ADR-0018). Each upload first checks
// for a second writer; finding one stops it, and the Journal takes no more
// Changes. Any other failure is tried again, for ever.
func (journal *Journal) Run(ctx context.Context) {
	defer journal.halt(nil)
	retry := time.Duration(0)
	for {
		err := journal.uploadWaiting(ctx)
		wake, again := journal.wake, (<-chan time.Time)(nil)
		switch {
		case errors.Is(err, ErrSecondWriter):
			log.Printf("Journal: %v", err)
			journal.halt(err)
			return
		case err != nil && ctx.Err() == nil:
			retry = min(max(2*retry, retryFirst), retryMost)
			log.Printf("Journal: saving changes, trying again in %v: %v", retry, err)
			wake, again = nil, time.After(retry)
		default:
			retry = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-again:
		}
	}
}

func (journal *Journal) uploadWaiting(ctx context.Context) error {
	journal.writeMu.Lock()
	waiting, store, uploaded := slices.Clone(journal.waiting), journal.store, journal.uploaded
	journal.writeMu.Unlock()
	if len(waiting) == 0 {
		return nil
	}
	there, err := alreadyUp(ctx, store, uploaded, waiting)
	if err != nil {
		return err
	}
	for _, record := range waiting {
		if !there[record.sequence] {
			if _, err := store.Put(ctx, recordName(record.sequence), bytes.NewReader(record.sealed), int64(len(record.sealed))); err != nil {
				return err
			}
		}
		journal.wentUp(ctx, record.sequence)
	}
	return nil
}

func alreadyUp(ctx context.Context, store storage.Store, uploaded uint64, waiting []stagedRecord) (map[uint64]bool, error) {
	objects, err := store.List(ctx)
	if err != nil {
		return nil, err
	}
	there := map[uint64]bool{}
	for _, object := range parseNames(objects) {
		if object.snapshot || object.sequence <= uploaded {
			continue
		}
		at := slices.IndexFunc(waiting, func(record stagedRecord) bool { return record.sequence == object.sequence })
		if at < 0 {
			return nil, ErrSecondWriter
		}
		got, err := store.Get(ctx, object.Ref, 0, object.Size)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(got, waiting[at].sealed) {
			return nil, ErrSecondWriter
		}
		there[object.sequence] = true
	}
	return there, nil
}

func (journal *Journal) wentUp(ctx context.Context, sequence uint64) {
	if err := os.Remove(journal.stagedPath(sequence)); err != nil {
		log.Printf("Journal: removing staged record %d: %v", sequence, err)
	}
	journal.writeMu.Lock()
	journal.uploaded = sequence
	journal.waiting = slices.DeleteFunc(journal.waiting, func(record stagedRecord) bool { return record.sequence <= sequence })
	var due []func(context.Context)
	journal.whenUp = slices.DeleteFunc(journal.whenUp, func(after afterUp) bool {
		if after.sequence <= sequence {
			due = append(due, after.run)
			return true
		}
		return false
	})
	journal.progress()
	journal.writeMu.Unlock()
	for _, run := range due {
		run(ctx)
	}
}

func (journal *Journal) halt(err error) {
	journal.writeMu.Lock()
	defer journal.writeMu.Unlock()
	if err != nil {
		journal.stopped = err
	}
	journal.finished = true
	journal.whenUp = nil
	journal.progress()
}

func (journal *Journal) progress() {
	close(journal.progressed)
	journal.progressed = make(chan struct{})
}

func (journal *Journal) waitUp(ctx context.Context, sequence uint64) error {
	for {
		journal.writeMu.Lock()
		uploaded, stopped, finished, progressed := journal.uploaded, journal.stopped, journal.finished, journal.progressed
		journal.writeMu.Unlock()
		switch {
		case uploaded >= sequence:
			return nil
		case stopped != nil:
			return stopped
		case finished:
			return errHalted
		}
		select {
		case <-progressed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// RecordsSettled returns once every record staged so far is in the Journal
// Store, when ctx ends, or when the Journal stops saving changes
// (ADR-0018).
func (journal *Journal) RecordsSettled(ctx context.Context) error {
	journal.writeMu.Lock()
	sequence := journal.sequence
	journal.writeMu.Unlock()
	return journal.waitUp(ctx, sequence)
}

// WhenUp runs run once every record staged so far is in the Journal Store:
// at once, with ctx, if none is waiting, and otherwise from Run, with its
// context. If the Journal stops saving changes first, run never runs. now
// says it ran before WhenUp returned.
func (journal *Journal) WhenUp(ctx context.Context, run func(context.Context)) (now bool) {
	journal.writeMu.Lock()
	if journal.uploaded < journal.sequence {
		journal.whenUp = append(journal.whenUp, afterUp{journal.sequence, run})
		journal.writeMu.Unlock()
		return false
	}
	journal.writeMu.Unlock()
	run(ctx)
	return true
}

// Saving says what is staged and not yet in the Journal Store.
func (journal *Journal) Saving() Saving {
	journal.writeMu.Lock()
	defer journal.writeMu.Unlock()
	saving := Saving{Records: len(journal.waiting), Stopped: journal.stopped}
	if len(journal.waiting) > 0 {
		saving.Since = journal.waiting[0].at
	}
	return saving
}
