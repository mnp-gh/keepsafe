package content

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

// A lost piece is rebuilt, the same bytes the upload streamed, onto another
// account; the Chunk then survives losing two more (#362).
func TestRePlaceRebuildsALostPiece(t *testing.T) {
	sealed := make([]byte, 100_003)
	rand.Read(sealed)
	chunk, stores := codedChunk(t, sealed)
	stores.Accounts.(storagetest.Fixed)["c"].Delete(t.Context(), chunk.Places[2].Ref)
	stores.Accounts.(storagetest.Fixed)["g"] = &storagetest.Named{}

	read, bad, err := stores.ReadWhole(t.Context(), chunk)
	if err != nil || !bytes.Equal(read, sealed) || len(bad) != 1 || bad[2] == nil {
		t.Fatalf("ReadWhole: %v, bad %v, same %v", err, bad, bytes.Equal(read, sealed))
	}
	replaced, err := RePlace(t.Context(), stores, chunk, read, *chunk.Scheme, []string{"a", "b", "g", "d", "e", "f"}, []int{0, 1, -1, 3, 4, 5})
	if err != nil {
		t.Fatal(err)
	}
	if replaced.Places[2].Account != "g" || replaced.Places[2].SHA256 != chunk.Places[2].SHA256 || replaced.Places[0] != chunk.Places[0] {
		t.Fatalf("places: %+v", replaced.Places)
	}
	for _, i := range []int{0, 5} {
		stores.Accounts.Store(replaced.Places[i].Account).Delete(t.Context(), replaced.Places[i].Ref)
	}
	if got, err := stores.GetChunk(t.Context(), replaced, 0, replaced.Size); err != nil || !bytes.Equal(got, sealed) {
		t.Errorf("after losing two more: %v", err)
	}
}

// Copies become coded pieces; a failed put leaves nothing new behind, and
// never what the Chunk already refers to.
func TestRePlaceRecodesCopies(t *testing.T) {
	sealed := make([]byte, 5000)
	rand.Read(sealed)
	a, b := &storagetest.Named{}, &storagetest.Named{}
	stores := Stores{Store: &storagetest.Store{}, Accounts: storagetest.Fixed{"a": a, "b": b}}
	chunk := Chunk{ID: "c1", Size: int64(len(sealed))}
	if err := PutPlaced(t.Context(), stores, &chunk, bytes.NewReader(sealed), &Scheme{Copies: 2}, []string{"a", ""}, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	accounts := []string{"a", "b", "c", "d", "e", "f"}
	stores.Accounts.(storagetest.Fixed)["c"] = failingPut{&storagetest.Named{}}
	if _, err := RePlace(t.Context(), stores, chunk, sealed, Scheme{Data: 4, Parity: 2}, accounts, []int{-1, -1, -1, -1, -1, -1}); err == nil {
		t.Fatal("put onto a failing account")
	}
	if objects, _ := a.List(t.Context()); len(objects) != 1 {
		t.Errorf("a holds %d objects after the failure, want the copy alone", len(objects))
	}
	if objects, _ := b.List(t.Context()); len(objects) != 0 {
		t.Errorf("b kept %d new pieces", len(objects))
	}

	for _, id := range accounts[2:] {
		stores.Accounts.(storagetest.Fixed)[id] = &storagetest.Named{}
	}
	coded, err := RePlace(t.Context(), stores, chunk, sealed, Scheme{Data: 4, Parity: 2}, accounts, []int{-1, -1, -1, -1, -1, -1})
	if err != nil {
		t.Fatal(err)
	}
	if coded.Scheme.Data != 4 || len(coded.Places) != 6 {
		t.Fatalf("coded: %+v", coded)
	}
	if got, err := stores.GetChunk(t.Context(), coded, 0, coded.Size); err != nil || !bytes.Equal(got, sealed) {
		t.Errorf("reads back: %v", err)
	}
	if _, _, err := stores.ReadWhole(t.Context(), Chunk{Size: 1, Scheme: &Scheme{Copies: 1}, Places: []Place{{Account: "zz"}}}); !errors.Is(err, ErrTooFewPieces) {
		t.Errorf("a copy nowhere: %v", err)
	}
}

// Two pieces gone, whichever they are, are rebuilt from the other four.
func TestReadWholeRebuildsAnyTwoPieces(t *testing.T) {
	sealed := make([]byte, 100_003)
	rand.Read(sealed)
	for a := range 6 {
		for b := a + 1; b < 6; b++ {
			chunk, stores := codedChunk(t, sealed)
			for _, i := range []int{a, b} {
				_ = stores.Accounts.Store(chunk.Places[i].Account).Delete(t.Context(), chunk.Places[i].Ref)
			}
			read, bad, err := stores.ReadWhole(t.Context(), chunk)
			if err != nil || !bytes.Equal(read, sealed) || len(bad) != 2 {
				t.Errorf("without %d and %d: %v, bad %v", a, b, err, bad)
			}
		}
	}
	chunk, stores := codedChunk(t, sealed)
	for _, i := range []int{0, 1, 5} {
		_ = stores.Accounts.Store(chunk.Places[i].Account).Delete(t.Context(), chunk.Places[i].Ref)
	}
	if _, _, err := stores.ReadWhole(t.Context(), chunk); !errors.Is(err, ErrTooFewPieces) {
		t.Errorf("without three: %v", err)
	}
}

// The pieces put are read from the Chunk's own bytes, never a second copy of
// it, and parity is worked out only where it is put (#613).
func TestCodingMakesNoSecondCopy(t *testing.T) {
	sealed := make([]byte, 4001)
	objects, err := objectsOf(Chunk{Size: int64(len(sealed))}, sealed, Scheme{Data: 4, Parity: 2}, []int{-1, -1, -1, -1, 4, -1})
	if err != nil || len(objects) != 6 || objects[4] != nil || objects[5] == nil {
		t.Fatalf("objects %v, %v", objects, err)
	}
	size := int((Chunk{Size: int64(len(sealed)), Scheme: &Scheme{Data: 4}}).PieceSize())
	for i := range 4 {
		sealed[i*size] = byte(i + 1)
		piece, err := io.ReadAll(objects[i])
		if err != nil || len(piece) != size || piece[0] != byte(i+1) {
			t.Errorf("piece %d is a copy: %d bytes, %v", i, len(piece), err)
		}
	}
}

type slowNamed struct{ *storagetest.Named }

func (store slowNamed) Put(ctx context.Context, name string, data io.Reader, size int64) (string, error) {
	time.Sleep(time.Second)
	return store.Named.Put(ctx, name, data, size)
}

func (store slowNamed) Get(ctx context.Context, ref string, offset, length int64) ([]byte, error) {
	time.Sleep(time.Second)
	return store.Named.Get(ctx, ref, offset, length)
}

// A Chunk's pieces or copies go up together. Copies are checked together too,
// but pieces one at a time, to hold one in memory (#650).
func TestPiecesGoUpAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		accounts, fixed := []string{"a", "b", "c", "d", "e", "f"}, storagetest.Fixed{}
		for _, id := range accounts {
			fixed[id] = slowNamed{&storagetest.Named{}}
		}
		stores, sealed := Stores{Store: &storagetest.Store{}, Accounts: fixed}, make([]byte, 5000)
		for scheme, checks := range map[Scheme]time.Duration{{Data: 4, Parity: 2}: 6 * time.Second, {Copies: 3}: time.Second} {
			count := max(scheme.Copies, scheme.Data+scheme.Parity)
			began := time.Now()
			placed, err := RePlace(t.Context(), stores, Chunk{ID: "c1", Size: 5000}, sealed, scheme, accounts[:count], slices.Repeat([]int{-1}, count))
			if took := time.Since(began); err != nil || took != time.Second {
				t.Errorf("%+v: put in %v, %v", scheme, took, err)
			}
			began = time.Now()
			if err := stores.Check(t.Context(), placed); err != nil || time.Since(began) != checks {
				t.Errorf("%+v: checked in %v, %v", scheme, time.Since(began), err)
			}
			placed.Places[1].Ref = "gone"
			if err := stores.Check(t.Context(), placed); !errors.Is(err, storage.ErrNotFound) {
				t.Errorf("%+v: one missing: %v", scheme, err)
			}
		}
	})
}

