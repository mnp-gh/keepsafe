// Package upload keeps the uploads in progress for one Unlocked period
// (#40): where each one's plaintext goes and how far it has got. Parts are
// written in order, and an upload is committed once it has all its bytes.
// An upload that gets no Part for Idle is deleted, and so is every upload
// when the Unlocked period ends.
package upload

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// Idle is how long an upload may go without a Part before it is deleted.
const Idle = 24 * time.Hour

var (
	// ErrNotFound means the upload is unknown, finished or deleted.
	ErrNotFound = errors.New("upload: no such upload")
	// ErrOffset means a Part does not start where the upload has got to.
	ErrOffset = errors.New("upload: Part not at the upload's offset")
	// ErrTooLong means a Part goes past the upload's size.
	ErrTooLong = errors.New("upload: Part goes past the upload's size")
	// ErrBadPart means a Part broke off or failed to open partway. What
	// opened before that is kept.
	ErrBadPart = errors.New("upload: Part broke off or did not open")
)

// Destination is where an upload's plaintext goes, such as a
// staging.Upload.
type Destination interface {
	io.Writer
	Commit() error
	Abort()
}

// Table is the uploads in progress.
type Table struct {
	now func() time.Time

	mu      sync.Mutex
	uploads map[string]*upload
}

type upload struct {
	owner       string     // the identity that started it; only it continues it (#207)
	mu          sync.Mutex // one Part at a time
	destination Destination
	size        int64
	offset      int64
	lastPart    time.Time
	gone        bool // committed or deleted
}

func New() *Table {
	return &Table{now: time.Now, uploads: map[string]*upload{}}
}

// Add starts an upload of size bytes into destination for owner, an
// identity, and returns its ID.
func (table *Table) Add(destination Destination, size int64, owner string) string {
	table.mu.Lock()
	defer table.mu.Unlock()
	id := rand.Text()
	table.uploads[id] = &upload{owner: owner, destination: destination, size: size, lastPart: table.now()}
	return id
}

// Offset is how many bytes of the upload have been written.
func (table *Table) Offset(id, owner string) (int64, error) {
	upload, err := table.find(id, owner)
	if err != nil {
		return 0, err
	}
	upload.mu.Lock()
	defer upload.mu.Unlock()
	if upload.gone {
		return 0, ErrNotFound
	}
	return upload.offset, nil
}

// Delete aborts owner's upload id at once, freeing its Staging space, when
// the browser cancels it (#325). A Part being written finishes first.
func (table *Table) Delete(id, owner string) error {
	upload, err := table.find(id, owner)
	if err != nil {
		return err
	}
	upload.mu.Lock()
	defer upload.mu.Unlock()
	if upload.gone {
		return ErrNotFound
	}
	table.delete(id, upload)
	return nil
}

// Write writes a Part's size bytes of plaintext at offset, which must be
// where the upload has got to, as part yields them, and commits the upload
// once it has all its bytes. It returns the new offset. A failed write or
// commit deletes the upload; a Part that fails to read keeps what it yielded.
func (table *Table) Write(id, owner string, offset int64, part io.Reader, size int64) (int64, error) {
	upload, err := table.find(id, owner)
	if err != nil {
		return 0, err
	}
	upload.mu.Lock()
	defer upload.mu.Unlock()
	switch {
	case upload.gone:
		return 0, ErrNotFound
	case offset != upload.offset:
		return upload.offset, ErrOffset
	case size > upload.size-offset:
		return upload.offset, ErrTooLong
	}
	buffer := make([]byte, 64<<10)
	defer clear(buffer)
	for {
		n, readErr := part.Read(buffer)
		if n > 0 {
			if _, err := upload.destination.Write(buffer[:n]); err != nil {
				table.delete(id, upload)
				return 0, err
			}
			upload.offset += int64(n)
			upload.lastPart = table.now()
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return upload.offset, fmt.Errorf("%w: %w", ErrBadPart, readErr)
		}
	}
	if upload.offset == upload.size {
		err := upload.destination.Commit()
		table.forget(id)
		upload.gone = true
		return upload.offset, err
	}
	return upload.offset, nil
}

// Run deletes idle uploads once an hour until ctx ends, then deletes every
// upload left.
func (table *Table) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			table.deleteIf(func(*upload) bool { return true })
			return
		case <-ticker.C:
			table.deleteIdle()
		}
	}
}

// deleteIdle deletes the uploads that have had no Part for Idle.
func (table *Table) deleteIdle() {
	now := table.now()
	table.deleteIf(func(upload *upload) bool { return now.Sub(upload.lastPart) >= Idle })
}

func (table *Table) deleteIf(due func(*upload) bool) {
	table.mu.Lock()
	uploads := make(map[string]*upload, len(table.uploads))
	for id, upload := range table.uploads {
		uploads[id] = upload
	}
	table.mu.Unlock()
	for id, upload := range uploads {
		upload.mu.Lock()
		if !upload.gone && due(upload) {
			table.delete(id, upload)
		}
		upload.mu.Unlock()
	}
}

// delete aborts an upload. Callers hold upload.mu.
func (table *Table) delete(id string, upload *upload) {
	upload.destination.Abort()
	upload.gone = true
	table.forget(id)
}

func (table *Table) forget(id string) {
	table.mu.Lock()
	defer table.mu.Unlock()
	delete(table.uploads, id)
}

// find returns owner's upload id; another identity's is as unknown.
func (table *Table) find(id, owner string) (*upload, error) {
	table.mu.Lock()
	defer table.mu.Unlock()
	if upload := table.uploads[id]; upload != nil && upload.owner == owner {
		return upload, nil
	}
	return nil, ErrNotFound
}
