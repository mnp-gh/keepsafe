package content

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync"

	"obsignet/internal/storage"
)

// Scheme is how a Chunk is kept across Storage Accounts (ADR-0017): cut
// into Data pieces plus Parity pieces, any Data of which rebuild it, or as
// Copies whole copies.
type Scheme struct {
	Data   int `json:"data,omitempty"`
	Parity int `json:"parity,omitempty"`
	Copies int `json:"copies,omitempty"`
}

// Place is where one piece, or one copy, of a Chunk is kept: the Storage
// Account and the ref it gave. Account "" is the drive's own Content Store,
// where every Chunk recorded before accounts is.
type Place struct {
	Account string `json:"account"`
	Ref     string `json:"ref"`
	// SHA256 is the piece's or copy's SHA-256, in hex (#228): a whole one
	// read back is checked against it, so a bad one is known and passed
	// over.
	SHA256 string `json:"sha256,omitempty"`
}

// ErrHashMismatch means an object read back whole isn't what was stored.
var ErrHashMismatch = errors.New("doesn't match its SHA-256")

// Matches says whether data, all of the place's object, is what was
// stored there; one stored with no SHA-256 can't be checked, and matches.
func (place Place) Matches(data []byte) bool {
	if place.SHA256 == "" {
		return true
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) == place.SHA256
}

// Placed says whether the Chunk is kept by its Scheme and Places; one that
// isn't is a whole Chunk at Ref in the drive's own Content Store.
func (chunk Chunk) Placed() bool { return chunk.Scheme != nil }

// Stored says whether the Chunk is anywhere yet: a Staged Chunk not uploaded
// has neither a Ref nor Places.
func (chunk Chunk) Stored() bool { return chunk.Ref != "" || len(chunk.Places) > 0 }

// Locations is every place the Chunk has an object: its Places, or its Ref
// in the drive's own Content Store.
func (chunk Chunk) Locations() []Place {
	if chunk.Placed() {
		var places []Place
		for _, place := range chunk.Places {
			places = append(places, Place{Account: place.Account, Ref: place.Ref}) // where, so it can key a map against a listing
		}
		return places
	}
	if chunk.Ref == "" {
		return nil
	}
	return []Place{{Ref: chunk.Ref}}
}

// PieceSize is the size of each piece of an erasure-coded Chunk: its sealed
// bytes cut into Data consecutive slices, the last one padded (ADR-0017).
func (chunk Chunk) PieceSize() int64 {
	return (chunk.Size + int64(chunk.Scheme.Data) - 1) / int64(chunk.Scheme.Data)
}

// ErrTooFewPieces means fewer than Data pieces of an erasure-coded Chunk
// can be read, so it can't be rebuilt.
var ErrTooFewPieces = errors.New("content: too few pieces of the Chunk remain")

// Stores are where a drive's Chunks are: Store is the drive's own Content
// Store, which every Chunk recorded before accounts is in and new Chunks
// are still written to, and Accounts are the Storage Accounts by ID.
type Stores struct {
	storage.Store
	Accounts AccountStores // nil with none
}

// AccountStores are the Storage Accounts' Stores by ID, as they are now:
// an account added while Unlocked joins them (#431).
type AccountStores interface {
	Store(id string) storage.Store // nil if there is no such account
	All() map[string]storage.Store
}

// Fixed are AccountStores that don't change.
type Fixed map[string]storage.Store

func (fixed Fixed) Store(id string) storage.Store { return fixed[id] }
func (fixed Fixed) All() map[string]storage.Store { return fixed }

func (stores Stores) account(id string) (storage.Store, error) {
	if id == "" {
		return stores.Store, nil
	}
	if stores.Accounts != nil {
		if store := stores.Accounts.Store(id); store != nil {
			return store, nil
		}
	}
	return nil, fmt.Errorf("content: no Storage Account %q", id)
}

// GetChunk reads length sealed bytes of chunk from offset, from wherever it
// is kept.
func (stores Stores) GetChunk(ctx context.Context, chunk Chunk, offset, length int64) ([]byte, error) {
	switch {
	case !chunk.Placed():
		return stores.Get(ctx, chunk.Ref, offset, length)
	case chunk.Scheme.Copies > 0:
		return stores.getCopy(ctx, chunk, offset, length)
	}
	return stores.getPieces(ctx, chunk, offset, length)
}

