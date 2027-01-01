// Package files is the drive as the Owner sees it: the Stored Index with
// the Staged Versions on top. Each change either edits the Staging Manifest
// or goes into the Journal, and Run Stores Staged Versions in the
// background, oldest first. Nothing about a new file reaches the Journal
// until its first Version is Stored.
//
// Name checks and conflicts are left to the caller (#42).
package files

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/drive"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/name"
	"obsignet/internal/placement"
	"obsignet/internal/staging"
	"obsignet/internal/storage"
)

const (
	// stuckAfter is how many failures in a row set a Version aside (#199).
	stuckAfter = 3
	// storeAtOnce is how many Versions are Stored at a time: a photo's time
	// is mostly round trips, so several in flight keep the link busy.
	storeAtOnce = 4
	firstRetry  = time.Second
	maxRetry    = 5 * time.Minute
)

var (
	// ErrNotFound means there is no such file or folder.
	ErrNotFound = errors.New("files: no such file or folder")
	// ErrNotFolder means a file can only go into a folder outside the Trash.
	ErrNotFolder = errors.New("files: not a folder outside the Trash")
	// ErrProtected means a protected Version can't have a thumbnail.
	ErrProtected = errors.New("files: a protected file has no thumbnail")
)

// Files is the opened drive and Staging, for one Unlocked period.
type Files struct {
	// Source finds the Content Store a Staged copy comes from: the drive's
	// for "", or a Compartment's. Set it before Run if there can be copies.
	Source func(space string) (content.Stores, error)
	// Counted, if set, is given each repair pass's figures before it moves
	// anything, so they show while it works (#461).
	Counted func(Report)
	// Yield, if set, is waited on before each Chunk a repair pass looks
	// at, so its moves keep out of browsing's way (#473).
	Yield func(ctx context.Context) error
	// Placement, if set, says where new Versions go among the Storage
	// Accounts (#359); nil keeps every object whole in the drive's own
	// Content Store, as before them. Set it before Run.
	Placement Placement

	mu      sync.Mutex // a Staged file is not edited while Storing records it
	drive   *drive.Drive
	staging *staging.Staging
	stuck   atomic.Int64 // Versions Run has set aside

	firstRetry, maxRetry time.Duration // the constants, unless a test shortens them
}

// Placement is the Storage Accounts as Storing sees them.
type Placement interface {
	// Rooms are the accounts that can take objects now, with their room.
	Rooms() []placement.Account
	// Use counts bytes about to be put on an account against its room, until
	// its room is next read.
	Use(account string, bytes int64)
	// Listed says whether account is in the config, started or not: what
	// was on one removed from it is lost (#362).
	Listed(account string) bool
	// Draining says whether account is to be emptied, so the repair pass
	// moves what it holds elsewhere (#363).
	Draining(account string) bool
	// Any says whether any account is listed and not removed: with none,
	// files are kept as before accounts (#431).
	Any() bool
	// Telegram says whether Telegram may take new objects: it has no
	// limit, or is under it. At its limit it takes nothing (#451).
	Telegram() bool
	// Used is what Obsignet keeps on each account, as last counted and
	// put since: One copy files spread evenly go to the least (#482).
	Used() map[string]int64
}

// Placing says whether new files go to the Storage Accounts.
func (files *Files) Placing() bool { return files.Placement != nil && files.Placement.Any() }

// Chosen are the only Storage Accounts this space keeps its files on, or
// nil for every one (#424).
func (files *Files) Chosen() []string { return files.drive.Index.Chosen() }

// SetChosen records the only Storage Accounts this space keeps its files
// on, none for every one; the repair pass moves what is elsewhere (#424).
func (files *Files) SetChosen(ctx context.Context, accounts []string) error {
	return files.drive.Record(ctx, journal.Change{Kind: journal.UseAccounts, Accounts: accounts})
}

// Rooms are the accounts this space can put objects on now: those with
// room, among those it chose.
func (files *Files) Rooms() []placement.Account {
	rooms := files.Placement.Rooms()
	if chosen := files.Chosen(); chosen != nil {
		rooms = slices.DeleteFunc(slices.Clone(rooms), func(room placement.Account) bool { return !slices.Contains(chosen, room.ID) })
	}
	return rooms
}

// draining says whether this space is to move what it has on account
// elsewhere: the account is draining, or not one it chose (#424).
func (files *Files) draining(account string) bool {
	if files.Placement.Draining(account) {
		return true
	}
	chosen := files.Chosen()
	return chosen != nil && account != placement.Overflow && !slices.Contains(chosen, account)
}

// Stuck is how many Staged Versions Storing has set aside after failing
// stuckAfter times in a row.
func (files *Files) Stuck() int { return int(files.stuck.Load()) }

// Staged says how full this space's Staging is.
func (files *Files) Staged() staging.Usage { return files.staging.Usage() }

func New(opened *drive.Drive, staged *staging.Staging) *Files {
	return &Files{drive: opened, staging: staged, firstRetry: firstRetry, maxRetry: maxRetry}
}

// Totals are a folder's, or the drive's for "": Stored Versions only.
func (files *Files) Totals(id journal.EntryID) journal.Totals { return files.drive.Index.Totals(id) }

// Held is what each account holds of an Entry's stored Versions (#470);
// see index.StoredVersions.
func (files *Files) Held(id journal.EntryID) map[string]content.Holding {
	return content.Held(files.drive.Index.StoredVersions(id))
}

// Entry is an Index Entry with its Staged Versions on top. A file that is
// only Staged has no Stored Versions.
type Entry struct {
	index.Entry
	Staged []staging.Version // oldest first, all newer than the Stored ones
}

