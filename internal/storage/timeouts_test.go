package storage

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

// deadlines records how long each call's context had left.
type deadlines map[string]time.Duration

func (d deadlines) note(ctx context.Context, call string) {
	if deadline, ok := ctx.Deadline(); ok {
		d[call] = time.Until(deadline)
	}
}

type recordingStore struct{ d deadlines }

func (s recordingStore) Put(ctx context.Context, _ string, _ io.Reader, _ int64) (string, error) {
	s.d.note(ctx, "Put")
	return "", nil
}
func (s recordingStore) Get(ctx context.Context, _ string, _, _ int64) ([]byte, error) {
	s.d.note(ctx, "Get")
	return nil, nil
}
func (s recordingStore) Delete(ctx context.Context, _ ...string) error {
	s.d.note(ctx, "Delete")
	return nil
}
func (s recordingStore) List(ctx context.Context) ([]Object, error) {
	s.d.note(ctx, "List")
	return nil, nil
}

type recordingBackend struct{ d deadlines }

func (b recordingBackend) Run(ctx context.Context, connected func(string)) error {
	b.d.note(ctx, "Run")
	return nil
}
func (b recordingBackend) Store(ctx context.Context, _ string) (Store, error) {
	b.d.note(ctx, "Store")
	return recordingStore(b), nil
}

type recordingSharing struct{ recordingBackend }

func (b recordingSharing) Stores(ctx context.Context) ([]StoreInfo, error) {
	b.d.note(ctx, "Stores")
	return nil, nil
}
func (b recordingSharing) Open(ctx context.Context, _ string) (Store, error) {
	b.d.note(ctx, "Open")
	return recordingStore(b.recordingBackend), nil
}
func (b recordingSharing) Create(ctx context.Context, _ string) (StoreInfo, Store, error) {
	b.d.note(ctx, "Create")
	return StoreInfo{}, recordingStore(b.recordingBackend), nil
}
func (b recordingSharing) Hand(ctx context.Context, _, _ string, _ []byte) error {
	b.d.note(ctx, "Hand")
	return nil
}
func (b recordingSharing) Drop(ctx context.Context, _ string) error {
	b.d.note(ctx, "Drop")
	return nil
}

func near(got, want time.Duration) bool { return got <= want && got > want-time.Second }

func TestObjectTimeout(t *testing.T) {
	for size, want := range map[int64]time.Duration{
		0:         time.Minute,
		128 << 20: time.Minute + 512*time.Second,
		32 << 20:  time.Minute + 128*time.Second,
	} {
		if got := ObjectTimeout(size); got != want {
			t.Errorf("ObjectTimeout(%d) = %v, want %v", size, got, want)
		}
	}
}

func TestEveryStoreCallHasItsDeadline(t *testing.T) {
	ctx := context.Background()
	d := deadlines{}
	backend := WithTimeouts(recordingBackend{d})
	if _, ok := backend.(Sharing); ok {
		t.Error("a backend without Sharing gained it")
	}
	store, _ := backend.Store(ctx, "s")
	store.Put(ctx, "o", strings.NewReader(""), 32<<20)
	store.Get(ctx, "r", 0, 128<<20)
	store.Delete(ctx, make([]string, 250)...)
	store.List(ctx)
	backend.Run(ctx, func(string) {})

	for call, want := range map[string]time.Duration{
		"Store":  2 * time.Minute,
		"Put":    ObjectTimeout(32 << 20),
		"Get":    ObjectTimeout(128 << 20),
		"Delete": 2*time.Minute + 3*time.Second, // 250 refs: three batches of 100
		"List":   15 * time.Minute,
	} {
		if got, ok := d[call]; !ok || !near(got, want) {
			t.Errorf("%s had %v left (set %v), want %v", call, got, ok, want)
		}
	}
	if _, ok := d["Run"]; ok {
		t.Error("Run got a deadline; it lasts as long as the connection")
	}
}

