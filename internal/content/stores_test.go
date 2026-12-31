package content

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"keepsafe/internal/storage"
	"keepsafe/internal/storage/storagetest"
)

// A Chunk recorded before accounts encodes exactly as it did, so Journals
// and Snapshots need no new format version.
func TestAWholeChunkEncodesAsBefore(t *testing.T) {
	encoded, _ := json.Marshal(Chunk{ID: "c", Ref: "7", Size: 10})
	if string(encoded) != `{"id":"c","ref":"7","size":10}` {
		t.Errorf("encoded %s", encoded)
	}
	var placed Chunk
	json.Unmarshal([]byte(`{"id":"c","ref":"","size":10,"scheme":{"data":4,"parity":2},"places":[{"account":"gd","ref":"x"}]}`), &placed)
	if !placed.Placed() || placed.Scheme.Data != 4 || placed.Places[0] != (Place{"gd", "x"}) {
		t.Errorf("decoded %+v", placed)
	}
}

func TestStoredAndLocations(t *testing.T) {
	for _, tc := range []struct {
		chunk  Chunk
		stored bool
		places []Place
	}{
		{Chunk{}, false, nil},
		{Chunk{Ref: "7"}, true, []Place{{Ref: "7"}}},
		{Chunk{Scheme: &Scheme{Copies: 2}, Places: []Place{{"a", "1"}, {"b", "2"}}}, true, []Place{{"a", "1"}, {"b", "2"}}},
	} {
		if tc.chunk.Stored() != tc.stored || !slices.Equal(tc.chunk.Locations(), tc.places) {
			t.Errorf("%+v: Stored %v, Locations %v", tc.chunk, tc.chunk.Stored(), tc.chunk.Locations())
		}
	}
}

