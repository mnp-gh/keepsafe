// Package staging keeps saved Versions on the Gateway's disk until they are
// Stored. Content is sealed under each Version's own Data Key as it arrives,
// straight into the Chunks it will be uploaded as, so plaintext never reaches
// the disk and Storing uploads the Chunks as they are. The Staging Manifest,
// which says what each Staged Version is, is sealed under the staging key.
//
// On disk, under the staging directory:
//
//	manifest                 the sealed Staging Manifest
//	<version ID>/<number>    each sealed Chunk
//	<version ID>/thumbnail   its sealed thumbnail, if it has one
package staging

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"keepsafe/internal/atomicfile"
	"keepsafe/internal/content"
	"keepsafe/internal/journal"
	"keepsafe/internal/keys"
	"keepsafe/internal/placement"
	"keepsafe/internal/seal"
)

var (
	// ErrFull means Staging would go over its cap; the Gateway is catching up.
	ErrFull = errors.New("staging: full; the Gateway is catching up")
	// ErrClosed means the Unlocked period that opened Staging is over.
	ErrClosed = errors.New("staging: closed")
	// ErrNotFound means no file is only Staged under that Entry ID.
	ErrNotFound = errors.New("staging: no such Staged file")
)

const manifestName = "manifest"

var manifestContext = seal.Context("staging-manifest")

// Version is one Staged Version and what Storing records it as.
type Version struct {
	content.Version                 // its Chunks get a Ref as they are uploaded
	Entry           journal.EntryID `json:"entry"`
	New             bool            `json:"new,omitempty"`      // Storing it creates the Entry
	Parent          journal.EntryID `json:"parent,omitempty"`   // New only
	Name            string          `json:"name,omitempty"`     // New only
	Starting        string          `json:"starting,omitempty"` // the Version the save started from
	Staged          time.Time       `json:"staged"`             // when it was committed
	By              string          `json:"by,omitempty"`       // the Guest saving it; empty for the Owner
	Copy            *Copy           `json:"copy,omitempty"`     // set if it is a copy of Stored content
	// Plan and ThumbnailPlan say where its objects go among the Storage
	// Accounts, chosen once before the first is uploaded so all of them
	// land on the same accounts, even across a restart (#359).
	Plan          *placement.Plan `json:"plan,omitempty"`
	ThumbnailPlan *placement.Plan `json:"thumbnail_plan,omitempty"`
}

// Copy says where a Staged copy's objects are Stored now, in another space:
// nothing of it is on disk, and Storing copies the sealed objects as they
// are.
type Copy struct {
	From      string   `json:"from"`                // the Compartment it comes from; empty for the drive
	Chunks    []string `json:"chunks"`              // the source refs, in order
	Thumbnail string   `json:"thumbnail,omitempty"` // the source ref of its thumbnail
	// Sources and ThumbnailSource are the source objects whole, so a copy
	// of a Chunk on Storage Accounts finds its pieces (#356). Copies made
	// before them have only the refs above.
	Sources         []content.Chunk `json:"sources,omitempty"`
	ThumbnailSource *content.Chunk  `json:"thumbnail_source,omitempty"`
}

// Source is where a copy's object number is copied from, or its
// thumbnail's for -1.
func (copied *Copy) Source(number int) content.Chunk {
	switch {
	case number < 0 && copied.ThumbnailSource != nil:
		return *copied.ThumbnailSource
	case number < 0:
		return content.Chunk{Ref: copied.Thumbnail}
	case number < len(copied.Sources):
		return copied.Sources[number]
	}
	return content.Chunk{Ref: copied.Chunks[number]}
}

func (version Version) sealedSize() int64 {
	if version.Copy != nil {
		return 0 // nothing on disk
	}
	var size int64
	for _, chunk := range version.Objects() {
		size += chunk.Size
	}
	return size
}

// Staging is the staging directory for one Unlocked period.
type Staging struct {
	dir   string
	cap   int64
	ready chan struct{}

	mu       sync.Mutex
	key      seal.Keys // the staging keys; zero once closed
	versions []Version // the Staging Manifest, oldest first
	reserved int64     // sealed bytes of every Staged Version and every upload in progress
}

