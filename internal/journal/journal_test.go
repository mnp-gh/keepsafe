package journal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"obsignet/internal/progress"
	"obsignet/internal/seal"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"obsignet/internal/keys"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

var ctx = context.Background()

// entries is a State that just lists the Entries Created so far.
type entries struct{ IDs []EntryID }

func (state *entries) Restore(snapshot []byte) error { return json.Unmarshal(snapshot, state) }
func (state *entries) Snapshot() ([]byte, error)     { return json.Marshal(state) }
func (state *entries) Apply(record Record) error {
	for _, change := range record.Changes {
		state.IDs = append(state.IDs, change.Entry)
	}
	return nil
}

type testJournal struct {
	*Journal
	objects *storagetest.Store
	key     seal.Keys
	state   *entries
}

func open(t *testing.T, objects *storagetest.Store, key seal.Keys) (*testJournal, error) {
	t.Helper()
	state := &entries{}
	journal, err := Open(ctx, objects, key, state)
	if err != nil {
		return nil, err
	}
	journal.window = 0
	return &testJournal{journal, objects, key, state}, nil
}

func newJournal(t *testing.T) *testJournal {
	t.Helper()
	journal, err := open(t, &storagetest.Store{}, keys.NewMasterKeys().JournalKeys())
	if err != nil {
		t.Fatal(err)
	}
	return journal
}

// reopen replays the same Store from scratch, as the next Unlock would.
func (journal *testJournal) reopen(t *testing.T) (*testJournal, error) {
	t.Helper()
	return open(t, journal.objects, journal.key)
}

func (journal *testJournal) create(t *testing.T, ids ...EntryID) {
	t.Helper()
	var changes []Change
	for _, id := range ids {
		changes = append(changes, Change{Kind: Create, Entry: id})
	}
	if err := journal.Append(ctx, changes...); err != nil {
		t.Fatal(err)
	}
}

// names lists the Store's objects by name, in order, with the ref of each.
func (journal *testJournal) names() (names []string, refs map[string]string) {
	objects, _ := journal.objects.List(ctx)
	refs = map[string]string{}
	for _, object := range parseNames(objects) {
		names = append(names, object.Name)
		refs[object.Name] = object.Ref
	}
	return names, refs
}

func TestReplayRebuildsState(t *testing.T) {
	journal := newJournal(t)
	journal.create(t, "a", "b")
	journal.create(t, "c")

	replayed, err := journal.reopen(t)
	if err != nil {
		t.Fatal(err)
	}
	if want := []EntryID{"a", "b", "c"}; !slices.Equal(replayed.state.IDs, want) {
		t.Errorf("replayed %v, want %v", replayed.state.IDs, want)
	}
	replayed.create(t, "d") // and the chain carries on
	if again, err := replayed.reopen(t); err != nil || len(again.state.IDs) != 4 {
		t.Errorf("after another append: %v, %v", again.state.IDs, err)
	}
}

func TestReplayFailsClosed(t *testing.T) {
	first, second := recordName(1), recordName(2)
	tamper := map[string]func(objects *storagetest.Store, refs map[string]string){
		"deleted": func(objects *storagetest.Store, refs map[string]string) {
			objects.Delete(ctx, refs[second])
		},
		"reordered": func(objects *storagetest.Store, refs map[string]string) {
			a, b := objects.Data(refs[first]), objects.Data(refs[second])
			objects.SetData(refs[first], b)
			objects.SetData(refs[second], a)
		},
		"altered": func(objects *storagetest.Store, refs map[string]string) {
			altered := slices.Clone(objects.Data(refs[second]))
			altered[len(altered)-1] ^= 1
			objects.SetData(refs[second], altered)
		},
	}
	for name, change := range tamper {
		journal := newJournal(t)
		journal.create(t, "a")
		journal.create(t, "b")
		journal.create(t, "c")

		_, refs := journal.names()
		change(journal.objects, refs)
		if _, err := journal.reopen(t); !errors.Is(err, ErrBroken) {
			t.Errorf("%s record: %v, want ErrBroken", name, err)
		}
	}
}

