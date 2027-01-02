package vault

import (
	"context"
	"fmt"
	"log"
	"path/filepath"
	"slices"
	"time"

	"obsignet/internal/accounts"
	"obsignet/internal/cache"
	"obsignet/internal/compartment"
	"obsignet/internal/content"
	"obsignet/internal/drive"
	"obsignet/internal/files"
	"obsignet/internal/index"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/progress"
	"obsignet/internal/staging"
	"obsignet/internal/storage"
	"obsignet/internal/upload"
)

func (vault *Vault) connect(key keys.MasterKeys) {
	u := vault.newUnlocked()
	vault.unlocked = u
	u.withoutBackend = vault.backendRemoved != nil && vault.backendRemoved()
	if vault.newBackend == nil && !u.withoutBackend {
		return
	}
	var backend storage.Backend = storage.None{}
	connected := "removed"
	if !u.withoutBackend {
		backend, connected = vault.newBackend(key), "connected as "
	}
	u.throttled, _ = backend.(storage.Throttled)
	u.backend = backend
	ctx, cancel := context.WithCancel(context.Background())
	u.disconnect, u.period = cancel, ctx
	u.connection = "connecting"
	go func() {
		defer func() { key = keys.MasterKeys{} }()
		err := backend.Run(ctx, func(account, user string) {
			vault.setConnection(ctx, connected+account)
			vault.setBackendAs(ctx, index.Login{User: user, Login: account})
			vault.openDrive(ctx, backend, key)
			key = keys.MasterKeys{}
		})
		if err != nil && ctx.Err() == nil {
			log.Printf("Storage Backend: %v", err)
			vault.setConnection(ctx, "error: "+err.Error())
		}
	}()
}

func (vault *Vault) setConnection(ctx context.Context, state string) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if ctx.Err() == nil {
		vault.current().connection = state
	}
}

func (vault *Vault) openDrive(ctx context.Context, backend storage.Backend, key keys.MasterKeys) {
	vault.setDrive(ctx, "rebuilding", nil, nil, nil)
	staged, err := vault.newStaging(key, "")
	if err != nil {
		log.Printf("Staging: %v", err)
		vault.setDrive(ctx, "error: Staging: "+err.Error(), nil, nil, nil)
		return
	}
	vault.closeAtLock(ctx, staged.Close)
	var stagedVersions []content.Version
	for _, version := range staged.Versions() {
		stagedVersions = append(stagedVersions, version.Version)
	}
	sharing, _ := backend.(storage.Sharing)
	if vault.cache != nil {
		backend = vault.cache.Backend(backend, key.ContentStoreName())
	}
	open, accountStores, journalAccounts := vault.startAccounts(ctx, key)
	opened, journalHome, err := vault.rebuild(ctx, backend, key, accountStores, journalAccounts, stagedVersions)
	if err != nil {
		log.Printf("Index: %v", err)
		vault.setDrive(ctx, "error: "+err.Error(), nil, nil, nil)
		return
	}
	vault.mu.Lock()
	if ctx.Err() == nil {
		u := vault.current()
		u.sharing, u.opening, u.openErr = sharing, true, nil
	}
	vault.mu.Unlock()
	go vault.check(ctx, opened)
	vault.startMirror(ctx, key, opened, journalHome, open, backend)
	go opened.Journal.Run(ctx)
	vault.startJournalAccounts(ctx, opened.Journal)
	withStaging, uploads := files.New(opened, staged), upload.New()
	withStaging.Source, withStaging.Memory = vault.source, vault.chunkMemory
	if open != nil {
		vault.placeOnAccounts(ctx, open, opened, withStaging)
	}
	vault.setDrive(ctx, "ready", opened, withStaging, uploads)
	go vault.openCompartments(ctx, sharing, key, opened, stagedVersions)
	go vault.tidyDaily(ctx, opened)
	go vault.recordOpenedDaily(ctx, withStaging)
	go withStaging.Run(ctx)
	go uploads.Run(ctx)
}

