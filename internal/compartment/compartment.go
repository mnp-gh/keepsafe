// Package compartment opens and makes Compartments (ADR-0010): top-level
// parts of the drive, each with its own Content Store and Journal Store,
// which the Owner can share with Guests and hand to one of them, the Keeper,
// in the Storage Backend.
//
// A Compartment's Journal Store holds, besides its Journal, a header "h"
// sealed under the Master Key, naming the Compartment's ID and its Content
// Store, and its name "n" sealed the same way (ADR-0015); the Stores' titles
// are random. A secure Compartment (#300) says so in "h", which stays under
// A and B so it is found without Master Key C; its name and everything else
// it stores is sealed in suite 2, under C too, so it stays Closed until C is
// given. The drive's own Journal never mentions a Compartment; a
// rebuild finds them by opening the headers of every Store.
package compartment

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/drive"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/name"
	"obsignet/internal/seal"
	"obsignet/internal/staging"
	"obsignet/internal/storage"
)

const (
	headerName = "h"
	nameName   = "n"
	// JournalSuffix ends the Journal Store's title, so a Guest who owns the
	// Stores knows which one to delete to Shred.
	JournalSuffix = " · Journal"
)

// ErrOwned means the Stores were already handed to another Guest, the
// Keeper; that happens only once.
var ErrOwned = errors.New("compartment: already handed to another Guest")

// header is the plaintext of "h". Its JSON form is part of the stored format.
type header struct {
	ID      string `json:"id"`
	Content string `json:"content"`          // the Content Store's ID
	Secure  bool   `json:"secure,omitempty"` // sealed in suite 2, under Master Key C too
	// Pieces, on the Storage Accounts (#361), names its Stores there: its
	// pieces on every account, and its Journal Store, Pieces+".journal",
	// on both Journal Accounts. Its Content Store stays on Telegram, for
	// overflow and the files stored before it moved.
	Pieces string `json:"pieces,omitempty"`
	// Moved says, in the header left on Telegram, that the Compartment has
	// moved to the Storage Accounts: Find looks for it there.
	Moved bool `json:"moved,omitempty"`
}

// ErrNeedsC means a secure Compartment was to be made or opened without
// Master Key C.
var ErrNeedsC = errors.New("compartment: a secure Compartment needs Master Key C")

// Closed is a secure Compartment found without Master Key C: its header
// read, nothing else.
type Closed struct {
	ID                         string
	header                     header
	contentInfo, journalInfo   storage.StoreInfo
	contentStore, journalStore storage.Store
	pieces                     content.AccountStores // its Stores on the accounts, if it is there
	journalOn                  []string              // the accounts its Journal is on, with "" for Telegram, if it is on the accounts
	telegramJournal            string                // the Telegram Store keeping its Journal beside one account (#424)
	oldJournal                 string                // the Telegram Journal Store it moved from
	resume                     string                // the Pieces of a move cut short, to take up
}

var headerContext = seal.Context("compartment-header")

func nameContext(id string) []byte { return seal.Context("compartment-name", []byte(id)) }

// Local is what Compartments keep on the Gateway's own disk.
type Local struct {
	// Dir holds a directory per Compartment, named by its ID, with a note
	// of its Stores that lets a later Unlock clean up after a Shred done
	// while Locked. Staging may live inside it too.
	Dir string
	// Staging opens a Compartment's Staging. It is closed with the
	// Unlocked period.
	Staging func(id string) (*staging.Staging, error)
	// Cache, if set, makes a Content Store, with its ID, read through the
	// read cache.
	Cache func(store storage.Store, id string) storage.Store
	// Accounts, if set, are the Owner's Storage Accounts (#361): new
	// Compartments are made there, and Telegram ones moved there.
	Accounts Accounts
	// Homes are where Compartments' Journals moved for their chosen
	// accounts, as the drive's Journal says (#424): Find opens those there.
	Homes map[string]index.Home
}