// Open reads the Staging Manifest in dir, creating dir if needed, and
// deletes uploads that were never committed. Staging holds at most cap
// sealed bytes.
func Open(dir string, cap int64, key keys.MasterKeys) (*Staging, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	staging := &Staging{dir: dir, cap: cap, ready: make(chan struct{}, 1), key: key.StagingKeys()}
	sealed, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err == nil {
		var plaintext []byte
		if plaintext, err = seal.OpenBytes(staging.key, manifestContext, sealed); err == nil {
			err = json.Unmarshal(plaintext, &staging.versions)
		}
	} else if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return nil, err
	}

	staged := map[string]bool{manifestName: true}
	for _, version := range staging.versions {
		staged[version.ID] = true
		staging.reserved += version.sealedSize()
	}
	found, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, file := range found {
		if !staged[file.Name()] { // an upload the last Unlocked period never committed
			if err := os.RemoveAll(filepath.Join(dir, file.Name())); err != nil {
				return nil, err
			}
		}
	}
	if staging.key.Outdated(sealed) {
		if err := staging.edit(func(versions []Version) ([]Version, error) { return versions, nil }); err != nil {
			return nil, err // sealed again in the drive's newer format (#266)
		}
	}
	if len(staging.versions) > 0 {
		staging.ready <- struct{}{}
	}
	return staging, nil
}

// Close wipes the staging key. What is Staged stays on disk for the next
// Unlock; uploads in progress can no longer be committed.
func (staging *Staging) Close() {
	staging.mu.Lock()
	defer staging.mu.Unlock()
	staging.key.Clear()
	staging.key = seal.Keys{}
}

// Usage is how full Staging is (#342).
type Usage struct {
	Versions int   // Staged, not Stored yet
	Bytes    int64 // sealed bytes held: the Staged Versions and uploads in progress
	Cap      int64
}

// Usage says how full Staging is.
func (staging *Staging) Usage() Usage {
	staging.mu.Lock()
	defer staging.mu.Unlock()
	return Usage{Versions: len(staging.versions), Bytes: staging.reserved, Cap: staging.cap}
}

// Ready receives when a Version has been Staged.
func (staging *Staging) Ready() <-chan struct{} { return staging.ready }

// Versions is the Staging Manifest, oldest first.
func (staging *Staging) Versions() []Version {
	staging.mu.Lock()
	defer staging.mu.Unlock()
	versions := slices.Clone(staging.versions)
	for i := range versions {
		versions[i].Chunks = slices.Clone(versions[i].Chunks)
	}
	return versions
}

// Chunk opens a Staged Chunk's sealed bytes.
func (staging *Staging) Chunk(versionID string, number int) (*os.File, error) {
	return os.Open(staging.chunkPath(versionID, number))
}

func (staging *Staging) chunkPath(versionID string, number int) string {
	return filepath.Join(staging.dir, versionID, strconv.Itoa(number))
}

// Thumbnail opens a Staged Version's sealed thumbnail.
func (staging *Staging) Thumbnail(versionID string) (*os.File, error) {
	return os.Open(filepath.Join(staging.dir, versionID, "thumbnail"))
}

// UploadedThumbnail records where a thumbnail was uploaded.
func (staging *Staging) UploadedThumbnail(versionID string, stored content.Chunk) error {
	return staging.edit(func(versions []Version) ([]Version, error) {
		at := slices.IndexFunc(versions, func(version Version) bool { return version.ID == versionID })
		if at < 0 {
			return nil, ErrNotFound
		}
		thumbnail := storedAs(*versions[at].Thumbnail, stored)
		versions[at].Thumbnail = &thumbnail
		return versions, nil
	})
}

// SetPlan records where a Version's objects go, or clears it with nil
// plans so the next attempt chooses again.
func (staging *Staging) SetPlan(versionID string, chunks, thumbnail *placement.Plan) error {
	return staging.edit(func(versions []Version) ([]Version, error) {
		at := slices.IndexFunc(versions, func(version Version) bool { return version.ID == versionID })
		if at < 0 {
			return nil, ErrNotFound
		}
		versions[at].Plan, versions[at].ThumbnailPlan = chunks, thumbnail
		return versions, nil
	})
}

