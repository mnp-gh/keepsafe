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
	"time"

	"obsignet/internal/content"
	"obsignet/internal/journal"
	"obsignet/internal/name"
	"obsignet/internal/placement"
	"obsignet/internal/staging"
	"obsignet/internal/storage"
)

const (
	stuckAfter  = 3
	storeAtOnce = 4
	firstRetry  = time.Second
	maxRetry    = 5 * time.Minute
)

type storer struct{ files *Files }

// Run Stores Staged Versions, storeAtOnce at a time, oldest first, until
// ctx ends; an Entry's Versions go one at a time, so they are recorded in
// order. When Storing fails it starts no other Version for 1s, then 2s, 4s
// and so on up to 5 minutes, until one succeeds. A Version that fails
// stuckAfter times in a row is set aside and tried again every 5 minutes,
// so the others don't wait behind it (#199); the later Versions of its own
// Entry still do.
func (files *Files) Run(ctx context.Context) { storer{files}.run(ctx) }

func (s storer) run(ctx context.Context) {
	files := s.files
	type stored struct {
		version staging.Version
		err     error
	}
	done := make(chan stored, storeAtOnce)
	running := map[string]journal.EntryID{}
	wait := files.firstRetry
	var paused time.Time
	failures := map[string]int{}
	aside := map[string]time.Time{}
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
					err := s.store(ctx, version)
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

func (s storer) store(ctx context.Context, version staging.Version) error {
	if _, duplicate := s.duplicate(version.Version); !duplicate {
		var err error
		if version, err = s.plan(version); err != nil {
			return err
		}
		if err := s.uploadAll(ctx, version); err != nil {
			return err
		}
	}
	s.files.mu.Lock()
	defer s.files.mu.Unlock()
	return s.record(ctx, version.ID)
}

func (s storer) uploadAll(ctx context.Context, version staging.Version) error {
	for number, chunk := range version.Chunks {
		if chunk.Stored() {
			continue
		}
		if err := s.upload(ctx, version, number, chunk); err != nil {
			s.replan(version)
			return err
		}
	}
	if thumbnail := version.Thumbnail; thumbnail != nil && !thumbnail.Stored() {
		if err := s.upload(ctx, version, -1, *thumbnail); err != nil {
			s.replan(version)
			return err
		}
	}
	return nil
}

func (s storer) record(ctx context.Context, versionID string) error {
	files := s.files
	at := slices.IndexFunc(files.staging.Versions(), func(staged staging.Version) bool { return staged.ID == versionID })
	if at < 0 {
		return nil
	}
	version := files.staging.Versions()[at]
	if slices.ContainsFunc(files.drive.Index.Versions(), func(stored content.Version) bool { return stored.ID == version.ID }) {
		return files.staging.Remove(version.ID)
	}
	if s.orphaned(version) {
		files.deleteUploaded(ctx, version)
		return files.staging.Remove(version.ID)
	}
	version = s.unlessConflict(version)
	var changes []journal.Change
	if version.New {
		changes = append(changes, journal.Change{Kind: journal.Create, Entry: version.Entry, Parent: version.Parent, Name: version.Name, By: version.By})
	}
	stored := version.Version
	match, duplicate := s.duplicate(version.Version)
	if duplicate {
		stored = match.Shared(version.ID)
	} else if slices.ContainsFunc(stored.Objects(), func(chunk content.Chunk) bool { return !chunk.Stored() }) {
		return errors.New("files: the identical Version is gone; uploading this one after all")
	}
	changes = append(changes, journal.Change{Kind: journal.NewVersion, Entry: version.Entry, Version: &stored, By: version.By})
	if err := files.drive.Record(ctx, changes...); err != nil {
		return err
	}
	if duplicate {
		files.deleteUploaded(ctx, version)
	}
	return files.staging.Remove(version.ID)
}

func (s storer) orphaned(version staging.Version) bool {
	_, entryStored := s.files.drive.Index.Entry(version.Entry)
	_, parentStored := s.files.drive.Index.Entry(version.Parent)
	return version.New && version.Parent != "" && !parentStored || !version.New && !entryStored
}

func (s storer) unlessConflict(version staging.Version) staging.Version {
	files := s.files
	if version.New || version.Starting == "" || files.newestStored(version.Entry) == version.Starting {
		return version
	}
	stored, _ := files.drive.Index.Entry(version.Entry)
	version.Entry, version.New, version.Parent = journal.EntryID(rand.Text()), true, stored.Parent
	version.Name = name.ConflictCopy(stored.Name, time.Now(), func(candidate string) bool {
		_, taken := files.Child(stored.Parent, candidate)
		return taken
	})
	return version
}

func (s storer) plan(version staging.Version) (staging.Version, error) {
	files := s.files
	if !files.Placing() || version.Plan != nil || slices.ContainsFunc(version.Chunks, content.Chunk.Stored) {
		return version, nil
	}
	rooms := files.Rooms()
	var sizes []int64
	for _, chunk := range version.Chunks {
		sizes = append(sizes, chunk.Size)
	}
	folder, archived := files.folderFor(version), files.archivedFor(version)
	chunks, err := files.chooseNew(sizes, rooms, folder, archived)
	if err != nil {
		return version, err
	}
	var thumbnail *placement.Plan
	if version.Thumbnail != nil {
		plan, err := files.chooseNew([]int64{version.Thumbnail.Size}, rooms, folder, archived)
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

func (files *Files) chooseNew(sizes []int64, rooms []placement.Account, folder journal.EntryID, archived bool) (placement.Plan, error) {
	if archived {
		if plan, err := files.onArchive(sizes); err == nil {
			return plan, nil
		}
	}
	return files.choose(sizes, rooms, folder, files.schemeIn(folder))
}

func (files *Files) choose(sizes []int64, rooms []placement.Account, folder journal.EntryID, scheme content.Scheme) (placement.Plan, error) {
	ticked, spread := files.OneCopyWhere(folder)
	if scheme == placement.OneCopy {
		return placement.OneCopyOn(sizes, rooms, ticked, spread, files.Placement.Used())
	}
	return placement.Choose(sizes, placement.Preferring(rooms, ticked, spread, files.Placement.Used()), scheme)
}

func (files *Files) use(plan placement.Plan, sizes []int64) {
	for account, bytes := range plan.Uses(sizes) {
		files.Placement.Use(account, bytes)
	}
}

func (s storer) replan(version staging.Version) {
	if version.Plan == nil || slices.ContainsFunc(version.Chunks, content.Chunk.Stored) {
		return
	}
	if err := s.files.staging.SetPlan(version.ID, nil, nil); err != nil && !errors.Is(err, staging.ErrNotFound) {
		log.Printf("files: clearing the plan of %s: %v", version.ID, err)
	}
}

func (s storer) upload(ctx context.Context, version staging.Version, number int, chunk content.Chunk) error {
	files := s.files
	plan := version.Plan
	if number < 0 {
		plan = version.ThumbnailPlan
	}
	free, err := files.Memory.hold(ctx, chunk.Size, storeMemory(version, number, chunk, plan))
	if err != nil {
		return err
	}
	defer free()
	data, done, err := s.open(ctx, version, number)
	if version.Copy != nil && (errors.Is(err, storage.ErrNotFound) || errors.Is(err, storage.ErrStoreGone)) {
		log.Printf("files: the source of copy %s is gone: %v", version.ID, err)
		files.mu.Lock()
		defer files.mu.Unlock()
		if discarded, err := files.staging.Discard(version.Entry); err == nil {
			files.deleteUploaded(ctx, discarded...)
		}
		return s.unlessDiscarded(version.ID, err)
	}
	if err != nil {
		return s.unlessDiscarded(version.ID, err)
	}
	stored := chunk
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
		_ = files.drive.Content.Delete(ctx, stored.Ref)
		return s.unlessDiscarded(version.ID, err)
	}
	return nil
}

func storeMemory(version staging.Version, number int, chunk content.Chunk, plan *placement.Plan) int64 {
	var scheme *content.Scheme
	if plan != nil {
		scheme = plan.Scheme
	}
	var source *content.Chunk
	if version.Copy != nil {
		from := version.Copy.Source(number)
		source = &from
	}
	return content.StoreMemory(chunk, scheme, source)
}

func (s storer) open(ctx context.Context, version staging.Version, number int) (data io.Reader, done func(), err error) {
	files := s.files
	if version.Copy != nil {
		source, err := files.Source(version.Copy.From)
		if err != nil {
			return nil, nil, err
		}
		var size int64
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

func (s storer) duplicate(version content.Version) (content.Version, bool) {
	for _, stored := range s.files.drive.Index.Versions() {
		if version.Same(stored) && !slices.ContainsFunc(s.files.drive.Damaged(), func(damaged content.Version) bool { return damaged.ID == stored.ID }) {
			return stored, true
		}
	}
	return content.Version{}, false
}

func (s storer) unlessDiscarded(versionID string, err error) error {
	if !slices.ContainsFunc(s.files.staging.Versions(), func(staged staging.Version) bool { return staged.ID == versionID }) {
		return nil
	}
	return err
}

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