func TestSharingCallsHaveDeadlinesAndTimedStores(t *testing.T) {
	ctx := context.Background()
	d := deadlines{}
	sharing, ok := WithTimeouts(recordingSharing{recordingBackend{d}}).(Sharing)
	if !ok {
		t.Fatal("Sharing lost")
	}
	sharing.Stores(ctx)
	sharing.Drop(ctx, "id")
	opened, _ := sharing.Open(ctx, "id")
	opened.List(ctx)
	if !near(d["List"], 15*time.Minute) {
		t.Errorf("an opened Store's List had %v left", d["List"])
	}
	_, created, _ := sharing.Create(ctx, "t")
	created.Get(ctx, "r", 0, 10)
	if !near(d["Get"], ObjectTimeout(10)) {
		t.Errorf("a created Store's Get had %v left", d["Get"])
	}
	for _, call := range []string{"Stores", "Drop", "Open", "Create"} {
		if !near(d[call], 2*time.Minute) {
			t.Errorf("%s had %v left, want 2m", call, d[call])
		}
	}
}

// A stalled call ends at its deadline with context.DeadlineExceeded.
func TestAStalledCallEnds(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond) // stands in for the deadline
	defer cancel()
	store := timedStore{stalling{}}
	if _, err := store.Get(ctx, "r", 0, 1); err != context.DeadlineExceeded {
		t.Errorf("Get = %v, want DeadlineExceeded", err)
	}
}

type stalling struct{ Store }

func (stalling) Get(ctx context.Context, _ string, _, _ int64) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

type recordingHashing struct{ recordingStore }

func (s recordingHashing) PutHashed(ctx context.Context, _ string, _ io.Reader, _ int64, _ string) (string, error) {
	s.d.note(ctx, "PutHashed")
	return "", nil
}
func (s recordingHashing) Hash(ctx context.Context, _ string) (string, error) {
	s.d.note(ctx, "Hash")
	return "", nil
}

type hashingBackend struct{ recordingBackend }

func (b hashingBackend) Store(ctx context.Context, _ string) (Store, error) {
	return recordingHashing{recordingStore(b.recordingBackend)}, nil
}

// A Store that keeps hashes still does through the wrapper, with deadlines;
// one that doesn't doesn't gain it.
func TestHashingPassesThrough(t *testing.T) {
	ctx := context.Background()
	d := deadlines{}
	store, _ := WithTimeouts(hashingBackend{recordingBackend{d}}).Store(ctx, "s")
	hashing, ok := store.(Hashing)
	if !ok {
		t.Fatal("Hashing lost")
	}
	hashing.PutHashed(ctx, "o", strings.NewReader(""), 32<<20, "ab")
	hashing.Hash(ctx, "r")
	if !near(d["PutHashed"], ObjectTimeout(32<<20)) || !near(d["Hash"], 2*time.Minute) {
		t.Errorf("deadlines %v", d)
	}
	plain, _ := WithTimeouts(recordingBackend{d}).Store(ctx, "s")
	if _, ok := plain.(Hashing); ok {
		t.Error("a Store without Hashing gained it")
	}
}

type throttledSharing struct{ recordingSharing }

func (throttledSharing) Waits() Waits { return Waits{Count: 3, Last: 29 * time.Second} }

// A Throttled Backend's slow-downs still show through the timeouts (#474):
// the Gateway wraps Telegram's Backend before the Vault asks it.
func TestTimeoutsKeepAThrottledBackendsWaits(t *testing.T) {
	throttled, ok := WithTimeouts(throttledSharing{recordingSharing{recordingBackend{deadlines{}}}}).(Throttled)
	if !ok || throttled.Waits().Count != 3 {
		t.Fatalf("waits lost: %v", ok)
	}
	if plain, ok := WithTimeouts(recordingSharing{recordingBackend{deadlines{}}}).(Throttled); ok && plain.Waits().Count != 0 {
		t.Errorf("a Backend that isn't Throttled has waits: %+v", plain.Waits())
	}
}

func TestNamedKeepsHashing(t *testing.T) {
	if _, ok := Named(recordingHashing{recordingStore{deadlines{}}}).(Hashing); !ok {
		t.Error("Named hid a Hashing Store's hashing")
	}
	if _, ok := Named(recordingStore{deadlines{}}).(Hashing); ok {
		t.Error("Named made a plain Store Hashing")
	}
}