// Compartment is an opened Compartment.
type Compartment struct {
	ID      string
	Drive   *drive.Drive
	Staging *staging.Staging

	nameMu    sync.RWMutex
	name      string // sealed in "n", or a Compartment made before ADR-0015's title
	content   string // Store IDs
	journalID string
	stores    [2]storage.StoreInfo // Content, Journal, titles as at opening
	journal   storage.Store        // its Journal Store, which also holds "h" and "n"
	state     *state
	failed    chan struct{} // signalled on any Store error
	closed    Closed        // what Close gives back, for a secure Compartment
	journalMu sync.Mutex    // guards journal, stores and closed's Journal fields, which MoveJournal changes
}

// journalStore is its Journal Store as it is now.
func (compartment *Compartment) journalStore() storage.Store {
	compartment.journalMu.Lock()
	defer compartment.journalMu.Unlock()
	return compartment.journal
}

// Secure says it is sealed under Master Key C too.
func (compartment *Compartment) Secure() bool { return compartment.closed.header.Secure }

// Closed is what is known of a secure Compartment once its keys are gone,
// for opening it again with OpenClosed.
func (compartment *Compartment) Closed() Closed { return compartment.closed }

// ContentStore is its Content Store's ID.
func (compartment *Compartment) ContentStore() string { return compartment.content }

// Name is the Compartment's name. One made before ADR-0015 is named by its
// Content Store's title, which the Storage Backend can read and whoever
// holds the Storage Account rename, so it comes back with control and bidi
// characters stripped.
func (compartment *Compartment) Name() string { return name.Strip(compartment.sealedName()) }

func (compartment *Compartment) sealedName() string {
	compartment.nameMu.RLock()
	defer compartment.nameMu.RUnlock()
	return compartment.name
}

// Rename seals newName as its "n" (#291), then deletes the old ones, so a
// failure part-way leaves the old name, or both, and the newest is read. One
// made before ADR-0015 gets its first "n"; its Stores' titles stay. key must
// carry C for a secure Compartment.
func (compartment *Compartment) Rename(ctx context.Context, key keys.MasterKeys, newName string) error {
	if compartment.Secure() != key.Three() {
		return ErrNeedsC
	}
	compartment.nameMu.Lock()
	defer compartment.nameMu.Unlock()
	journalStore := compartment.journalStore()
	objects, err := journalStore.List(ctx)
	if err != nil {
		return err
	}
	var old []string
	for _, object := range objects {
		if object.Name == nameName {
			old = append(old, object.Ref)
		}
	}
	if err := put(ctx, journalStore, key.CompartmentNameKeys(), nameName, nameContext(compartment.ID), []byte(newName)); err != nil {
		return err
	}
	compartment.name = newName
	old = replaced(old, nameName)
	if len(old) == 0 {
		return nil
	}
	return journalStore.Delete(ctx, old...)
}

// Stores are its Content Store and Journal Store, with their titles as
// they were when it was opened.
func (compartment *Compartment) Stores() (content, journal storage.StoreInfo) {
	compartment.journalMu.Lock()
	defer compartment.journalMu.Unlock()
	return compartment.stores[0], compartment.stores[1]
}