func put(t *testing.T, store storage.Store, data []byte) string {
	t.Helper()
	ref, err := store.Put(t.Context(), "o", bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

func TestGetChunkFromCopies(t *testing.T) {
	home, a, b := &storagetest.Store{}, &storagetest.Store{}, &storagetest.Store{}
	stores := Stores{Store: home, Accounts: map[string]storage.Store{"a": a, "b": b}}
	data := []byte("a whole sealed chunk")

	whole := Chunk{Ref: put(t, home, data), Size: int64(len(data))}
	if got, err := stores.GetChunk(t.Context(), whole, 2, 5); err != nil || string(got) != "whole" {
		t.Errorf("whole Chunk: %q, %v", got, err)
	}

	// The first copy is gone; the second answers.
	copies := Chunk{Size: int64(len(data)), Scheme: &Scheme{Copies: 2}, Places: []Place{{"a", "999"}, {"b", put(t, b, data)}}}
	if got, err := stores.GetChunk(t.Context(), copies, 0, copies.Size); err != nil || !bytes.Equal(got, data) {
		t.Errorf("copies: %q, %v", got, err)
	}
	copies.Places[1].Ref = "998"
	if _, err := stores.GetChunk(t.Context(), copies, 0, 1); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("no copy left: %v", err)
	}
	copies.Places[0].Account = "closed"
	if _, err := stores.GetChunk(t.Context(), copies, 0, 1); err == nil {
		t.Error("read from an account that isn't there")
	}
}

// Data pieces are consecutive slices of the sealed Chunk, the last padded,
// so a range is read from the pieces it falls in without decoding.
func TestGetChunkFromDataPieces(t *testing.T) {
	sealed := make([]byte, 1001)
	rand.Read(sealed)
	chunk := Chunk{Size: int64(len(sealed)), Scheme: &Scheme{Data: 4, Parity: 2}}
	pieceSize := chunk.PieceSize()
	if pieceSize != 251 {
		t.Fatalf("PieceSize = %d, want 251", pieceSize)
	}
	stores := Stores{Accounts: map[string]storage.Store{}}
	for i := range 6 {
		account := string(rune('a' + i))
		store := &storagetest.Store{}
		stores.Accounts[account] = store
		piece := make([]byte, pieceSize) // parity pieces' contents don't matter to reads
		if i < 4 {
			copy(piece, sealed[min(int64(i)*pieceSize, chunk.Size):min(int64(i+1)*pieceSize, chunk.Size)])
		}
		chunk.Places = append(chunk.Places, Place{account, put(t, store, piece)})
	}
	for _, r := range [][2]int64{{0, 1}, {250, 2}, {100, 700}, {1000, 1}, {0, 1001}} {
		got, err := stores.GetChunk(t.Context(), chunk, r[0], r[1])
		if err != nil || !bytes.Equal(got, sealed[r[0]:r[0]+r[1]]) {
			t.Errorf("range %v: %d bytes, %v", r, len(got), err)
		}
	}
	if _, err := stores.GetChunk(t.Context(), chunk, 1000, 2); err == nil {
		t.Error("read past the Chunk's end")
	}

	// A lost data piece needs parity, which #359 adds.
	delete(stores.Accounts, "b")
	if _, err := stores.GetChunk(t.Context(), chunk, 300, 10); !errors.Is(err, ErrNeedsParity) {
		t.Errorf("lost data piece: %v, want ErrNeedsParity", err)
	}
	if _, err := stores.GetChunk(t.Context(), chunk, 0, 10); err != nil {
		t.Errorf("a range clear of the lost piece: %v", err)
	}
}

func TestDeleteAtEachAccount(t *testing.T) {
	home, a := &storagetest.Store{}, &storagetest.Store{}
	stores := Stores{Store: home, Accounts: map[string]storage.Store{"a": a}}
	h, a1, a2 := put(t, home, []byte("h")), put(t, a, []byte("1")), put(t, a, []byte("2"))
	if err := stores.DeleteAt(t.Context(), Place{Ref: h}, Place{"a", a1}); err != nil {
		t.Fatal(err)
	}
	if home.Data(h) != nil || a.Data(a1) != nil || a.Data(a2) == nil {
		t.Error("deleted the wrong objects")
	}
	if err := stores.DeleteAt(t.Context(), Place{"gone", "1"}); err == nil {
		t.Error("deleted from an account that isn't there")
	}
}

// Cleanup lists every account: it deletes old orphans in each, and calls a
// Version damaged only when a Chunk can't be read from what is left.
func TestCleanupAcrossAccounts(t *testing.T) {
	ctx := context.Background()
	old := time.Now().Add(-2 * OrphanAge)
	home, a, b := &storagetest.Store{Now: func() time.Time { return old }}, &storagetest.Store{Now: func() time.Time { return old }}, &storagetest.Store{Now: func() time.Time { return old }}
	stores := Stores{Store: home, Accounts: map[string]storage.Store{"a": a, "b": b}}
	orphanA := put(t, a, []byte("orphan"))
	copies := Chunk{Scheme: &Scheme{Copies: 2}, Places: []Place{{"a", put(t, a, []byte("c"))}, {"b", "lost"}}}
	pieces := Chunk{Scheme: &Scheme{Data: 1, Parity: 1}, Places: []Place{{"a", "lost"}, {"b", "lost too"}}}
	whole := Chunk{Ref: put(t, home, []byte("w"))}

	healthy := Version{ID: "healthy", Chunks: []Chunk{copies, whole}}
	broken := Version{ID: "broken", Chunks: []Chunk{pieces}}
	damaged, err := Cleanup(ctx, stores, []Version{healthy, broken}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(damaged) != 1 || damaged[0].ID != "broken" {
		t.Errorf("damaged = %v, want only broken", damaged)
	}
	if a.Data(orphanA) != nil || a.Data(copies.Places[0].Ref) == nil || home.Data(whole.Ref) == nil {
		t.Error("Cleanup deleted the wrong objects")
	}
}