// Adder is who added the Entry, as far as changing it goes: whoever saved
// a file's newest Version, Staged or Stored, or created a folder. Empty is
// the Owner.
func (entry Entry) Adder() string {
	if staged := len(entry.Staged); staged > 0 {
		return entry.Staged[staged-1].By
	}
	if stored := len(entry.Versions); stored > 0 {
		return entry.Versions[stored-1].By
	}
	return entry.By
}

// Entries lists every Entry, Stored or only Staged.
func (files *Files) Entries() []Entry {
	var entries []Entry
	at := map[journal.EntryID]int{}
	for _, entry := range files.drive.Index.Entries() {
		at[entry.ID] = len(entries)
		entries = append(entries, Entry{Entry: entry})
	}
	for _, version := range files.staging.Versions() {
		if version.New {
			at[version.Entry] = len(entries)
			entries = append(entries, Entry{Entry: index.Entry{ID: version.Entry, Parent: version.Parent, Name: version.Name, By: version.By}})
		}
		if i, ok := at[version.Entry]; ok {
			entries[i].Staged = append(entries[i].Staged, version)
		}
	}
	return entries
}

// NewFile starts Staging a new file of size bytes in parent, with an
// optional thumbnail. protected says the browser sealed it under a File
// Password; by is the Guest saving it, or empty for the Owner.
func (files *Files) NewFile(masterKey keys.MasterKeys, parent journal.EntryID, name string, size int64, thumbnail []byte, protected bool, by string) (*staging.Upload, error) {
	if !files.isFolder(parent) {
		return nil, ErrNotFolder
	}
	id := journal.EntryID(rand.Text())
	version := staging.Version{Entry: id, New: true, Parent: parent, Name: name, By: by}
	version.Protected = protected
	return files.staging.Begin(masterKey, version, size, thumbnail)
}

// NewVersion starts Staging a new Version of size bytes of a file, saved
// from its Version starting, as NewFile does.
func (files *Files) NewVersion(masterKey keys.MasterKeys, entry journal.EntryID, starting string, size int64, thumbnail []byte, protected bool, by string) (*staging.Upload, error) {
	stored, ok := files.drive.Index.Entry(entry)
	if ok && stored.Folder || !ok && !files.onlyStaged(entry) {
		return nil, ErrNotFound
	}
	version := staging.Version{Entry: entry, Starting: starting, By: by}
	version.Protected = protected
	return files.staging.Begin(masterKey, version, size, thumbnail)
}

// Rename renames a file or folder.
func (files *Files) Rename(ctx context.Context, id journal.EntryID, name string) error {
	files.mu.Lock()
	defer files.mu.Unlock()
	if _, ok := files.drive.Index.Entry(id); ok {
		return files.drive.Record(ctx, journal.Change{Kind: journal.Rename, Entry: id, Name: name})
	}
	return notFound(files.staging.Rename(id, name))
}

// Move moves a file or folder into parent, renaming it to newName in the
// same step unless newName is empty.
func (files *Files) Move(ctx context.Context, id, parent journal.EntryID, newName string) error {
	files.mu.Lock()
	defer files.mu.Unlock()
	if _, ok := files.drive.Index.Entry(id); ok {
		changes := []journal.Change{{Kind: journal.Move, Entry: id, Parent: parent}}
		if newName != "" {
			changes = append(changes, journal.Change{Kind: journal.Rename, Entry: id, Name: newName})
		}
		return files.drive.Record(ctx, changes...)
	}
	if !files.isFolder(parent) {
		return ErrNotFolder
	}
	return notFound(files.staging.Move(id, parent, newName))
}