// Create makes a Compartment named name, shared with nobody yet. Its Stores
// get a random title, the same one for both, so a Keeper can still pair them.
// A secure one takes key with Master Key C; an ordinary one, key without.
func Create(ctx context.Context, sharing storage.Sharing, key keys.MasterKeys, local Local, name string, secure bool) (*Compartment, error) {
	if secure != key.Three() {
		return nil, ErrNeedsC
	}
	token := make([]byte, 8)
	rand.Read(token)
	title := hex.EncodeToString(token)
	contentInfo, contentStore, err := sharing.Create(ctx, title)
	if err != nil {
		return nil, err
	}
	h := header{ID: rand.Text(), Content: contentInfo.ID, Secure: secure}
	var journalInfo storage.StoreInfo
	var journalStore storage.Store
	var pieces content.AccountStores
	var journalOn []string
	if both := onJournalAccounts(local.Accounts, title+AccountsJournalSuffix); both != nil && both.Reachable(ctx) == nil {
		h.Pieces, journalInfo, journalStore = title, storage.StoreInfo{Title: title + AccountsJournalSuffix}, both
		journalOn = journalAccountIDs(local.Accounts)
		pieces = local.Accounts.Stores(title)
	} else if journalInfo, journalStore, err = sharing.Create(ctx, title+JournalSuffix); err != nil {
		return nil, err // the Content Store has no header, so it is never mistaken for a Compartment
	}
	plaintext, err := json.Marshal(h)
	if err != nil {
		return nil, err
	}
	// The name goes first, so a header is never found without it.
	if err := put(ctx, journalStore, key.CompartmentNameKeys(), nameName, nameContext(h.ID), []byte(name)); err != nil {
		return nil, err
	}
	if err := put(ctx, journalStore, key.CompartmentHeaderKeys(), headerName, headerContext, plaintext); err != nil {
		return nil, err
	}
	return open(ctx, key, local, Closed{ID: h.ID, header: h, contentInfo: contentInfo, journalInfo: journalInfo, contentStore: contentStore, journalStore: journalStore, pieces: pieces, journalOn: journalOn}, name)
}

// put seals plaintext under sealKeys and stores it as object.
func put(ctx context.Context, store storage.Store, sealKeys seal.Keys, object string, context, plaintext []byte) error {
	sealed, err := seal.Seal(sealKeys, keys.Epoch, context, plaintext)
	if err != nil {
		return err
	}
	_, err = store.Put(ctx, object, bytes.NewReader(sealed), int64(len(sealed)))
	return err
}