func TestDuplicateFromRetriedSendIsSkipped(t *testing.T) {
	journal := newJournal(t)
	journal.create(t, "a")
	_, refs := journal.names()
	duplicate := journal.objects.Data(refs[recordName(1)])
	journal.objects.Put(ctx, recordName(1), bytes.NewReader(duplicate), int64(len(duplicate)))

	replayed, err := journal.reopen(t)
	if err != nil || !slices.Equal(replayed.state.IDs, []EntryID{"a"}) {
		t.Errorf("replayed %v, %v; want [a] once", replayed.state.IDs, err)
	}
}

func TestSecondWriterIsRefused(t *testing.T) {
	first := newJournal(t)
	second, err := first.reopen(t)
	if err != nil {
		t.Fatal(err)
	}
	second.create(t, "from the second Gateway")

	if err := first.Append(ctx, Change{Kind: Create, Entry: "a"}); !errors.Is(err, ErrSecondWriter) {
		t.Errorf("first writer after a second wrote: %v, want ErrSecondWriter", err)
	}
}

func TestChangesInOneWindowShareARecord(t *testing.T) {
	journal := newJournal(t)
	journal.window = 200 * time.Millisecond

	var appends sync.WaitGroup
	for range 50 {
		appends.Go(func() {
			if err := journal.Append(ctx, Change{Kind: Create, Entry: "x"}); err != nil {
				t.Error(err)
			}
		})
	}
	appends.Wait()
	if names, _ := journal.names(); len(names) != 1 || len(journal.state.IDs) != 50 {
		t.Errorf("%d objects for %d Changes, want 1 for 50", len(names), len(journal.state.IDs))
	}
}

func TestSnapshotsTrim(t *testing.T) {
	journal := newJournal(t)
	many := make([]EntryID, SnapshotChanges)
	for i := range many {
		many[i] = EntryID(rune('a' + i%26))
	}

	journal.create(t, "before")
	journal.create(t, many...) // record 2, then Snapshot 2
	journal.create(t, "after")
	journal.create(t, many...) // record 4, then Snapshot 4, which trims everything Snapshot 2 covers

	names, _ := journal.names()
	if want := []string{snapshotName(2), recordName(3), recordName(4), snapshotName(4)}; !slices.Equal(names, want) {
		t.Errorf("objects %v; want %v", names, want)
	}
	replayed, err := journal.reopen(t)
	if err != nil || len(replayed.state.IDs) != len(journal.state.IDs) || replayed.snapshotAt != 4 {
		t.Errorf("replayed %d Entries from Snapshot %d, want %d from 4: %v", len(replayed.state.IDs), replayed.snapshotAt, len(journal.state.IDs), err)
	}
}

func TestDamagedSnapshotFallsBackToTheOneBefore(t *testing.T) {
	journal := newJournal(t)
	journal.create(t, make([]EntryID, SnapshotChanges)...) // Snapshot 1
	journal.create(t, "after the first Snapshot")
	_, refs := journal.names()
	newer := journal.objects.Data(refs[snapshotName(1)])
	journal.objects.Put(ctx, snapshotName(2), bytes.NewReader(newer[:len(newer)-1]), int64(len(newer)-1)) // damaged

	replayed, err := journal.reopen(t)
	if err != nil || len(replayed.state.IDs) != SnapshotChanges+1 || replayed.snapshotAt != 1 {
		t.Errorf("%d Entries from Snapshot %d, %v", len(replayed.state.IDs), replayed.snapshotAt, err)
	}
}