func (vault *Vault) startAccounts(ctx context.Context, key keys.MasterKeys) (*accounts.Open, content.AccountStores, map[string]storage.NamedStore) {
	if vault.accountsRunner == nil {
		return nil, nil, nil
	}
	open := vault.accountsRunner.Start(ctx, key)
	vault.mu.Lock()
	if ctx.Err() == nil {
		vault.current().accounts = open
	}
	vault.mu.Unlock()
	go open.Run(ctx)
	accountStores := open.Stores(key.ContentStoreName())
	if vault.cache != nil {
		accountStores = content.CachedAccounts(accountStores, key.ContentStoreName(), vault.cache.Store)
	}
	return open, accountStores, open.JournalStores(key.JournalStoreName())
}

func (vault *Vault) rebuild(ctx context.Context, backend storage.Backend, key keys.MasterKeys, accountStores content.AccountStores, journalAccounts map[string]storage.NamedStore, stagedVersions []content.Version) (*drive.Drive, storage.Store, error) {
	vault.mu.Lock()
	without := vault.current().withoutBackend
	vault.mu.Unlock()
	home := drive.JournalHome
	kept, chosen, err := vault.chosenJournal(ctx, backend, key, without)
	if err != nil {
		return nil, nil, err
	}
	switch {
	case chosen != nil:
		home = func(context.Context, storage.Backend, keys.MasterKeys, map[string]storage.NamedStore, bool) (storage.Store, []string, error) {
			return chosen, kept.on(), nil
		}
	case without:
		home = func(ctx context.Context, _ storage.Backend, _ keys.MasterKeys, journalAccounts map[string]storage.NamedStore, _ bool) (storage.Store, []string, error) {
			return drive.JournalOnAccounts(ctx, journalAccounts)
		}
	}
	journalHome, journalOn, err := home(vault.reporting(ctx, ""), backend, key, journalAccounts, journal.HasStaged(vault.journalDir))
	vault.mu.Lock()
	vault.current().journalOn = journalOn
	if kept != nil {
		kept.copies, _ = journalHome.(*storage.Copies)
	}
	vault.current().driveJournal = kept
	vault.mu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	opened, err := drive.OpenWithAccounts(vault.reporting(ctx, ""), backend, accountStores, journalHome, vault.journalDir, key, stagedVersions)
	return opened, journalHome, err
}

func (vault *Vault) startMirror(ctx context.Context, key keys.MasterKeys, opened *drive.Drive, journalHome storage.Store, open *accounts.Open, backend storage.Backend) {
	if vault.newMirror == nil && open == nil {
		return
	}
	toBucket, toArchive := make(chan struct{}, 1), make(chan struct{}, 1)
	opened.Recorded = func() {
		for _, wake := range []chan struct{}{toBucket, toArchive} {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	}
	if vault.newMirror != nil {
		go vault.keepMirror(ctx, vault.newMirror(key), key, opened, journalHome, toBucket)
	}
	if open != nil {
		go vault.keepArchiveMirror(ctx, open, backend, key, opened, journalHome, toArchive)
	}
}

func (vault *Vault) placeOnAccounts(ctx context.Context, open *accounts.Open, opened *drive.Drive, withStaging *files.Files) {
	withStaging.Placement = open
	vault.setRemoved(open, opened.Index.Removed())
	open.SetLimits(opened.Index.Limits())
	open.SetDrained(opened.Index.Drained())
	open.SetArchive(opened.Index.Archive())
	open.SetOrder(opened.Index.Order())
	if vault.google != nil {
		go vault.knowEmails(ctx, open, withStaging)
	}
	go vault.keepRepaired(ctx, "", withStaging, open.Changed)
}

func (vault *Vault) openCompartments(ctx context.Context, sharing storage.Sharing, key keys.MasterKeys, opened *drive.Drive, stagedVersions []content.Version) {
	found, closed := vault.findCompartments(ctx, sharing, key, opened)
	var spaces []*space
	for _, each := range found {
		spaces = append(spaces, vault.openSpace(ctx, each))
	}
	vault.mu.Lock()
	if u := vault.current(); u.period == ctx && ctx.Err() == nil {
		u.compartments, u.closed, u.opening = spaces, closed, false
	}
	vault.mu.Unlock()
	vault.openClosed(ctx)
	if vault.cache != nil {
		keepCached(vault.cache, key, opened, stagedVersions, found)
	}
	if key.Two() {
		go vault.keepResealing(ctx, opened)
	}
}

func (vault *Vault) findCompartments(ctx context.Context, sharing storage.Sharing, key keys.MasterKeys, opened *drive.Drive) ([]*compartment.Compartment, []compartment.Closed) {
	if sharing == nil {
		return nil, nil
	}
	local := vault.local(key)
	local.Homes = opened.Index.Homes()
	found, closed, err := compartment.Find(ctx, sharing, key, local)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("Compartments: %v", err)
			vault.mu.Lock()
			if u := vault.current(); u.period == ctx {
				u.openErr = err
			}
			vault.mu.Unlock()
		}
		return nil, nil
	}
	if err := compartment.Vanished(ctx, sharing, key, vault.local(key), found); err != nil {
		log.Printf("Compartments: %v", err)
	}
	return found, closed
}