// Find opens every Compartment in the Storage Backend under the drive's
// key, skipping the drive's own Stores, and returns the secure ones Closed.
// A Compartment that can't be opened is logged and left out. Headers are
// read, and Compartments opened, several at a time (#459); a Content Store
// whose Journal Store is known isn't listed at all.
func Find(ctx context.Context, sharing storage.Sharing, key keys.MasterKeys, local Local) ([]*Compartment, []Closed, error) {
	var onAccounts map[string]copied
	var homed map[string]home
	var listing sync.WaitGroup
	listing.Go(func() { onAccounts = findOnAccounts(ctx, key, local) })
	listing.Go(func() { homed = readHomes(ctx, sharing, key, local) })
	infos, err := sharing.Stores(ctx)
	listing.Wait()
	if err != nil {
		return nil, nil, err
	}
	byID, titles, skip := map[string]storage.StoreInfo{}, map[string]bool{}, map[string]bool{}
	for _, info := range infos {
		byID[info.ID] = info
		titles[info.Title] = true
	}
	for _, copied := range onAccounts {
		skip[copied.header.Content] = true
	}
	for _, each := range homed {
		skip[each.header.Content] = true
	}

	type read struct {
		store storage.Store
		h     header
		named sealedName
		ok    bool
		err   error
	}
	reads := make([]read, len(infos))
	inParallel(len(infos), headersAtOnce, func(i int) {
		info := infos[i]
		if info.Title == key.ContentStoreName() || info.Title == key.JournalStoreName() || skip[info.ID] || titles[info.Title+JournalSuffix] {
			return // the drive's, or a Compartment's Content Store, which has no header
		}
		store, err := sharing.Open(ctx, info.ID)
		if err != nil {
			reads[i].err = err
			return
		}
		h, named, ok, err := readHeader(ctx, store, key)
		reads[i] = read{store, h, named, ok, err}
	})
	for _, each := range reads {
		if each.err != nil {
			return nil, nil, each.err
		}
	}

	// What each Compartment opens from, worked out in order; then opened.
	type opening struct {
		label string
		open  func() (*Compartment, *Closed, error)
	}
	var openings []opening
	movedFrom := map[string]string{} // Telegram Journal Store IDs, by Compartment ID
	for i, info := range infos {
		each := reads[i]
		h, named := each.h, each.named
		if !each.ok {
			continue // a Content Store, or not Obsignet's
		}
		if h.Moved {
			movedFrom[h.ID] = info.ID
			continue // opened from the accounts, below
		}
		if h.Pieces != "" {
			// The Telegram side of a Journal kept beside one account (#424),
			// opened below; or one a move left behind.
			if home, ok := local.Homes[h.ID]; ok && home.Telegram != info.ID {
				if err := empty(ctx, sharing, info.ID); err != nil {
					log.Printf("Compartment %s: deleting a Journal it moved from: %v", h.ID, err)
				}
			}
			continue
		}
		var resume string
		if copied, ok := onAccounts[h.ID]; ok {
			resume = copied.header.Pieces // a move cut short: taken up again
			delete(onAccounts, h.ID)
		}
		openings = append(openings, opening{info.Title, func() (*Compartment, *Closed, error) {
			contentStore, err := sharing.Open(ctx, h.Content)
			if err != nil {
				return nil, nil, err
			}
			telegram := Closed{ID: h.ID, header: h, contentInfo: byID[h.Content], journalInfo: info, contentStore: contentStore, journalStore: each.store, resume: resume}
			if h.Secure {
				return nil, &telegram, nil
			}
			if named.err != nil {
				return nil, nil, named.err
			}
			moveIfDue(ctx, key, local, &telegram)
			if !named.found {
				named.name = byID[h.Content].Title // made before ADR-0015
			}
			opened, err := open(ctx, key, local, telegram, named.name)
			return opened, nil, err
		}})
	}
	for _, id := range slices.Sorted(maps.Keys(homed)) {
		each := homed[id]
		openings = append(openings, opening{each.home.Name, func() (*Compartment, *Closed, error) {
			return openHome(ctx, sharing, key, local, each, byID, movedFrom[id])
		}})
	}
	for _, id := range slices.Sorted(maps.Keys(onAccounts)) {
		copied := onAccounts[id]
		openings = append(openings, opening{copied.journalInfo.Title, func() (*Compartment, *Closed, error) {
			h := copied.header
			contentStore, err := sharing.Open(ctx, h.Content)
			if err != nil {
				return nil, nil, err
			}
			on := Closed{ID: h.ID, header: h, contentInfo: byID[h.Content], journalInfo: copied.journalInfo, contentStore: contentStore,
				journalStore: copied.journalStore, pieces: local.Accounts.Stores(h.Pieces), oldJournal: movedFrom[h.ID], journalOn: journalAccountIDs(local.Accounts)}
			if h.Secure {
				return nil, &on, nil
			}
			if copied.named.err != nil {
				return nil, nil, copied.named.err
			}
			name := copied.named.name
			if !copied.named.found {
				name = byID[h.Content].Title // made before ADR-0015
			}
			opened, err := open(ctx, key, local, on, name)
			return opened, nil, err
		}})
	}

	type result struct {
		opened *Compartment
		closed *Closed
	}
	results := make([]result, len(openings))
	inParallel(len(openings), openAtOnce, func(i int) {
		opened, closed, err := openings[i].open()
		if err != nil {
			log.Printf("Compartment %q: %v", openings[i].label, err)
			return
		}
		results[i] = result{opened, closed}
	})
	var found []*Compartment
	var closed []Closed
	for _, each := range results {
		switch {
		case each.opened != nil:
			found = append(found, each.opened)
		case each.closed != nil:
			closed = append(closed, *each.closed)
		}
	}
	return found, closed, nil
}

// headersAtOnce and openAtOnce are how many Stores Find reads a header
// from, and how many Compartments it opens, at a time (#459).
const (
	headersAtOnce = 8
	openAtOnce    = 4
)