// Delete discards a file's Staged Versions and moves what is Stored of it to
// the Trash. A file that is only Staged is gone, with nothing journaled.
// Staged files inside a deleted folder go to the Trash with it once Stored.
func (files *Files) Delete(ctx context.Context, id journal.EntryID) error {
	files.mu.Lock()
	defer files.mu.Unlock()
	discarded, err := files.staging.Discard(id)
	if err != nil {
		return err
	}
	files.deleteUploaded(ctx, discarded...)
	if _, ok := files.drive.Index.Entry(id); ok {
		return files.drive.Record(ctx, journal.Change{Kind: journal.Delete, Entry: id})
	}
	if len(discarded) == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteEach is Delete for many Entries in one Journal append (#287). It
// moves every one it can to the Trash and answers why each of the others
// couldn't be.
func (files *Files) DeleteEach(ctx context.Context, ids []journal.EntryID) (map[journal.EntryID]error, error) {
	files.mu.Lock()
	defer files.mu.Unlock()
	failed := map[journal.EntryID]error{}
	var changes []journal.Change
	for _, id := range ids {
		discarded, err := files.staging.Discard(id)
		if err != nil {
			failed[id] = err
			continue
		}
		files.deleteUploaded(ctx, discarded...)
		if _, ok := files.drive.Index.Entry(id); ok {
			changes = append(changes, journal.Change{Kind: journal.Delete, Entry: id})
		} else if len(discarded) == 0 {
			failed[id] = ErrNotFound
		}
	}
	return failed, files.drive.Record(ctx, changes...)
}

// Run Stores Staged Versions, storeAtOnce at a time, oldest first, until
// ctx ends; an Entry's Versions go one at a time, so they are recorded in
// order. When Storing fails it starts no other Version for 1s, then 2s, 4s
// and so on up to 5 minutes, until one succeeds. A Version that fails
// stuckAfter times in a row is set aside and tried again every 5 minutes,
// so the others don't wait behind it (#199); the later Versions of its own
// Entry still do.
func (files *Files) Run(ctx context.Context) {
	type stored struct {
		version staging.Version
		err     error
	}
	done := make(chan stored, storeAtOnce) // never blocks a Store, even after ctx ends
	running := map[string]journal.EntryID{}
	wait := files.firstRetry
	var paused time.Time // starts nothing new until then, after a failure
	failures := map[string]int{}
	aside := map[string]time.Time{} // when to try each set-aside Version again
	for {
		versions := files.staging.Versions()
		forgetGone(versions, failures, aside)
		files.stuck.Store(int64(len(aside)))
		var retry time.Time
		if now := time.Now(); len(running) < storeAtOnce && !now.Before(paused) {
			version, due, ok := next(versions, aside, running, now)
			if ok {
				running[version.ID] = version.Entry
				go func() {
					start := time.Now()
					err := files.store(ctx, version)
					if err == nil {
						log.Printf("Stored Version %s: %d bytes in %s", version.ID, version.Size, time.Since(start).Round(time.Millisecond))
					}
					done <- stored{version, err}
				}()
				continue
			}
			retry = due
		} else if len(running) < storeAtOnce {
			retry = paused
		}
		var retried <-chan time.Time
		if !retry.IsZero() {
			retried = time.After(time.Until(retry))
		}
		select {
		case <-ctx.Done():
			return
		case <-files.staging.Ready():
		case <-retried:
		case result := <-done:
			delete(running, result.version.ID)
			id := result.version.ID
			if result.err == nil {
				delete(failures, id)
				delete(aside, id)
				wait = files.firstRetry
				continue
			}
			if ctx.Err() != nil {
				return
			}
			failures[id]++
			log.Printf("Storing Version %s: %v", id, result.err)
			if failures[id] >= stuckAfter {
				log.Printf("Storing Version %s failed %d times in a row; trying the others first", id, failures[id])
				aside[id] = time.Now().Add(files.maxRetry)
			}
			paused = time.Now().Add(wait)
			wait = min(2*wait, files.maxRetry)
		}
	}
}

// next is the oldest Version to Store now: not being Stored, not set aside
// until after now, and not behind a set-aside or running Version of its
// Entry. Otherwise it is false, with when the first set-aside Version is
// due, if any.
func next(versions []staging.Version, aside map[string]time.Time, running map[string]journal.EntryID, now time.Time) (staging.Version, time.Time, bool) {
	waiting := map[journal.EntryID]bool{}
	for _, entry := range running {
		waiting[entry] = true
	}
	var due time.Time
	for _, version := range versions {
		if waiting[version.Entry] {
			continue
		}
		if at, ok := aside[version.ID]; ok && now.Before(at) {
			waiting[version.Entry] = true
			if due.IsZero() || at.Before(due) {
				due = at
			}
			continue
		}
		return version, time.Time{}, true
	}
	return staging.Version{}, due, false
}

// forgetGone drops the counts of Versions no longer Staged.
func forgetGone(versions []staging.Version, failures map[string]int, aside map[string]time.Time) {
	staged := map[string]bool{}
	for _, version := range versions {
		staged[version.ID] = true
	}
	for id := range failures {
		if !staged[id] {
			delete(failures, id)
			delete(aside, id)
		}
	}
}

// store uploads the Chunks of a Staged Version that are not uploaded yet,
// then records it. Each Chunk's ref is saved as it is uploaded, so a restart
// carries on from there. A Version whose plaintext is Stored already
// uploads nothing and shares that Version's Chunks (#56).
func (files *Files) store(ctx context.Context, version staging.Version) error {
	_, duplicate := files.duplicate(version.Version)
	if !duplicate {
		var err error
		if version, err = files.plan(version); err != nil {
			return err
		}
	}
	for number, chunk := range version.Chunks {
		if chunk.Stored() || duplicate {
			continue
		}
		if err := files.upload(ctx, version, number, chunk); err != nil {
			files.replan(version)
			return err
		}
	}
	if thumbnail := version.Thumbnail; thumbnail != nil && !thumbnail.Stored() && !duplicate {
		if err := files.upload(ctx, version, -1, *thumbnail); err != nil {
			files.replan(version)
			return err
		}
	}

	files.mu.Lock()
	defer files.mu.Unlock()
	at := slices.IndexFunc(files.staging.Versions(), func(staged staging.Version) bool { return staged.ID == version.ID })
	if at < 0 {
		return nil // discarded while it uploaded
	}
	version = files.staging.Versions()[at] // with any rename or move since

	if slices.ContainsFunc(files.drive.Index.Versions(), func(stored content.Version) bool { return stored.ID == version.ID }) {
		return files.staging.Remove(version.ID) // recorded before a restart
	}
	_, entryStored := files.drive.Index.Entry(version.Entry)
	_, parentStored := files.drive.Index.Entry(version.Parent)
	if version.New && version.Parent != "" && !parentStored || !version.New && !entryStored {
		// Its folder, or its file, was Purged.
		files.deleteUploaded(ctx, version)
		return files.staging.Remove(version.ID)
	}

	var changes []journal.Change
	if !version.New && version.Starting != "" && files.newestStored(version.Entry) != version.Starting {
		// Another save landed since this one's base: keep this one as a
		// Conflict Copy beside the file, so neither edit is lost.
		stored, _ := files.drive.Index.Entry(version.Entry)
		version.Entry, version.New, version.Parent = journal.EntryID(rand.Text()), true, stored.Parent
		version.Name = name.ConflictCopy(stored.Name, time.Now(), func(candidate string) bool {
			_, taken := files.Child(stored.Parent, candidate)
			return taken
		})
	}
	if version.New {
		changes = append(changes, journal.Change{Kind: journal.Create, Entry: version.Entry, Parent: version.Parent, Name: version.Name, By: version.By})
	}
	stored := version.Version
	match, duplicate := files.duplicate(version.Version)
	if duplicate {
		stored = match.Shared(version.ID) // the same ID, so a restart can tell it was recorded
	} else if slices.ContainsFunc(stored.Objects(), func(chunk content.Chunk) bool { return !chunk.Stored() }) {
		return errors.New("files: the identical Version is gone; uploading this one after all")
	}
	changes = append(changes, journal.Change{Kind: journal.NewVersion, Entry: version.Entry, Version: &stored, By: version.By})
	if err := files.drive.Record(ctx, changes...); err != nil {
		return err
	}
	if duplicate {
		files.deleteUploaded(ctx, version) // what it uploaded before a restart, now unused
	}
	return files.staging.Remove(version.ID)
}

// plan chooses where the Version's objects go, once, before the first is
// uploaded, and keeps the choice in Staging.
func (files *Files) plan(version staging.Version) (staging.Version, error) {
	if !files.Placing() || version.Plan != nil || slices.ContainsFunc(version.Chunks, content.Chunk.Stored) {
		return version, nil // no accounts, chosen already, or begun before accounts
	}
	rooms := files.Rooms()
	var sizes []int64
	for _, chunk := range version.Chunks {
		sizes = append(sizes, chunk.Size)
	}
	scheme := files.schemeFor(version)
	choose := func(sizes []int64) (placement.Plan, error) {
		if where := files.drive.Index.OneCopyWhere(files.folderFor(version)); scheme == placement.OneCopy && where != "" {
			return placement.OneCopyOn(sizes, rooms, files.Placement.Telegram(), where, files.Placement.Used()) // (#482)
		}
		return placement.Choose(sizes, rooms, files.Placement.Telegram(), scheme)
	}
	chunks, err := choose(sizes)
	if err != nil {
		return version, err
	}
	var thumbnail *placement.Plan
	if version.Thumbnail != nil {
		plan, err := choose([]int64{version.Thumbnail.Size})
		if err != nil {
			return version, err
		}
		thumbnail = &plan
		files.use(plan, []int64{version.Thumbnail.Size})
	}
	files.use(chunks, sizes)
	version.Plan, version.ThumbnailPlan = &chunks, thumbnail
	return version, files.staging.SetPlan(version.ID, version.Plan, version.ThumbnailPlan)
}

func (files *Files) use(plan placement.Plan, sizes []int64) {
	for account, bytes := range plan.Uses(sizes) {
		files.Placement.Use(account, bytes) // Telegram's too, against its limit (#451)
	}
}

// replan clears the plan of a Version none of whose objects is stored yet,
// after an upload failed, so the next attempt chooses again around an
// account that is failing. One begun keeps its accounts.
func (files *Files) replan(version staging.Version) {
	if version.Plan == nil || slices.ContainsFunc(version.Chunks, content.Chunk.Stored) {
		return
	}
	if err := files.staging.SetPlan(version.ID, nil, nil); err != nil && !errors.Is(err, staging.ErrNotFound) {
		log.Printf("files: clearing the plan of %s: %v", version.ID, err)
	}
}

// upload puts one object of a Staged Version, number -1 being its
// thumbnail, into the Content Store and saves its ref. A copy whose source
// is gone is discarded.
func (files *Files) upload(ctx context.Context, version staging.Version, number int, chunk content.Chunk) error {
	data, done, err := files.open(ctx, version, number)
	if version.Copy != nil && (errors.Is(err, storage.ErrNotFound) || errors.Is(err, storage.ErrStoreGone)) {
		log.Printf("files: the source of copy %s is gone: %v", version.ID, err)
		files.mu.Lock()
		defer files.mu.Unlock()
		if discarded, err := files.staging.Discard(version.Entry); err == nil {
			files.deleteUploaded(ctx, discarded...)
		}
		return files.unlessDiscarded(version.ID, err)
	}
	if err != nil {
		return files.unlessDiscarded(version.ID, err)
	}
	stored := chunk
	plan := version.Plan
	if number < 0 {
		plan = version.ThumbnailPlan
	}
	if plan == nil {
		err = content.PutChunk(ctx, files.drive.Content, &stored, data)
	} else {
		err = content.PutPlaced(ctx, files.drive.Content, &stored, readerAt(data), plan.Scheme, plan.Accounts, files.staging.TempDir())
	}
	done()
	if err != nil {
		return err
	}
	if number < 0 {
		err = files.staging.UploadedThumbnail(version.ID, stored)
	} else {
		err = files.staging.Uploaded(version.ID, number, stored)
	}
	if err != nil {
		_ = files.drive.Content.Delete(ctx, stored.Ref) // if this fails too, Cleanup deletes it later
		return files.unlessDiscarded(version.ID, err)
	}
	return nil
}

// open reads one object of a Staged Version, -1 being its thumbnail: from
// Staging's disk, or for a copy from the Store it is copied from. Call done
// when finished with it.
func (files *Files) open(ctx context.Context, version staging.Version, number int) (data io.Reader, done func(), err error) {
	if version.Copy != nil {
		source, err := files.Source(version.Copy.From)
		if err != nil {
			return nil, nil, err
		}
		var size int64 // shortcut: a whole object in memory, up to 128 MB; stream it if copies crowd memory
		if number < 0 {
			size = version.Thumbnail.Size
		} else {
			size = version.Chunks[number].Size
		}
		object, err := source.GetChunk(ctx, version.Copy.Source(number), 0, size)
		return bytes.NewReader(object), func() {}, err
	}
	var file *os.File
	if number < 0 {
		file, err = files.staging.Thumbnail(version.ID)
	} else {
		file, err = files.staging.Chunk(version.ID, number)
	}
	if err != nil {
		return nil, nil, err
	}
	return file, func() { file.Close() }, nil
}

// duplicate finds a Stored Version, not Damaged, holding the same
// plaintext as version.
func (files *Files) duplicate(version content.Version) (content.Version, bool) {
	for _, stored := range files.drive.Index.Versions() {
		if version.Same(stored) && !slices.ContainsFunc(files.drive.Damaged(), func(damaged content.Version) bool { return damaged.ID == stored.ID }) {
			return stored, true
		}
	}
	return content.Version{}, false
}

// unlessDiscarded is err, unless the Version was discarded meanwhile, which
// is no failure.
func (files *Files) unlessDiscarded(versionID string, err error) error {
	if !slices.ContainsFunc(files.staging.Versions(), func(staged staging.Version) bool { return staged.ID == versionID }) {
		return nil
	}
	return err
}

// deleteUploaded deletes the Chunks discarded Versions had already uploaded.
// What it can't delete is left for Cleanup.
func (files *Files) deleteUploaded(ctx context.Context, versions ...staging.Version) {
	var places []content.Place
	for _, version := range versions {
		for _, chunk := range version.Objects() {
			places = append(places, chunk.Locations()...)
		}
	}
	if err := files.drive.Content.DeleteAt(ctx, places...); err != nil {
		log.Printf("files: deleting %d discarded Chunks: %v", len(places), err)
	}
}

// Version finds a Version of a file, Staged or Stored, as it is now.
func (files *Files) Version(id journal.EntryID, versionID string) (content.Version, bool) {
	entry, ok := files.Entry(id)
	for _, stored := range entry.Versions {
		if ok && stored.ID == versionID {
			return stored.Version, true
		}
	}
	for _, staged := range entry.Staged {
		if ok && staged.ID == versionID {
			return staged.Version, true
		}
	}
	return content.Version{}, false
}

// Chunks reads a Version's Chunks from the Content Store once uploaded,
// and before that from Staging's disk, or for a copy from its source.
func (files *Files) Chunks(ctx context.Context, versionID string) func(number int, chunk content.Chunk) io.ReaderAt {
	stored := content.FromStore(ctx, files.drive.Content)
	copied := files.copied(versionID)
	return func(number int, chunk content.Chunk) io.ReaderAt {
		switch {
		case chunk.Stored():
			return stored(number, chunk)
		case copied != nil:
			return sourceChunk{ctx, files, copied, number, chunk}
		}
		return stagedChunk{files.staging, versionID, number}
	}
}

// copied is the Staged copy with this Version ID, or nil.
func (files *Files) copied(versionID string) *staging.Copy {
	for _, version := range files.staging.Versions() {
		if version.ID == versionID {
			return version.Copy
		}
	}
	return nil
}

// sourceChunk reads a Staged copy's Chunk from the Store it is copied from.
type sourceChunk struct {
	ctx    context.Context
	files  *Files
	copied *staging.Copy
	number int
	chunk  content.Chunk
}

func (chunk sourceChunk) ReadAt(buffer []byte, offset int64) (int, error) {
	source, err := chunk.files.Source(chunk.copied.From)
	if err != nil {
		return 0, err
	}
	at := chunk.copied.Source(chunk.number)
	at.Size = chunk.chunk.Size
	return content.FromStore(chunk.ctx, source)(chunk.number, at).ReadAt(buffer, offset)
}

// stagedChunk reads a Staged Chunk from disk, opening it for each read so
// nothing is left open if Storing removes it meanwhile.
type stagedChunk struct {
	staging   *staging.Staging
	versionID string
	number    int
}

func (chunk stagedChunk) ReadAt(buffer []byte, offset int64) (int, error) {
	file, err := chunk.staging.Chunk(chunk.versionID, chunk.number)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	return file.ReadAt(buffer, offset)
}

// Thumbnail returns the thumbnail of a Version of a file, Staged or Stored.
func (files *Files) Thumbnail(ctx context.Context, masterKey keys.MasterKeys, id journal.EntryID, versionID string) ([]byte, error) {
	version, ok := files.Version(id, versionID)
	if !ok {
		return nil, ErrNotFound
	}
	return content.ReadThumbnail(masterKey, version, func(thumbnail content.Chunk) ([]byte, error) {
		if thumbnail.Stored() {
			return files.drive.Content.GetChunk(ctx, thumbnail, 0, thumbnail.Size)
		}
		if copied := files.copied(versionID); copied != nil {
			source, err := files.Source(copied.From)
			if err != nil {
				return nil, err
			}
			return source.GetChunk(ctx, copied.Source(-1), 0, thumbnail.Size)
		}
		file, err := files.staging.Thumbnail(versionID)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		return io.ReadAll(file)
	})
}

// AddThumbnail gives a Stored Version that has no thumbnail this one, and
// every Version sharing its Chunks with it (#339). A Version with one
// already keeps it; a protected one, which the Gateway can't read, never
// gets one.
func (files *Files) AddThumbnail(ctx context.Context, masterKey keys.MasterKeys, id journal.EntryID, versionID string, thumbnail []byte) error {
	entry, ok := files.drive.Index.Entry(id)
	at := slices.IndexFunc(entry.Versions, func(version index.Version) bool { return version.ID == versionID })
	if !ok || at < 0 {
		return ErrNotFound
	}
	version := entry.Versions[at].Version
	switch {
	case version.Protected:
		return ErrProtected
	case version.Thumbnail != nil:
		return nil
	}
	added, err := content.AddThumbnail(ctx, files.drive.Content, masterKey, version, thumbnail)
	if err != nil {
		return err
	}
	return files.drive.Record(ctx, journal.Change{Kind: journal.Thumbnail, Version: &added})
}

// isFolder says whether a file can go into id: the root, or a Stored folder
// outside the Trash.
func (files *Files) isFolder(id journal.EntryID) bool {
	if id == "" {
		return true
	}
	folder, ok := files.drive.Index.Entry(id)
	if !ok || !folder.Folder || !folder.Trashed.IsZero() {
		return false
	}
	return !slices.ContainsFunc(files.drive.Index.Ancestors(id), func(ancestor index.Entry) bool { return !ancestor.Trashed.IsZero() })
}

func (files *Files) onlyStaged(id journal.EntryID) bool {
	return slices.ContainsFunc(files.staging.Versions(), func(version staging.Version) bool { return version.Entry == id && version.New })
}

func notFound(err error) error {
	if errors.Is(err, staging.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

// Child is the file or folder in parent whose name clashes with childName,
// outside the Trash, whether Stored or only Staged.
func (files *Files) Child(parent journal.EntryID, childName string) (Entry, bool) {
	for _, entry := range files.Entries() {
		if entry.Parent == parent && name.Same(entry.Name, childName) && entry.Trashed.IsZero() {
			return entry, true
		}
	}
	return Entry{}, false
}

// Entry is one Entry, Stored or only Staged.
func (files *Files) Entry(id journal.EntryID) (Entry, bool) {
	for _, entry := range files.Entries() {
		if entry.ID == id {
			return entry, true
		}
	}
	return Entry{}, false
}

// Newest is the ID of a file's newest Version, Staged or Stored, or "" if
// it has none.
func (files *Files) Newest(id journal.EntryID) string {
	if entry, ok := files.Entry(id); ok && len(entry.Staged) > 0 {
		return entry.Staged[len(entry.Staged)-1].ID
	}
	return files.newestStored(id)
}

func (files *Files) newestStored(id journal.EntryID) string {
	if stored, ok := files.drive.Index.Entry(id); ok && len(stored.Versions) > 0 {
		return stored.Versions[len(stored.Versions)-1].ID
	}
	return ""
}

// MakeFolder makes a folder named name in parent for by (empty for the
// Owner) and returns its ID. Folders are journaled at once, so a Staged
// file's folder is always Stored.
func (files *Files) MakeFolder(ctx context.Context, parent journal.EntryID, name, by string) (journal.EntryID, error) {
	if !files.isFolder(parent) {
		return "", ErrNotFolder
	}
	id := journal.EntryID(rand.Text())
	return id, files.drive.Record(ctx, journal.Change{Kind: journal.Create, Entry: id, Parent: parent, Name: name, Folder: true, By: by})
}

// Restore brings a Stored file or folder back from the Trash.
func (files *Files) Restore(ctx context.Context, id journal.EntryID) error {
	return files.stored(id, func() error { return files.drive.Restore(ctx, id) })
}

// RestoreEach is Restore for many Entries in one Journal append (#287).
func (files *Files) RestoreEach(ctx context.Context, ids []journal.EntryID) (map[journal.EntryID]error, error) {
	return files.drive.RestoreEach(ctx, ids)
}

// Purge is Delete Permanently: it removes an Entry in the Trash for good.
func (files *Files) Purge(ctx context.Context, id journal.EntryID) error {
	return files.stored(id, func() error { return files.drive.Purge(ctx, id) })
}

// EmptyTrash Purges everything in the Trash.
func (files *Files) EmptyTrash(ctx context.Context) error {
	var ids []journal.EntryID
	for _, entry := range files.drive.Index.Entries() {
		if !entry.Trashed.IsZero() {
			ids = append(ids, entry.ID)
		}
	}
	return files.drive.Purge(ctx, ids...)
}

// RestoreVersion makes an earlier Stored Version of a file its newest.
func (files *Files) RestoreVersion(ctx context.Context, id journal.EntryID, versionID string) error {
	return files.stored(id, func() error { return files.drive.RestoreVersion(ctx, id, versionID) })
}

// Mirror marks a folder as a Mirrored Folder, or unmarks it.
func (files *Files) Mirror(ctx context.Context, id journal.EntryID, marked bool) error {
	return files.stored(id, func() error {
		if marked {
			return files.drive.Mirror(ctx, id)
		}
		return files.drive.Record(ctx, journal.Change{Kind: journal.Unmirror, Entry: id})
	})
}

// stored runs change if id is a Stored Entry.
func (files *Files) stored(id journal.EntryID, change func() error) error {
	if _, ok := files.drive.Index.Entry(id); !ok {
		return ErrNotFound
	}
	return change()
}

// Copy copies Entry id from another space's Files, from, into parent here as
// name, for the Owner: a folder with everything in it outside the Trash, a
// file as its newest Stored Version. Folders are made at once; each file is
// Staged as a copy, which Storing completes without decrypting anything.
// space names from for Source. It returns the new Entry, or "" if id is a
// file with nothing Stored yet, and the files left out for that reason.
//
// With reseal, between a secure Compartment and anywhere else (#300), each
// file is instead decrypted and sealed again for here, in the background:
// it appears once it is Staged.
func (files *Files) Copy(ctx context.Context, from *Files, space string, id, parent journal.EntryID, name string, reseal *Reseal) (journal.EntryID, []journal.EntryID, error) {
	entry, ok := from.Entry(id)
	if !ok || !entry.Trashed.IsZero() {
		return "", nil, ErrNotFound
	}
	if !entry.Folder {
		if len(entry.Versions) == 0 {
			return "", []journal.EntryID{id}, nil
		}
		if !files.isFolder(parent) {
			return "", nil, ErrNotFolder
		}
		newest := entry.Versions[len(entry.Versions)-1].Version
		if reseal != nil {
			copyID := journal.EntryID(rand.Text())
			reseal.Run(func(ctx context.Context) {
				if err := files.copyResealed(ctx, from, reseal, id, newest, copyID, parent, name); err != nil {
					log.Printf("Copy of %s, sealed again: %v", id, err)
				}
			})
			return copyID, nil, nil
		}
		copied := &staging.Copy{From: space}
		version := staging.Version{Version: newest.Shared(rand.Text()), Entry: journal.EntryID(rand.Text()), New: true, Parent: parent, Name: name, Copy: copied}
		version.Chunks = slices.Clone(version.Chunks)
		for i, chunk := range version.Chunks {
			copied.Chunks = append(copied.Chunks, chunk.Ref)
			copied.Sources = append(copied.Sources, chunk)
			version.Chunks[i] = unstored(chunk)
		}
		if version.Thumbnail != nil {
			source := *version.Thumbnail
			copied.Thumbnail, copied.ThumbnailSource = source.Ref, &source
			thumbnail := unstored(source)
			version.Thumbnail = &thumbnail
		}
		return version.Entry, nil, files.staging.AddCopy(version)
	}
	folder, err := files.MakeFolder(ctx, parent, name, "")
	if err != nil {
		return "", nil, err
	}
	children, err := from.Children(id)
	if err != nil {
		return "", nil, err
	}
	var leftOut []journal.EntryID
	for _, child := range children {
		_, left, err := files.Copy(ctx, from, space, child.ID, folder, child.Name, reseal)
		if err != nil {
			return "", nil, err
		}
		leftOut = append(leftOut, left...)
	}
	return folder, leftOut, nil
}

// Reseal is how Copy seals again what it copies between spaces sealed
// differently: Keys gives the source's and this space's keys when a file's
// turn comes (clear both), and Run runs each file's copy in the background.
type Reseal struct {
	Keys func() (from, to keys.MasterKeys, err error)
	Run  func(func(context.Context))
}

// resealPiece is how much plaintext a re-sealing Copy reads at a time.
const resealPiece = 4 << 20

// copyResealed Stages version of Entry id in from as a new file copyID in
// parent here: read and opened under from's keys, sealed under this
// space's, as an upload would be.
func (files *Files) copyResealed(ctx context.Context, from *Files, reseal *Reseal, id journal.EntryID, version content.Version, copyID, parent journal.EntryID, name string) error {
	fromKey, toKey, err := reseal.Keys()
	if err != nil {
		return err
	}
	defer fromKey.Clear()
	defer toKey.Clear()
	thumbnail, err := from.Thumbnail(ctx, fromKey, id, version.ID)
	if err != nil {
		thumbnail = nil // none, or it won't open: the copy goes without
	}
	if !files.isFolder(parent) {
		return ErrNotFolder
	}
	upload, err := files.staging.Begin(toKey, staging.Version{Entry: copyID, New: true, Parent: parent, Name: name, Version: content.Version{Protected: version.Protected}}, version.Size, thumbnail)
	if err != nil {
		return err
	}
	for offset := int64(0); offset < version.Size; offset += resealPiece {
		plaintext, err := content.ReadFrom(from.Chunks(ctx, version.ID), fromKey, version, offset, min(resealPiece, version.Size-offset))
		if err == nil {
			_, err = upload.Write(plaintext)
		}
		clear(plaintext)
		if err != nil {
			upload.Abort()
			return err
		}
	}
	return upload.Commit()
}

// Asking is how uploads here ask for a File Password.
func (files *Files) Asking() string { return files.drive.Index.Asking() }

// SetAsking records how uploads here ask for a File Password.
func (files *Files) SetAsking(ctx context.Context, asking string) error {
	return files.drive.Record(ctx, journal.Change{Kind: journal.Ask, Asking: asking})
}

// Scheme is how new files here are kept on the Storage Accounts (#362).
func (files *Files) Scheme() content.Scheme {
	if scheme := files.drive.Index.Scheme(); scheme != nil {
		return *scheme
	}
	return placement.Default
}

// schemeFor is how a Staged Version is kept: as schemeIn its folder.
func (files *Files) schemeFor(version staging.Version) content.Scheme {
	return files.schemeIn(files.folderFor(version))
}

// folderFor is the folder a Staged Version's file is in.
func (files *Files) folderFor(version staging.Version) journal.EntryID {
	if version.New {
		return version.Parent
	}
	entry, _ := files.drive.Index.Entry(version.Entry)
	return entry.Parent
}

// OneCopyWhere is where One copy files in folder id go (#482), "" for the
// account with the most room.
func (files *Files) OneCopyWhere(id journal.EntryID) string {
	return files.drive.Index.OneCopyWhere(id)
}

// SetOneCopyWhere records where One copy files in folder id and below go,
// "" to follow its folder (#482).
func (files *Files) SetOneCopyWhere(ctx context.Context, id journal.EntryID, where string) error {
	return files.stored(id, func() error {
		return files.drive.Record(ctx, journal.Change{Kind: journal.OneCopyWhere, Entry: id, Where: where})
	})
}

// schemeIn is how new files in folder are kept: One copy if it keeps one
// copy (#362), and otherwise the scheme here, or the default if that is One
// copy and the folder chose coding.
func (files *Files) schemeIn(folder journal.EntryID) content.Scheme {
	scheme := files.Scheme()
	switch files.drive.Index.KeptAs(folder) {
	case journal.KeepOneCopy:
		return placement.OneCopy
	case journal.KeepCoded:
		if scheme == placement.OneCopy {
			return placement.Default
		}
	}
	return scheme
}

// OneCopy says whether new files in folder id are kept as one copy.
func (files *Files) OneCopy(id journal.EntryID) bool {
	return files.drive.Index.KeptAs(id) == journal.KeepOneCopy
}

// SetOneCopy makes new files in folder id and below keep one copy, or not:
// it follows its folder when that already gives what is asked, and says so
// itself otherwise.
func (files *Files) SetOneCopy(ctx context.Context, id journal.EntryID, on bool) error {
	return files.stored(id, func() error {
		entry, _ := files.drive.Index.Entry(id)
		keep := ""
		switch inherited := files.drive.Index.KeptAs(entry.Parent) == journal.KeepOneCopy; {
		case on && !inherited:
			keep = journal.KeepOneCopy
		case !on && inherited:
			keep = journal.KeepCoded
		}
		if keep == entry.Keep {
			return nil
		}
		return files.drive.Record(ctx, journal.Change{Kind: journal.Keep, Entry: id, Keep: keep})
	})
}

// RemoveAccount records that a Storage Account is removed for good (#363).
func (files *Files) RemoveAccount(ctx context.Context, account string) error {
	return files.drive.Record(ctx, journal.Change{Kind: journal.RemoveAccount, Account: account})
}

// SetLimit records the most Obsignet uses of a Storage Account, 0 for no
// limit (#443).
func (files *Files) SetLimit(ctx context.Context, account string, bytes int64) error {
	return files.drive.Record(ctx, journal.Change{Kind: journal.Limit, Account: account, Bytes: bytes})
}

// SetEmail records which Google account a Google Drive account is (#452).
func (files *Files) SetEmail(ctx context.Context, account, email string) error {
	return files.drive.Record(ctx, journal.Change{Kind: journal.AccountEmail, Account: account, Email: email})
}

// SetDraining records whether a Storage Account, "" for Telegram, is
// draining (#438).
func (files *Files) SetDraining(ctx context.Context, account string, draining bool) error {
	return files.drive.Record(ctx, journal.Change{Kind: journal.DrainAccount, Account: account, Draining: draining})
}

// Drained are the Storage Accounts draining from the drive (#438).
func (files *Files) Drained() []string { return files.drive.Index.Drained() }

// SetName records the name a Storage Account shows as, "" for its ID
// again (#457).
func (files *Files) SetName(ctx context.Context, account, name string) error {
	return files.drive.Record(ctx, journal.Change{Kind: journal.AccountName, Account: account, Name: name})
}

// Names are the names Storage Accounts show as, by ID (#457).
func (files *Files) Names() map[string]string { return files.drive.Index.Names() }

// SetHome records where Compartment id's Journal now is (#424).
func (files *Files) SetHome(ctx context.Context, id string, home index.Home) error {
	return files.drive.Record(ctx, journal.Change{Kind: journal.CompartmentJournal, Compartment: id, Name: home.Name, Accounts: home.Accounts, Store: home.Telegram})
}

// ForgetHome drops where Compartment id's Journal was, once it is Shredded.
func (files *Files) ForgetHome(ctx context.Context, id string) error {
	if _, ok := files.drive.Index.Homes()[id]; !ok {
		return nil
	}
	return files.drive.Record(ctx, journal.Change{Kind: journal.CompartmentJournal, Compartment: id})
}

// Emails are the Google account each Google Drive account is, by ID.
func (files *Files) Emails() map[string]string { return files.drive.Index.Emails() }

// Limits are the most Obsignet uses of each Storage Account with a limit.
func (files *Files) Limits() map[string]int64 { return files.drive.Index.Limits() }

// Removed are the Storage Accounts removed for good.
func (files *Files) Removed() []string { return files.drive.Index.Removed() }

// SetScheme records how new files here are kept; files already stored stay
// as they are.
func (files *Files) SetScheme(ctx context.Context, scheme content.Scheme) error {
	return files.drive.Record(ctx, journal.Change{Kind: journal.Protect, Scheme: &scheme})
}

// readerAt is data as an io.ReaderAt, which a staged file and a copy's
// bytes already are.
func readerAt(data io.Reader) io.ReaderAt {
	if at, ok := data.(io.ReaderAt); ok {
		return at
	}
	all, err := io.ReadAll(data)
	if err != nil {
		return failingReaderAt{err}
	}
	return bytes.NewReader(all)
}

type failingReaderAt struct{ err error }

func (r failingReaderAt) ReadAt([]byte, int64) (int, error) { return 0, r.err }

// unstored is chunk as a copy starts with it: nowhere yet.
func unstored(chunk content.Chunk) content.Chunk {
	chunk.Ref, chunk.Scheme, chunk.Places, chunk.SHA256 = "", nil, nil, ""
	return chunk
}