func keepCached(cache *cache.Cache, key keys.MasterKeys, opened *drive.Drive, stagedVersions []content.Version, found []*compartment.Compartment) {
	referenced := map[string]bool{}
	keep := func(store cacheIDs, versions []content.Version) {
		for _, version := range versions {
			for _, chunk := range version.Objects() {
				for _, key := range store.keys(chunk) {
					referenced[key] = true
				}
			}
		}
	}
	keep(cacheIDs{key.ContentStoreName(), key.ContentStoreName()}, append(opened.Index.Versions(), stagedVersions...))
	for _, each := range found {
		ids := cacheIDs{each.ContentStore(), each.PiecesName()}
		keep(ids, each.Drive.Index.Versions())
		for _, version := range each.Staging.Versions() {
			keep(ids, []content.Version{version.Version})
		}
	}
	cache.Keep(referenced)
}

func (vault *Vault) closeAtLock(ctx context.Context, close func()) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if ctx.Err() != nil {
		close()
		return
	}
	u := vault.current()
	u.closers = append(u.closers, close)
}

func (vault *Vault) local(key keys.MasterKeys) compartment.Local {
	local := compartment.Local{Dir: vault.compartmentsDir, Staging: func(id string) (*staging.Staging, error) { return vault.newStaging(key, id) }}
	if vault.journalDir != "" {
		local.JournalDir = func(id string) string { return filepath.Join(vault.compartmentsDir, id, "journal") }
	}
	if vault.cache != nil {
		local.Cache = vault.cache.Store
	}
	vault.mu.Lock()
	if open := vault.current().accounts; open != nil {
		local.Accounts, local.NewJournalOn, local.SetHome = open, vault.current().newJournalHome, vault.current().setHome
	}
	vault.mu.Unlock()
	return local
}

func (vault *Vault) openSpace(ctx context.Context, opened *compartment.Compartment) *space {
	vault.closeAtLock(ctx, opened.Staging.Close)
	ctx, stop := context.WithCancel(ctx)
	context.AfterFunc(ctx, opened.Staging.Close)
	opened.Drive.Recorded = vault.wakeMirror
	each := &space{Compartment: opened, files: files.New(opened.Drive, opened.Staging), uploads: upload.New(), stop: stop, place: make(chan struct{}, 1)}
	go opened.Drive.Journal.Run(ctx)
	each.files.Source, each.files.Memory = vault.source, vault.chunkMemory
	vault.mu.Lock()
	if open := vault.current().accounts; opened.OnAccounts() && open != nil {
		each.files.Placement = open
		go vault.keepRepaired(ctx, opened.ID, each.files, open.Changed)
		go vault.keepJournalPlaced(ctx, each, open.Changed)
	}
	vault.mu.Unlock()
	go func() {
		if err := opened.Drive.Check(ctx); err != nil && ctx.Err() == nil {
			log.Printf("Compartment %s: checking stored files: %v", opened.ID, err)
		}
	}()
	go vault.tidyDaily(ctx, opened.Drive)
	go each.files.Run(ctx)
	go each.uploads.Run(ctx)
	go vault.watchShred(ctx, each)
	return each
}