func TestMoveMemory(t *testing.T) {
	coded, one, three := Scheme{Data: 4, Parity: 2}, Scheme{Copies: 1}, Scheme{Copies: 3}
	for name, test := range map[string]struct {
		chunk Chunk
		to    Scheme
		want  int64
	}{
		"old to coded":     {Chunk{Size: 128}, coded, 192},
		"old to one copy":  {Chunk{Size: 128}, one, 128},
		"three copies":     {Chunk{Size: 128}, three, 384},
		"coded to another": {Chunk{Size: 128, Scheme: &coded}, one, 192},
	} {
		if got := MoveMemory(test.chunk, test.to); got != test.want {
			t.Errorf("%s: %d, want %d", name, got, test.want)
		}
	}
}

func TestStoreMemory(t *testing.T) {
	const mib = 1 << 20
	coded, two := Scheme{Data: 4, Parity: 2}, Scheme{Copies: 2}
	places := []Place{{Account: "a"}}
	for name, test := range map[string]struct {
		size   int64
		scheme *Scheme
		source *Chunk
		want   int64
	}{
		"whole":                     {128 * mib, nil, nil, 16 * mib},
		"coded":                     {128 * mib, &coded, nil, 96 * mib},
		"two copies":                {128 * mib, &two, nil, 32 * mib},
		"pieces sent unbuffered":    {64 * mib, &coded, nil, 0},
		"copied from a whole Chunk": {128 * mib, &coded, &Chunk{}, 224 * mib},
		"copied from pieces":        {64 * mib, &coded, &Chunk{Scheme: &coded, Places: places}, 128 * mib},
	} {
		if got := StoreMemory(Chunk{Size: test.size}, test.scheme, test.source); got != test.want {
			t.Errorf("%s: %d MiB, want %d", name, got/mib, test.want/mib)
		}
	}
}