// inParallel calls do for 0 to n-1, at most atOnce at a time.
func inParallel(n, atOnce int, do func(i int)) {
	slots := make(chan struct{}, atOnce)
	var running sync.WaitGroup
	for i := range n {
		slots <- struct{}{}
		running.Go(func() {
			defer func() { <-slots }()
			do(i)
		})
	}
	running.Wait()
}

// OpenClosed opens a secure Compartment Find left Closed, with key holding
// Master Key C.
func OpenClosed(ctx context.Context, key keys.MasterKeys, local Local, closed Closed) (*Compartment, error) {
	if !key.Three() {
		return nil, ErrNeedsC
	}
	named, err := readName(ctx, closed.journalStore, key, closed.header)
	if err == nil {
		err = named.err
	}
	if err != nil {
		return nil, err
	}
	moveIfDue(ctx, key, local, &closed)
	return open(ctx, key, local, closed, named.name)
}

// sealedName is a Compartment's "n": not found in one made before
// ADR-0015, and an error if it is there but won't open.
type sealedName struct {
	name  string
	found bool
	err   error
}

// readHeader finds and opens a Store's header, if it has one that opens
// under this Master Key, and the name beside it.
func readHeader(ctx context.Context, store storage.Store, key keys.MasterKeys) (header, sealedName, bool, error) {
	objects, err := store.List(ctx)
	if err != nil {
		return header{}, sealedName{}, false, err
	}
	var h header
	found := false
	for _, object := range objects {
		if object.Name != headerName {
			continue
		}
		sealed, err := store.Get(ctx, object.Ref, 0, object.Size)
		if err != nil {
			return header{}, sealedName{}, false, err
		}
		plaintext, err := seal.OpenBytes(key.CompartmentHeaderKeys(), headerContext, sealed)
		var opened header
		if err == nil && json.Unmarshal(plaintext, &opened) == nil && (!found || opened.Moved) {
			h, found = opened, true // after a move cut short before the old one was deleted, Moved wins
		}
	}
	if !found {
		return header{}, sealedName{}, false, nil
	}
	if h.Secure {
		return h, sealedName{}, true, nil // its name waits for C
	}
	named, err := readName(ctx, store, key, h)
	return h, named, err == nil, err
}

// readName opens the name beside header h, under the name keys: the
// header's, and C's too for a secure Compartment.
func readName(ctx context.Context, store storage.Store, key keys.MasterKeys, h header) (sealedName, error) {
	objects, err := store.List(ctx)
	if err != nil {
		return sealedName{}, err
	}
	var named sealedName
	var newest time.Time
	for _, object := range objects {
		if object.Name != nameName {
			continue
		}
		sealed, err := store.Get(ctx, object.Ref, 0, object.Size)
		if err != nil {
			return sealedName{}, err
		}
		plaintext, err := seal.OpenBytes(key.CompartmentNameKeys(), nameContext(h.ID), sealed)
		// After a rename that broke off before deleting the old one, the newest wins (#291).
		switch {
		case err == nil && (named.err != nil || !named.found || object.Created.After(newest)):
			named, newest = sealedName{name: string(plaintext), found: true}, object.Created
		case !named.found:
			named = sealedName{found: true, err: err}
		}
	}
	if named.err != nil {
		named.err = fmt.Errorf("its name won't open: %w", named.err)
	}
	return named, nil
}