func (vault *Vault) watchShred(ctx context.Context, each *space) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-each.Failed():
		case <-time.After(vault.shredInterval):
		}
		vault.mu.Lock()
		u := vault.current()
		sharing, period := u.sharing, u.period
		vault.mu.Unlock()
		if period == nil {
			return
		}
		gone, err := each.Gone(ctx, sharing)
		if err != nil || !gone {
			continue
		}
		log.Printf("Compartment %q was Shredded in the Storage Backend", each.Name())
		vault.dropSpace(each)
		if err := each.Shred(period, sharing, vault.compartmentsDir); err != nil {
			log.Printf("Compartment %q: %v; the next Unlock retries", each.Name(), err)
		}
		return
	}
}

func (vault *Vault) dropSpace(each *space) {
	vault.mu.Lock()
	u := vault.current()
	u.compartments = slices.DeleteFunc(u.compartments, func(listed *space) bool { return listed == each })
	vault.mu.Unlock()
	each.stop()
	each.Staging.Close()
	if vault.cache != nil {
		var keys []string
		ids := cacheIDs{each.ContentStore(), each.PiecesName()}
		for _, version := range each.Drive.Index.Versions() {
			for _, chunk := range version.Objects() {
				keys = append(keys, ids.keys(chunk)...)
			}
		}
		vault.cache.Forget(keys...)
	}
}

func (vault *Vault) spaceFiles(id string) (*files.Files, bool, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	return vault.current().spaceFiles(id)
}

func (u *unlocked) spaceFiles(id string) (*files.Files, bool, error) {
	if id == "" {
		if u.files == nil {
			return nil, false, ErrNotReady
		}
		return u.files, false, nil
	}
	for _, each := range u.compartments {
		if each.ID == id {
			return each.files, each.Secure(), nil
		}
	}
	return nil, false, ErrNotFound
}

func (vault *Vault) source(id string) (content.Stores, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	return vault.current().source(id)
}

func (u *unlocked) source(id string) (content.Stores, error) {
	if id == "" {
		if u.drive == nil {
			return content.Stores{}, ErrNotReady
		}
		return u.drive.Content, nil
	}
	for _, each := range u.compartments {
		if each.ID == id {
			return each.Drive.Content, nil
		}
	}
	return content.Stores{}, storage.ErrStoreGone
}

func (vault *Vault) tidyDaily(ctx context.Context, opened *drive.Drive) {
	for {
		if err := opened.Tidy(ctx, vault.now()); err != nil && ctx.Err() == nil {
			log.Printf("Tidy: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(tidyInterval):
		}
	}
}

func (vault *Vault) reporting(ctx context.Context, step string) context.Context {
	return progress.With(ctx, func(reported string, done, total int) {
		building := Progress{Step: reported, Done: done, Total: total}
		if step != "" {
			building = Progress{Step: step}
		}
		vault.mu.Lock()
		defer vault.mu.Unlock()
		if ctx.Err() == nil {
			vault.current().building = building
		}
	})
}

func (vault *Vault) check(ctx context.Context, opened *drive.Drive) {
	if err := opened.Check(ctx); err != nil {
		if ctx.Err() == nil {
			log.Printf("Index: checking stored files: %v", err)
		}
		return
	}
	damaged := opened.Damaged()
	for _, version := range damaged {
		log.Printf("Index: Version %s is damaged: a Chunk is missing from the Storage Backend", version.ID)
	}
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if u := vault.current(); len(damaged) > 0 && u.drive == opened {
		u.index = fmt.Sprintf("ready, %d damaged Versions", len(damaged))
	}
}

func (vault *Vault) setDrive(ctx context.Context, state string, opened *drive.Drive, withStaging *files.Files, uploads *upload.Table) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if ctx.Err() == nil {
		u := vault.current()
		u.index, u.drive, u.files, u.uploads = state, opened, withStaging, uploads
		u.building = Progress{}
	}
}