// getCopy asks every copy at once and takes the first sound answer, so a
// slow account doesn't hold up a read another answers sooner (#463).
func (stores Stores) getCopy(ctx context.Context, chunk Chunk, offset, length int64) ([]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // the slower ones
	type answer struct {
		data []byte
		err  error
	}
	answers := make(chan answer, len(chunk.Places))
	for _, place := range chunk.Places {
		store, err := stores.account(place.Account) // looked up here, not after a faster copy has answered
		go func() {
			var data []byte
			if err == nil {
				data, err = store.Get(ctx, place.Ref, offset, length)
			}
			if err == nil && offset == 0 && length == chunk.Size && !place.Matches(data) {
				err = fmt.Errorf("content: copy at %s/%s: %w", place.Account, place.Ref, ErrHashMismatch)
			}
			answers <- answer{data, err}
		}()
	}
	var failed []error
	for range chunk.Places {
		got := <-answers
		if got.err == nil {
			return got.data, nil
		}
		failed = append(failed, got.err)
	}
	return nil, errors.Join(failed...)
}

// getPieces reads the range from the data pieces it falls in, all at once
// (#463): they are plain slices of the sealed Chunk, so a read needs no
// decoding.
func (stores Stores) getPieces(ctx context.Context, chunk Chunk, offset, length int64) ([]byte, error) {
	if offset < 0 || length < 0 || offset+length > chunk.Size || len(chunk.Places) < chunk.Scheme.Data {
		return nil, io.ErrUnexpectedEOF
	}
	pieceSize := chunk.PieceSize()
	type part struct {
		piece, within, want int64
		data                []byte
		err                 error
	}
	var parts []*part
	for done := int64(0); done < length; {
		position := offset + done
		each := &part{piece: position / pieceSize, within: position % pieceSize}
		each.want = min(length-done, pieceSize-each.within)
		parts = append(parts, each)
		done += each.want
	}
	var fetching sync.WaitGroup
	for _, each := range parts {
		place := chunk.Places[each.piece]
		store, err := stores.account(place.Account)
		fetching.Go(func() {
			if err == nil {
				each.data, err = store.Get(ctx, place.Ref, each.within, each.want)
			}
			each.err = err
		})
	}
	fetching.Wait()
	out := make([]byte, 0, length)
	for _, each := range parts {
		if each.err != nil {
			return stores.rebuild(ctx, chunk, offset, length, each.err)
		}
		out = append(out, each.data...)
	}
	return out, nil
}

// DeleteAt deletes the objects at places, each from its own account.
func (stores Stores) DeleteAt(ctx context.Context, places ...Place) error {
	byAccount := map[string][]string{}
	for _, place := range places {
		byAccount[place.Account] = append(byAccount[place.Account], place.Ref)
	}
	var failed []error
	for account, refs := range byAccount {
		store, err := stores.account(account)
		if err == nil {
			err = store.Delete(ctx, refs...)
		}
		failed = append(failed, err)
	}
	return errors.Join(failed...)
}

// Listed is what List found in one account.
type Listed struct {
	Account string
	Objects []storage.Object
	Err     error // why the account couldn't be listed; Objects is then empty
}

// ListAll lists the drive's own Content Store and every account. An
// account that can't be listed is returned with its Err, so one failing
// account doesn't stop the rest; the drive's own Store failing does.
func (stores Stores) ListAll(ctx context.Context) ([]Listed, error) {
	var accounts map[string]storage.Store
	if stores.Accounts != nil {
		accounts = stores.Accounts.All()
	}
	listed := make(chan Listed, len(accounts))
	for account, store := range accounts { // all at once, the drive's own too, not one after another (#455)
		go func() {
			objects, err := store.List(ctx)
			if err != nil {
				err = fmt.Errorf("content: listing Storage Account %q: %w", account, err)
			}
			listed <- Listed{Account: account, Objects: objects, Err: err}
		}()
	}
	objects, err := stores.List(ctx)
	all := []Listed{{Objects: objects}}
	for range accounts {
		all = append(all, <-listed)
	}
	if err != nil {
		return nil, err
	}
	return all, nil
}