// TempDir is where Storing may keep short-lived files, such as parity
// pieces on their way to the Storage Accounts.
func (staging *Staging) TempDir() string { return staging.dir }

// Uploaded records where a Chunk was uploaded, and its SHA-256, so a
// restart does not upload it again.
func (staging *Staging) Uploaded(versionID string, number int, stored content.Chunk) error {
	return staging.edit(func(versions []Version) ([]Version, error) {
		at := slices.IndexFunc(versions, func(version Version) bool { return version.ID == versionID })
		if at < 0 {
			return nil, ErrNotFound
		}
		versions[at].Chunks = slices.Clone(versions[at].Chunks)
		versions[at].Chunks[number] = storedAs(versions[at].Chunks[number], stored)
		return versions, nil
	})
}

// storedAs is chunk with where stored says it went.
func storedAs(chunk, stored content.Chunk) content.Chunk {
	chunk.Ref, chunk.Scheme, chunk.Places, chunk.SHA256 = stored.Ref, stored.Scheme, stored.Places, stored.SHA256
	return chunk
}

// Rename renames a file that is only Staged.
func (staging *Staging) Rename(entry journal.EntryID, name string) error {
	return staging.editNew(entry, func(version *Version) { version.Name = name })
}

// Move moves a file that is only Staged into parent, renaming it to name
// unless name is empty.
func (staging *Staging) Move(entry journal.EntryID, parent journal.EntryID, name string) error {
	return staging.editNew(entry, func(version *Version) {
		version.Parent = parent
		if name != "" {
			version.Name = name
		}
	})
}

func (staging *Staging) editNew(entry journal.EntryID, change func(*Version)) error {
	return staging.edit(func(versions []Version) ([]Version, error) {
		at := slices.IndexFunc(versions, func(version Version) bool { return version.Entry == entry && version.New })
		if at < 0 {
			return nil, ErrNotFound
		}
		change(&versions[at])
		return versions, nil
	})
}

// Discard removes every Staged Version of entry, with its content, and
// returns them.
func (staging *Staging) Discard(entry journal.EntryID) ([]Version, error) {
	var discarded []Version
	err := staging.edit(func(versions []Version) ([]Version, error) {
		return slices.DeleteFunc(versions, func(version Version) bool {
			if version.Entry == entry {
				discarded = append(discarded, version)
			}
			return version.Entry == entry
		}), nil
	})
	if err != nil {
		return nil, err
	}
	return discarded, staging.deleteContent(discarded...)
}

// Remove removes a Staged Version once it is Stored, with its content.
func (staging *Staging) Remove(versionID string) error {
	var removed []Version
	err := staging.edit(func(versions []Version) ([]Version, error) {
		return slices.DeleteFunc(versions, func(version Version) bool {
			if version.ID == versionID {
				removed = append(removed, version)
			}
			return version.ID == versionID
		}), nil
	})
	if err != nil {
		return err
	}
	return staging.deleteContent(removed...)
}

// deleteContent deletes the Versions' content and releases their space.
func (staging *Staging) deleteContent(versions ...Version) error {
	var failed []error
	for _, version := range versions {
		staging.release(version.sealedSize())
		failed = append(failed, os.RemoveAll(filepath.Join(staging.dir, version.ID)))
	}
	return errors.Join(failed...)
}

func (staging *Staging) release(size int64) {
	staging.mu.Lock()
	defer staging.mu.Unlock()
	staging.reserved -= size
}

// edit changes a copy of the Staging Manifest and saves it; only once it is
// saved does it replace the one in memory.
func (staging *Staging) edit(change func([]Version) ([]Version, error)) error {
	staging.mu.Lock()
	defer staging.mu.Unlock()
	if staging.key.V1 == nil {
		return ErrClosed
	}
	versions, err := change(slices.Clone(staging.versions))
	if err != nil {
		return err
	}
	plaintext, err := json.Marshal(versions)
	if err != nil {
		return err
	}
	sealed, err := seal.Seal(staging.key, keys.Epoch, manifestContext, plaintext)
	if err != nil {
		return err
	}
	if err := atomicfile.Write(filepath.Join(staging.dir, manifestName), sealed); err != nil {
		return err
	}
	staging.versions = versions
	return nil
}

