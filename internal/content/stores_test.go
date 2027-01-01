package content

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"obsignet/internal/keys"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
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
	if !placed.Placed() || placed.Scheme.Data != 4 || placed.Places[0] != (Place{Account: "gd", Ref: "x"}) {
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
		{Chunk{Scheme: &Scheme{Copies: 2}, Places: []Place{{Account: "a", Ref: "1"}, {Account: "b", Ref: "2"}}}, true, []Place{{Account: "a", Ref: "1"}, {Account: "b", Ref: "2"}}},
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
	stores := Stores{Store: home, Accounts: storagetest.Fixed{"a": a, "b": b}}
	data := []byte("a whole sealed chunk")

	whole := Chunk{Ref: put(t, home, data), Size: int64(len(data))}
	if got, err := stores.GetChunk(t.Context(), whole, 2, 5); err != nil || string(got) != "whole" {
		t.Errorf("whole Chunk: %q, %v", got, err)
	}

	// The first copy is gone; the second answers.
	copies := Chunk{Size: int64(len(data)), Scheme: &Scheme{Copies: 2}, Places: []Place{{Account: "a", Ref: "999"}, {Account: "b", Ref: put(t, b, data)}}}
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
	stores := Stores{Accounts: storagetest.Fixed{}}
	for i := range 6 {
		account := string(rune('a' + i))
		store := &storagetest.Store{}
		stores.Accounts.(storagetest.Fixed)[account] = store
		piece := make([]byte, pieceSize) // parity pieces' contents don't matter to reads
		if i < 4 {
			copy(piece, sealed[min(int64(i)*pieceSize, chunk.Size):min(int64(i+1)*pieceSize, chunk.Size)])
		}
		chunk.Places = append(chunk.Places, Place{Account: account, Ref: put(t, store, piece)})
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

}

// codedChunk stores sealed as 4+2 pieces with real parity, one account each.
func codedChunk(t *testing.T, sealed []byte) (Chunk, Stores) {
	t.Helper()
	return codedAs(t, sealed, Scheme{Data: 4, Parity: 2})
}

// codedAs codes sealed as scheme, each piece on its own account: "a", "b"….
func codedAs(t *testing.T, sealed []byte, scheme Scheme) (Chunk, Stores) {
	t.Helper()
	chunk := Chunk{Size: int64(len(sealed)), Scheme: &scheme}
	parity := make([]bytes.Buffer, scheme.Parity)
	writers := make([]io.Writer, scheme.Parity)
	for i := range parity {
		writers[i] = &parity[i]
	}
	if err := EncodeParity(bytes.NewReader(sealed), chunk, writers); err != nil {
		t.Fatal(err)
	}
	stores := Stores{Accounts: storagetest.Fixed{}}
	for i := range scheme.Data + scheme.Parity {
		var piece []byte
		if i < scheme.Data {
			piece, _ = io.ReadAll(DataPiece(bytes.NewReader(sealed), chunk, i))
		} else {
			piece = parity[i-scheme.Data].Bytes()
		}
		if int64(len(piece)) != chunk.PieceSize() {
			t.Fatalf("piece %d is %d bytes, want %d", i, len(piece), chunk.PieceSize())
		}
		account := string(rune('a' + i))
		store := &storagetest.Store{}
		stores.Accounts.(storagetest.Fixed)[account] = store
		sum := sha256.Sum256(piece)
		chunk.Places = append(chunk.Places, Place{Account: account, Ref: put(t, store, piece), SHA256: hex.EncodeToString(sum[:])})
	}
	return chunk, stores
}

// A data piece lost, or bad, is rebuilt from parity; more lost than
// Parity, and the Chunk can't be read.
func TestGetChunkRebuildsFromParity(t *testing.T) {
	sealed := make([]byte, 1001)
	rand.Read(sealed)
	ranges := [][2]int64{{300, 10}, {0, 1001}, {240, 300}, {1000, 1}}
	check := func(what string, stores Stores, chunk Chunk) {
		t.Helper()
		for _, r := range ranges {
			if got, err := stores.GetChunk(t.Context(), chunk, r[0], r[1]); err != nil || !bytes.Equal(got, sealed[r[0]:r[0]+r[1]]) {
				t.Errorf("%s, range %v: %d bytes, %v", what, r, len(got), err)
			}
		}
	}

	chunk, stores := codedChunk(t, sealed)
	check("all there", stores, chunk)
	delete(stores.Accounts.(storagetest.Fixed), "b")
	check("one data piece lost", stores, chunk)
	delete(stores.Accounts.(storagetest.Fixed), "d")
	check("two data pieces lost", stores, chunk)
	delete(stores.Accounts.(storagetest.Fixed), "e")
	if _, err := stores.GetChunk(t.Context(), chunk, 300, 10); !errors.Is(err, ErrTooFewPieces) {
		t.Errorf("three lost: %v, want ErrTooFewPieces", err)
	}

	// A piece that reads but has rotted is passed over like a lost one.
	chunk, stores = codedChunk(t, sealed)
	rotten := stores.Accounts.(storagetest.Fixed)["c"].(*storagetest.Store)
	data := rotten.Data(chunk.Places[2].Ref)
	data[5] ^= 1
	delete(stores.Accounts.(storagetest.Fixed), "a") // forces a rebuild, which must skip c
	check("one lost, one rotten", stores, chunk)
}

// The schemes that fit 5 accounts rebuild with up to Parity pieces lost (#434).
func TestNarrowSchemesRebuild(t *testing.T) {
	sealed := make([]byte, 1001)
	rand.Read(sealed)
	for _, scheme := range []Scheme{{Data: 4, Parity: 1}, {Data: 3, Parity: 2}} {
		chunk, stores := codedAs(t, sealed, scheme)
		for i := range scheme.Parity {
			delete(stores.Accounts.(storagetest.Fixed), string(rune('a'+i))) // data pieces, so parity is needed
		}
		if got, err := stores.GetChunk(t.Context(), chunk, 0, 1001); err != nil || !bytes.Equal(got, sealed) {
			t.Errorf("%d+%d with %d lost: %d bytes, %v", scheme.Data, scheme.Parity, scheme.Parity, len(got), err)
		}
		delete(stores.Accounts.(storagetest.Fixed), string(rune('a'+scheme.Parity)))
		if _, err := stores.GetChunk(t.Context(), chunk, 0, 1); !errors.Is(err, ErrTooFewPieces) {
			t.Errorf("%d+%d with one too many lost: %v", scheme.Data, scheme.Parity, err)
		}
	}
}

func TestDeleteAtEachAccount(t *testing.T) {
	home, a := &storagetest.Store{}, &storagetest.Store{}
	stores := Stores{Store: home, Accounts: storagetest.Fixed{"a": a}}
	h, a1, a2 := put(t, home, []byte("h")), put(t, a, []byte("1")), put(t, a, []byte("2"))
	if err := stores.DeleteAt(t.Context(), Place{Ref: h}, Place{Account: "a", Ref: a1}); err != nil {
		t.Fatal(err)
	}
	if home.Data(h) != nil || a.Data(a1) != nil || a.Data(a2) == nil {
		t.Error("deleted the wrong objects")
	}
	if err := stores.DeleteAt(t.Context(), Place{Account: "gone", Ref: "1"}); err == nil {
		t.Error("deleted from an account that isn't there")
	}
}

// Cleanup lists every account: it deletes old orphans in each, and calls a
// Version damaged only when a Chunk can't be read from what is left.
func TestCleanupAcrossAccounts(t *testing.T) {
	ctx := context.Background()
	old := time.Now().Add(-2 * OrphanAge)
	home, a, b := &storagetest.Store{Now: func() time.Time { return old }}, &storagetest.Store{Now: func() time.Time { return old }}, &storagetest.Store{Now: func() time.Time { return old }}
	stores := Stores{Store: home, Accounts: storagetest.Fixed{"a": a, "b": b}}
	orphanA := put(t, a, []byte("orphan"))
	copies := Chunk{Scheme: &Scheme{Copies: 2}, Places: []Place{{Account: "a", Ref: put(t, a, []byte("c"))}, {Account: "b", Ref: "lost"}}}
	pieces := Chunk{Scheme: &Scheme{Data: 1, Parity: 1}, Places: []Place{{Account: "a", Ref: "lost"}, {Account: "b", Ref: "lost too"}}}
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

// Every object stored records its SHA-256 (#228), and a whole copy that
// doesn't match is passed over for the next.
func TestStoredObjectsRecordTheirHash(t *testing.T) {
	store := &storagetest.Store{}
	roots := keys.NewMasterKeys()
	version, err := storeVersion(t.Context(), store, roots, bytes.NewReader([]byte("some plaintext")), 14)
	if err != nil {
		t.Fatal(err)
	}
	chunk := version.Chunks[0]
	sum := sha256.Sum256(store.Data(chunk.Ref))
	if chunk.SHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("SHA256 %q, want the stored bytes' %x", chunk.SHA256, sum)
	}
	encoded, _ := json.Marshal(Chunk{ID: "c", Ref: "7", Size: 1, SHA256: "ab"})
	if string(encoded) != `{"id":"c","ref":"7","size":1,"sha256":"ab"}` {
		t.Errorf("encoded %s", encoded)
	}

	// A store that reads less than the whole object can't vouch for it.
	short := Chunk{ID: "s", Size: 10}
	if err := PutChunk(t.Context(), shortReader{store}, &short, bytes.NewReader(make([]byte, 10))); err != nil || short.SHA256 != "" {
		t.Errorf("short read: SHA256 %q, %v", short.SHA256, err)
	}
}

type shortReader struct{ *storagetest.Store }

func (store shortReader) Put(ctx context.Context, name string, data io.Reader, size int64) (string, error) {
	return store.Store.Put(ctx, name, io.LimitReader(data, size/2), size/2)
}

func TestABadCopyIsPassedOver(t *testing.T) {
	a, b := &storagetest.Store{}, &storagetest.Store{}
	stores := Stores{Accounts: storagetest.Fixed{"a": a, "b": b}}
	data := []byte("the sealed chunk")
	sum := sha256.Sum256(data)
	good := hex.EncodeToString(sum[:])
	copies := Chunk{Size: int64(len(data)), Scheme: &Scheme{Copies: 2}, Places: []Place{
		{Account: "a", Ref: put(t, a, []byte("the sealed chunX")), SHA256: good}, // rotted, same size
		{Account: "b", Ref: put(t, b, data), SHA256: good},
	}}
	if got, err := stores.GetChunk(t.Context(), copies, 0, copies.Size); err != nil || !bytes.Equal(got, data) {
		t.Errorf("GetChunk = %q, %v", got, err)
	}
	copies.Places = copies.Places[:1]
	if _, err := stores.GetChunk(t.Context(), copies, 0, copies.Size); !errors.Is(err, ErrHashMismatch) {
		t.Errorf("only the bad copy: %v", err)
	}
	if got, err := stores.GetChunk(t.Context(), copies, 0, 4); err != nil || string(got) != "the " {
		t.Errorf("a range can't be checked, so it's read: %q, %v", got, err)
	}
	// Locations give where, without hashes, to key against a listing.
	if got := copies.Locations(); got[0].SHA256 != "" || got[0].Account != "a" {
		t.Errorf("Locations %+v", got)
	}
}

type unlistable struct{ *storagetest.Store }

func (unlistable) List(context.Context) ([]storage.Object, error) {
	return nil, errors.New("account down")
}

// An account that can't be listed neither stops Cleanup nor damages the
// Versions with pieces there; nothing of it is deleted.
func TestCleanupPastAnAccountItCantList(t *testing.T) {
	old := time.Now().Add(-2 * OrphanAge)
	stamp := func() time.Time { return old }
	home, a, down := &storagetest.Store{Now: stamp}, &storagetest.Store{Now: stamp}, &storagetest.Store{Now: stamp}
	stores := Stores{Store: home, Accounts: storagetest.Fixed{"a": a, "down": unlistable{down}}}
	there := put(t, down, []byte("piece"))
	copies := Chunk{Scheme: &Scheme{Copies: 1}, Places: []Place{{Account: "down", Ref: there}}}
	pieces := Chunk{Scheme: &Scheme{Data: 1, Parity: 1}, Places: []Place{{Account: "a", Ref: "lost"}, {Account: "down", Ref: "x"}}}
	damaged, err := Cleanup(t.Context(), stores, []Version{{ID: "on-down", Chunks: []Chunk{copies}}, {ID: "half", Chunks: []Chunk{pieces}}}, time.Now())
	if err != nil || len(damaged) != 0 {
		t.Errorf("damaged %v, %v", damaged, err)
	}
	if down.Data(there) == nil {
		t.Error("deleted from the account it couldn't list")
	}
}

type failingPut struct{ *storagetest.Store }

func (failingPut) Put(context.Context, string, io.Reader, int64) (string, error) {
	return "", errors.New("quota exceeded")
}

func TestPutPlaced(t *testing.T) {
	sealed := make([]byte, 3000)
	rand.Read(sealed)
	home := &storagetest.Store{}
	stores := Stores{Store: home, Accounts: storagetest.Fixed{}}
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		stores.Accounts.(storagetest.Fixed)[id] = &storagetest.Store{}
	}
	temp := t.TempDir()
	readBack := func(what string, chunk Chunk) {
		t.Helper()
		if got, err := stores.GetChunk(t.Context(), chunk, 0, chunk.Size); err != nil || !bytes.Equal(got, sealed) {
			t.Errorf("%s: read back %d bytes, %v", what, len(got), err)
		}
	}

	coded := Chunk{ID: "c1", Size: int64(len(sealed))}
	if err := PutPlaced(t.Context(), stores, &coded, bytes.NewReader(sealed), &Scheme{Data: 4, Parity: 2}, []string{"a", "b", "c", "d", "a", ""}, temp); err != nil {
		t.Fatal(err)
	}
	if !coded.Placed() || len(coded.Places) != 6 || coded.Ref != "" || coded.Places[5].Account != "" || coded.Places[0].SHA256 == "" {
		t.Fatalf("coded: %+v", coded)
	}
	readBack("coded", coded)
	delete(stores.Accounts.(storagetest.Fixed), "a") // two pieces gone: still readable
	readBack("coded, a lost", coded)
	stores.Accounts.(storagetest.Fixed)["a"] = &storagetest.Store{}
	if entries, _ := os.ReadDir(temp); len(entries) != 0 {
		t.Errorf("left %d parity files behind", len(entries))
	}

	copies := Chunk{ID: "c2", Size: int64(len(sealed))}
	if err := PutPlaced(t.Context(), stores, &copies, bytes.NewReader(sealed), &Scheme{Copies: 3}, []string{"b", "c", ""}, temp); err != nil {
		t.Fatal(err)
	}
	if copies.Scheme.Copies != 3 || len(copies.Places) != 3 || home.Data(copies.Places[2].Ref) == nil {
		t.Fatalf("copies: %+v", copies)
	}
	readBack("copies", copies)

	whole := Chunk{ID: "c3", Size: int64(len(sealed))}
	if err := PutPlaced(t.Context(), stores, &whole, bytes.NewReader(sealed), nil, []string{""}, temp); err != nil || whole.Placed() || whole.Ref == "" {
		t.Fatalf("whole: %+v, %v", whole, err)
	}
	readBack("whole", whole)

	// One account refusing undoes the rest.
	stores.Accounts.(storagetest.Fixed)["e"] = failingPut{&storagetest.Store{}}
	failed := Chunk{ID: "c4", Size: int64(len(sealed))}
	count := func(id string) int {
		listed, _ := stores.Accounts.(storagetest.Fixed)[id].List(t.Context())
		return len(listed)
	}
	before := count("b")
	if err := PutPlaced(t.Context(), stores, &failed, bytes.NewReader(sealed), &Scheme{Data: 4, Parity: 2}, []string{"a", "b", "c", "d", "e", ""}, temp); err == nil || !strings.Contains(err.Error(), "quota exceeded") {
		t.Fatalf("err = %v", err)
	}
	if failed.Placed() || count("b") != before {
		t.Errorf("a failed put left pieces or a plan: %+v", failed)
	}
	if err := PutPlaced(t.Context(), stores, &failed, bytes.NewReader(sealed), &Scheme{Data: 4, Parity: 2}, []string{"a"}, temp); err == nil {
		t.Error("put 4+2 on one account")
	}
}