func open(ctx context.Context, key keys.MasterKeys, local Local, closed Closed, name string) (*Compartment, error) {
	h, contentInfo, journalInfo, contentStore, journalStore := closed.header, closed.contentInfo, closed.journalInfo, closed.contentStore, closed.journalStore
	staged, err := local.Staging(h.ID)
	if err != nil {
		return nil, err
	}
	var stagedVersions []content.Version
	for _, version := range staged.Versions() {
		stagedVersions = append(stagedVersions, version.Version)
	}
	if local.Cache != nil {
		contentStore = local.Cache(contentStore, contentInfo.ID)
	}
	failed := make(chan struct{}, 1)
	contentStore, journalStore = watched{contentStore, failed}, watched{journalStore, failed}
	built := index.New()
	s := &state{index: built}
	pieces := closed.pieces
	if local.Cache != nil && pieces != nil {
		pieces = content.CachedAccounts(pieces, h.Pieces, local.Cache) // (#463)
	}
	opened, err := drive.OpenStores(ctx, content.Stores{Store: contentStore, Accounts: pieces}, journalStore, key.CompartmentJournalKeys(h.ID), built, s, stagedVersions)
	if err == nil {
		err = writeNote(local.Dir, key, h.ID, note{Journal: journalInfo.ID, Content: contentInfo.ID})
	}
	if err != nil {
		staged.Close()
		return nil, err
	}
	return &Compartment{ID: h.ID, Drive: opened, Staging: staged, name: name, content: contentInfo.ID,
		journalID: journalInfo.ID, stores: [2]storage.StoreInfo{contentInfo, journalInfo}, journal: journalStore, state: s, failed: failed, closed: closed}, nil
}

// ResealHeader seals "h" and "n" again if either is in an older format than
// key seals (#266): the new ones are put first, then the old ones deleted,
// so the Compartment is always found with its name.
func (compartment *Compartment) ResealHeader(ctx context.Context, key keys.MasterKeys) error {
	journalStore := compartment.journalStore()
	objects, err := journalStore.List(ctx)
	if err != nil {
		return err
	}
	var old []string
	hasName := false
	for _, object := range objects {
		if object.Name != headerName && object.Name != nameName {
			continue
		}
		first, err := journalStore.Get(ctx, object.Ref, 0, 1)
		if err != nil {
			return err
		}
		if key.CompartmentHeaderKeys().Outdated(first) {
			old = append(old, object.Ref)
			hasName = hasName || object.Name == nameName
		}
	}
	if len(old) == 0 {
		return nil
	}
	if hasName {
		if err := put(ctx, journalStore, key.CompartmentNameKeys(), nameName, nameContext(compartment.ID), []byte(compartment.sealedName())); err != nil {
			return err
		}
	}
	plaintext, err := json.Marshal(compartment.closed.header)
	if err != nil {
		return err
	}
	if err := put(ctx, journalStore, key.CompartmentHeaderKeys(), headerName, headerContext, plaintext); err != nil {
		return err
	}
	return journalStore.Delete(ctx, replaced(old, headerName, nameName)...)
}

// replaced leaves out of refs to delete those that are an object's own
// name: on a Store that refs objects by name, as the Storage Accounts do,
// putting it again replaced it, and deleting the ref would delete the new one.
func replaced(refs []string, names ...string) []string {
	return slices.DeleteFunc(refs, func(ref string) bool { return slices.Contains(names, ref) })
}

// Failed is signalled whenever one of the Compartment's Stores fails, as a
// Shred in the Storage Backend would make it.
func (compartment *Compartment) Failed() <-chan struct{} { return compartment.failed }

// Gone says whether the Compartment's Journal Store is gone from the
// Storage Backend: Shredded there.
//
// One on the Storage Accounts is never gone that way: only the Owner Shreds it.
func (compartment *Compartment) Gone(ctx context.Context, sharing storage.Sharing) (bool, error) {
	if compartment.OnAccounts() {
		return false, nil
	}
	_, err := sharing.Open(ctx, compartment.journalID)
	if errors.Is(err, storage.ErrStoreGone) {
		return true, nil
	}
	return false, err
}