// Begin starts Staging a Version of size bytes, with thumbnail unless it is
// empty. Its content is sealed as it is written; Commit adds it to the
// Staging Manifest. version says what it is; its content fields other than
// Protected are filled in here. Begin refuses with ErrFull if the Version
// would take Staging over its cap, counting uploads in progress.
func (staging *Staging) Begin(masterKey keys.MasterKeys, version Version, size int64, thumbnail []byte) (*Upload, error) {
	if len(thumbnail) > content.MaxThumbnail {
		return nil, content.ErrThumbnailTooLarge
	}
	upload := &Upload{staging: staging, protected: version.Protected}
	writer, err := content.NewWriter(masterKey, size, upload.create)
	if err != nil {
		return nil, err
	}
	version.Version = writer.Version()
	version.Protected = upload.protected
	upload.version, upload.writer = version, writer

	staging.mu.Lock()
	switch {
	case staging.key.V1 == nil:
		err = ErrClosed
	case staging.reserved+version.sealedSize() > staging.cap:
		err = ErrFull
	default:
		err = os.Mkdir(filepath.Join(staging.dir, version.ID), 0o700)
	}
	if err == nil {
		staging.reserved += version.sealedSize()
	}
	staging.mu.Unlock()
	if err != nil {
		writer.Close() // wipes the Data Key
		return nil, err
	}
	if len(thumbnail) > 0 {
		file, err := upload.createFile("thumbnail")
		if err == nil {
			err = writer.SealThumbnail(thumbnail, file)
		}
		if err != nil {
			upload.Abort()
			return nil, err
		}
		staging.mu.Lock()
		staging.reserved += writer.Version().Thumbnail.Size
		staging.mu.Unlock()
		upload.version.Version = writer.Version()
		upload.version.Protected = upload.protected
	}
	return upload, nil
}

// Upload is a Version being Staged.
type Upload struct {
	staging   *Staging
	version   Version
	writer    *content.Writer
	protected bool
}

// Entry is the Entry the Version is of.
func (upload *Upload) Entry() journal.EntryID { return upload.version.Entry }

// Write seals plaintext into the Version's Chunks on disk.
func (upload *Upload) Write(plaintext []byte) (int, error) { return upload.writer.Write(plaintext) }

// Commit finishes the Version and adds it to the Staging Manifest. From then
// on it survives a restart, and it is Stored in the background. If Commit
// fails, the upload is discarded.
func (upload *Upload) Commit() error {
	err := upload.writer.Close()
	if err == nil {
		upload.version.Version = upload.writer.Version() // now with its hash
		upload.version.Protected = upload.protected
		upload.version.Staged = time.Now()
		err = upload.staging.edit(func(versions []Version) ([]Version, error) {
			return append(versions, upload.version), nil
		})
	}
	if err != nil {
		_ = upload.staging.deleteContent(upload.version) // if this fails, the next Open removes it
		return err
	}
	select {
	case upload.staging.ready <- struct{}{}:
	default: // already signalled
	}
	return nil
}

// AddCopy Stages a copy, which Storing then copies from where its objects
// are Stored; it takes no space on disk.
func (staging *Staging) AddCopy(version Version) error {
	version.Staged = time.Now()
	err := staging.edit(func(versions []Version) ([]Version, error) { return append(versions, version), nil })
	if err == nil {
		select {
		case staging.ready <- struct{}{}:
		default:
		}
	}
	return err
}

// Abort discards the upload.
func (upload *Upload) Abort() {
	upload.writer.Close()
	_ = upload.staging.deleteContent(upload.version) // if this fails, the next Open removes it
}

// create opens the file a Chunk is sealed into.
func (upload *Upload) create(number int) (io.WriteCloser, error) {
	return upload.createFile(strconv.Itoa(number))
}

func (upload *Upload) createFile(name string) (io.WriteCloser, error) {
	file, err := os.OpenFile(filepath.Join(upload.staging.dir, upload.version.ID, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	return syncedFile{file}, nil
}

// syncedFile reaches the disk before it closes, so a committed Version
// survives a crash.
type syncedFile struct{ *os.File }

func (file syncedFile) Close() error {
	err := file.Sync()
	if closeErr := file.File.Close(); err == nil {
		err = closeErr
	}
	return err
}