func TestOtherObjectsAreIgnored(t *testing.T) {
	journal := newJournal(t)
	journal.create(t, "a")
	journal.objects.Put(ctx, "not-a-record", bytes.NewReader([]byte("x")), 1)
	if replayed, err := journal.reopen(t); err != nil || len(replayed.state.IDs) != 1 {
		t.Errorf("replayed %v, %v", replayed.state.IDs, err)
	}
}

func TestSnapshotAfterADay(t *testing.T) {
	journal := newJournal(t)
	now := time.Now()
	journal.now = func() time.Time { return now }
	journal.create(t, "a")
	if journal.snapshotAt != 0 {
		t.Fatal("Snapshot taken too soon")
	}

	now = now.Add(SnapshotAge)
	journal.create(t, "b")
	if journal.snapshotAt == 0 {
		t.Error("no Snapshot a day after the first uncovered Change")
	}
}

func TestTwoSnapshotsLeaveNothingOutdated(t *testing.T) {
	objects, roots := &storagetest.Store{}, keys.NewMasterKeys()
	old, err := open(t, objects, keys.MasterKeys{A: roots.A, Roots: 1}.JournalKeys())
	if err != nil {
		t.Fatal(err)
	}
	old.create(t, "a")
	old.Snapshot(ctx)
	old.create(t, "b")

	migrated, err := open(t, objects, roots.JournalKeys())
	if err != nil {
		t.Fatal(err)
	}
	if outdated, err := migrated.Outdated(ctx); !outdated || err != nil {
		t.Fatalf("Outdated = %v, %v", outdated, err)
	}
	for range 2 {
		if err := migrated.Snapshot(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if outdated, err := migrated.Outdated(ctx); outdated || err != nil {
		t.Errorf("after two Snapshots: Outdated = %v, %v", outdated, err)
	}
	if again, err := migrated.reopen(t); err != nil || !slices.Equal(again.state.IDs, []EntryID{"a", "b"}) {
		t.Errorf("replayed %v, %v", again.state.IDs, err)
	}
}

// Opening reports the Snapshot, then each record replayed out of all (#315).
func TestOpenReportsProgress(t *testing.T) {
	journal := newJournal(t)
	journal.create(t, "a")
	journal.create(t, "b")
	journal.create(t, "c")
	var steps []string
	reporting := progress.With(ctx, func(step string, done, total int) {
		steps = append(steps, fmt.Sprintf("%s %d/%d", step, done, total))
	})
	if _, err := Open(reporting, journal.objects, journal.key, &entries{}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(steps, ", "); got != "snapshot 0/0, journal 0/3, journal 1/3, journal 2/3, journal 3/3" {
		t.Errorf("steps %s", got)
	}
}

// slowGets makes each Get take a moment, and counts the most in flight.
type slowGets struct {
	storage.Store
	reading, most atomic.Int32
}

func (store *slowGets) Get(ctx context.Context, ref string, offset, length int64) ([]byte, error) {
	now := store.reading.Add(1)
	defer store.reading.Add(-1)
	for most := store.most.Load(); now > most && !store.most.CompareAndSwap(most, now); most = store.most.Load() {
	}
	time.Sleep(2 * time.Millisecond)
	return store.Store.Get(ctx, ref, offset, length)
}

// Open fetches records several at once, a bounded number ahead, and
// still applies them in order (#479).
func TestReplayFetchesRecordsAtOnce(t *testing.T) {
	journal := newJournal(t)
	var want []EntryID
	for i := range 3 * recordsAtOnce {
		id := EntryID(fmt.Sprint("e", i))
		journal.create(t, id)
		want = append(want, id)
	}
	slow := &slowGets{Store: journal.objects}
	state := &entries{}
	if _, err := Open(ctx, slow, journal.key, state); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(state.IDs, want) {
		t.Errorf("replayed out of order: %v", state.IDs)
	}
	if most := slow.most.Load(); most < 2 || most > recordsAtOnce {
		t.Errorf("%d records fetched at once, want 2 to %d", most, recordsAtOnce)
	}
}