// Shred deletes the Compartment from the Storage Backend, the Journal Store
// first, so that what is left is unreadable as soon as it is gone. Stores
// the Storage Account still owns are deleted outright; handed ones are
// emptied, since only their Keeper can delete them. The note stays until
// the Content Store is done.
//
// One on the Storage Accounts (#361) loses its Journal Store from both
// Journal Accounts first, then the Telegram one it moved from, then its
// pieces on every account, then its Content Store.
func (compartment *Compartment) Shred(ctx context.Context, sharing storage.Sharing, dir string) error {
	if !compartment.OnAccounts() {
		if err := empty(ctx, sharing, compartment.journalID); err != nil {
			return err
		}
		return orphaned(ctx, sharing, dir, compartment.ID, compartment.content)
	}
	compartment.journalMu.Lock()
	journalStore, telegramJournal := compartment.closed.journalStore, compartment.closed.telegramJournal
	compartment.journalMu.Unlock()
	if err := deleteAll(ctx, journalStore); err != nil {
		return err
	}
	if telegramJournal != "" {
		if err := empty(ctx, sharing, telegramJournal); err != nil {
			return err
		}
	}
	if old := compartment.closed.oldJournal; old != "" {
		if err := empty(ctx, sharing, old); err != nil {
			return err
		}
	}
	var failed []error
	if compartment.closed.pieces != nil {
		for _, store := range compartment.closed.pieces.All() {
			failed = append(failed, deleteAll(ctx, store))
		}
	}
	if err := errors.Join(failed...); err != nil {
		return err
	}
	return orphaned(ctx, sharing, dir, compartment.ID, compartment.content)
}

// orphaned deletes the Content Store of Shredded Compartment id, then its
// directory in dir.
func orphaned(ctx context.Context, sharing storage.Sharing, dir, id, content string) error {
	if err := empty(ctx, sharing, content); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(dir, id))
}

// empty drops a Store if this account still owns it, and otherwise deletes
// every object in it. One already gone is fine.
func empty(ctx context.Context, sharing storage.Sharing, id string) error {
	err := sharing.Drop(ctx, id)
	if !errors.Is(err, storage.ErrRefused) {
		if errors.Is(err, storage.ErrStoreGone) {
			return nil
		}
		return err
	}
	store, err := sharing.Open(ctx, id)
	if errors.Is(err, storage.ErrStoreGone) {
		return nil
	}
	if err != nil {
		return err
	}
	objects, err := store.List(ctx)
	if err != nil {
		return err
	}
	refs := make([]string, 0, len(objects))
	for _, object := range objects {
		refs = append(refs, object.Ref)
	}
	return store.Delete(ctx, refs...)
}

// Vanished cleans up after every Compartment noted in local.Dir but not
// among found whose Journal Store is gone: Shredded while the Gateway was
// Locked. One whose Journal Store is still there is left alone.
func Vanished(ctx context.Context, sharing storage.Sharing, key keys.MasterKeys, local Local, found []*Compartment) error {
	dirs, err := os.ReadDir(local.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var failed []error
	for _, dir := range dirs {
		id := dir.Name()
		if slices.ContainsFunc(found, func(c *Compartment) bool { return c.ID == id }) {
			continue
		}
		noted, err := readNote(local.Dir, key, id)
		if err != nil {
			log.Printf("Compartment %s: unreadable note left alone: %v", id, err)
			continue
		}
		if noted.Journal == "" {
			continue // on the Storage Accounts, which only the Owner can Shred
		}
		if _, err := sharing.Open(ctx, noted.Journal); !errors.Is(err, storage.ErrStoreGone) {
			continue // not Shredded: it failed to open, which Find has logged
		}
		log.Printf("Compartment %s was Shredded while Locked; deleting what is left", id)
		failed = append(failed, orphaned(ctx, sharing, local.Dir, id, noted.Content))
	}
	return errors.Join(failed...)
}

// note is the plaintext of a Compartment's local note.
type note struct {
	Journal string `json:"journal"`
	Content string `json:"content"`
}

func writeNote(dir string, key keys.MasterKeys, id string, n note) error {
	plaintext, err := json.Marshal(n)
	if err != nil {
		return err
	}
	sealed, err := seal.Seal(key.CompartmentHeaderKeys(), keys.Epoch, seal.Context("compartment-note", []byte(id)), plaintext)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dir, id), 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, id, "note"), sealed, 0o600)
}

