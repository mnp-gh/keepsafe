package vault

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"obsignet/internal/transport"
	"obsignet/internal/upload"
)

// Locking while downloads and uploads are in flight lets each one finish or
// fail with ErrLocked: no other error, and nothing -race can see (#219).
func TestLockWhileDownloadsAndUploadsAreInFlight(t *testing.T) {
	v, _ := unlockWithDrive(t)
	text := strings.Repeat("in flight ", 30000) // several sealed segments
	version := v.storeFile(t, "f", text)
	b := v.browser(t)

	var (
		mu         sync.Mutex
		unexpected = map[string]int{}
		succeeded  int
	)
	note := func(err error) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case err == nil:
			succeeded++
		case !errors.Is(err, ErrLocked):
			unexpected[err.Error()]++
		}
	}

	stop := make(chan struct{})
	var running sync.WaitGroup
	for i := range 8 {
		running.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				start := int64(i * 1000)
				_, err := v.Download(t.Context(), DownloadRequest{
					Session: b.id, Email: owner, Entry: "f", Version: version.ID,
					Path: "/entries/f/versions/" + version.ID, Range: Range{Start: start, End: start + 70000},
				})
				note(err)
			}
		})
	}
	for i := range 4 {
		running.Go(func() {
			for n := 0; ; n++ {
				select {
				case <-stop:
					return
				default:
				}
				note(uploadOnce(b, fmt.Sprintf("u%d-%d", i, n), "uploaded while Locking"))
			}
		})
	}

	time.Sleep(100 * time.Millisecond)
	v.Lock()
	time.Sleep(50 * time.Millisecond) // a few calls more, all after Lock
	close(stop)
	running.Wait()

	if succeeded == 0 {
		t.Error("nothing succeeded before Lock")
	}
	for err, count := range unexpected {
		t.Errorf("%d calls failed with %q, want ErrLocked", count, err)
	}
}

// uploadOnce creates an upload and sends its one Part, returning the first error.
func uploadOnce(b browser, name, text string) error {
	body, _ := json.Marshal(map[string]any{"parent": "", "name": name, "size": len(text)})
	sealed, err := transport.SealRequest(b.secret, "r-"+name, "POST", "/uploads", body)
	if err != nil {
		return err
	}
	created, err := b.v.CreateUpload(Request{Session: b.id, Email: owner, Owner: true, ID: "r-" + name, Method: "POST", Path: "/uploads", Body: sealed})
	if err != nil {
		return err
	}
	part, err := transport.SealUploadPart(b.secret, created.Upload, 0, []byte(text))
	if err != nil {
		return err
	}
	_, err = b.v.UploadPart(Request{Session: b.id, Email: owner, Owner: true, ID: "r-part", Method: "PATCH", Path: "/uploads/" + created.Upload}, created.Upload, 0, bytes.NewReader(part), int64(len(part)))
	return err
}

// An upload that a Lock deleted while a call was under way is ErrLocked;
// one missing while the drive is still Unlocked stays not found.
func TestAnUploadGoneAtLockIsLocked(t *testing.T) {
	v, _ := unlockWithDrive(t)
	v.mu.Lock()
	table := v.current().uploads
	v.mu.Unlock()
	err := upload.ErrNotFound
	if v.lockedIfGone(table, &err); !errors.Is(err, upload.ErrNotFound) {
		t.Errorf("while Unlocked: %v", err)
	}
	v.Lock()
	err = upload.ErrNotFound
	if v.lockedIfGone(table, &err); !errors.Is(err, ErrLocked) {
		t.Errorf("after Lock: %v, want ErrLocked", err)
	}
}
