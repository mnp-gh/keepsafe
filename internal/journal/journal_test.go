package journal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mnp-gh/keepsafe/internal/keys"
	"github.com/mnp-gh/keepsafe/internal/storage/storagetest"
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
	channel *storagetest.Channel
	key     []byte
	state   *entries
}

func open(t *testing.T, channel *storagetest.Channel, key []byte) (*testJournal, error) {
	t.Helper()
	state := &entries{}
	journal, err := Open(ctx, channel, key, state)
	if err != nil {
		return nil, err
	}
	journal.window = 0
	return &testJournal{journal, channel, key, state}, nil
}

func newJournal(t *testing.T) *testJournal {
	t.Helper()
	journal, err := open(t, &storagetest.Channel{}, keys.NewMasterKey().JournalKey())
	if err != nil {
		t.Fatal(err)
	}
	return journal
}

// reopen replays the same channel from scratch, as the next Unlock would.
func (journal *testJournal) reopen(t *testing.T) (*testJournal, error) {
	t.Helper()
	return open(t, journal.channel, journal.key)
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

func (journal *testJournal) messageIDs() []int {
	messages, _ := journal.channel.List(ctx, 0)
	var ids []int
	for _, message := range messages {
		ids = append(ids, message.ID)
	}
	return ids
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
	tamper := map[string]func(channel *storagetest.Channel, ids []int){
		"deleted": func(channel *storagetest.Channel, ids []int) {
			channel.Delete(ctx, ids[1])
		},
		"reordered": func(channel *storagetest.Channel, ids []int) {
			first, second := channel.Data(ids[0]), channel.Data(ids[1])
			channel.SetData(ids[0], second)
			channel.SetData(ids[1], first)
		},
		"altered": func(channel *storagetest.Channel, ids []int) {
			altered := slices.Clone(channel.Data(ids[1]))
			altered[len(altered)-1] ^= 1
			channel.SetData(ids[1], altered)
		},
	}
	for name, change := range tamper {
		journal := newJournal(t)
		journal.create(t, "a")
		journal.create(t, "b")
		journal.create(t, "c")

		change(journal.channel, journal.messageIDs())
		if _, err := journal.reopen(t); !errors.Is(err, ErrBroken) {
			t.Errorf("%s record: %v, want ErrBroken", name, err)
		}
	}
}

func TestDuplicateFromRetriedSendIsSkipped(t *testing.T) {
	journal := newJournal(t)
	journal.create(t, "a")
	duplicate := journal.channel.Data(journal.messageIDs()[0])
	journal.channel.Send(ctx, "retry", bytes.NewReader(duplicate), int64(len(duplicate)))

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
	if messages := journal.messageIDs(); len(messages) != 1 || len(journal.state.IDs) != 50 {
		t.Errorf("%d messages for %d Changes, want 1 for 50", len(messages), len(journal.state.IDs))
	}
}