func readNote(dir string, key keys.MasterKeys, id string) (note, error) {
	sealed, err := os.ReadFile(filepath.Join(dir, id, "note"))
	if err != nil {
		return note{}, err
	}
	plaintext, err := seal.OpenBytes(key.CompartmentHeaderKeys(), seal.Context("compartment-note", []byte(id)), sealed)
	if err != nil {
		return note{}, err
	}
	var n note
	return n, json.Unmarshal(plaintext, &n)
}

// watched signals failed on any error from its Store but a missing object.
type watched struct {
	storage.Store
	failed chan struct{}
}

func (store watched) signal(err error) error {
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		select {
		case store.failed <- struct{}{}:
		default:
		}
	}
	return err
}

func (store watched) Put(ctx context.Context, name string, data io.Reader, size int64) (string, error) {
	ref, err := store.Store.Put(ctx, name, data, size)
	return ref, store.signal(err)
}

func (store watched) Get(ctx context.Context, ref string, offset, length int64) ([]byte, error) {
	data, err := store.Store.Get(ctx, ref, offset, length)
	return data, store.signal(err)
}

func (store watched) Delete(ctx context.Context, refs ...string) error {
	return store.signal(store.Store.Delete(ctx, refs...))
}

func (store watched) List(ctx context.Context) ([]storage.Object, error) {
	objects, err := store.Store.List(ctx)
	return objects, store.signal(err)
}

// Guests lists who the Compartment is shared with.
func (compartment *Compartment) Guests() []Guest { return compartment.state.list() }

// HasGuest says whether email is one of the Compartment's Guests.
func (compartment *Compartment) HasGuest(email string) bool {
	_, ok := compartment.state.find(email)
	return ok
}

// Keeper is the Guest both Stores were handed to, if any.
func (compartment *Compartment) Keeper() (Guest, bool) {
	for _, guest := range compartment.Guests() {
		if guest.handedAll(compartment.content, compartment.journalID) {
			return guest, true
		}
	}
	return Guest{}, false
}

// AddGuest lets email in, with no part in the Storage Backend. Adding a Guest twice does nothing.
func (compartment *Compartment) AddGuest(ctx context.Context, email string) error {
	if _, ok := compartment.state.find(email); ok {
		return nil
	}
	return compartment.Drive.Journal.Append(ctx, journal.Change{Kind: journal.Guest, Email: email})
}

// Hand lets email in if they aren't already, and makes them the Keeper by
// handing both Stores to them
// as the Storage Backend's account to, confirmed with the Storage Account's
// password. The Content Store goes first, so a Hand that fails half-way
// never leaves the Guest able to Shred without having the files; a retry
// hands only what is left.
func (compartment *Compartment) Hand(ctx context.Context, sharing storage.Sharing, email, to string, password []byte) error {
	if compartment.OnAccounts() {
		return ErrOnAccounts
	}
	for _, guest := range compartment.Guests() {
		if len(guest.Handed) > 0 && !strings.EqualFold(guest.Email, email) {
			return ErrOwned
		}
	}
	if err := compartment.AddGuest(ctx, email); err != nil {
		return err
	}
	for _, id := range []string{compartment.content, compartment.journalID} {
		if guest, _ := compartment.state.find(email); guest.handed(id) {
			continue
		}
		if err := sharing.Hand(ctx, id, to, password); err != nil {
			return fmt.Errorf("compartment: handing %s: %w", id, err)
		}
		if err := compartment.Drive.Journal.Append(ctx, journal.Change{Kind: journal.Handed, Email: email, Store: id, To: to}); err != nil {
			return err
		}
	}
	return nil
}
