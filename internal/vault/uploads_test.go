package vault

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/journal"
	"obsignet/internal/seal"
	"obsignet/internal/transport"
)

// browser is one session, as the web app holds it.
type browser struct {
	v      *testVault
	id     string
	secret []byte
	as     string // the email signed in with
	in     string // the Compartment its calls are about; empty for the drive
	secure bool   // secret is a secure transport secret (#310)
}

func (v *testVault) browser(t *testing.T) browser { return v.browserAs(t, owner) }

func (v *testVault) browserAs(t *testing.T, email string) browser {
	eventually(t, "Compartments open", func() bool { // in the background of Unlock (#459)
		v.mu.Lock()
		defer v.mu.Unlock()
		return !v.current().opening
	})
	id, secret := v.openSessionAs(t, email)
	return browser{v, id, secret, email, "", false}
}

// create sends POST /uploads with body sealed, and opens the response.
func (b browser) create(t *testing.T, body map[string]any) (createdBody, error) {
	t.Helper()
	plaintext, _ := json.Marshal(body)
	sealed, err := transport.SealRequest(b.secret, "r-create", "POST", "/uploads", plaintext)
	if err != nil {
		t.Fatal(err)
	}
	created, err := b.v.CreateUpload(Request{Session: b.id, Email: owner, ID: "r-create", Method: "POST", Path: "/uploads", Body: sealed})
	if err != nil {
		return createdBody{}, err
	}
	opened, err := transport.OpenResponse(b.secret, "r-create", "POST", "/uploads", created.Sealed)
	if err != nil {
		t.Fatal(err)
	}
	var answer createdBody
	json.Unmarshal(opened, &answer)
	if answer.Upload != created.Upload {
		t.Fatalf("sealed upload %q, plain %q", answer.Upload, created.Upload)
	}
	return answer, nil
}

// part sends one Upload Part, sealed by this session.
func (b browser) part(uploadID string, offset int64, plaintext string) (int64, error) {
	sealed, err := transport.SealUploadPart(b.secret, uploadID, offset, []byte(plaintext))
	if err != nil {
		panic(err)
	}
	return b.v.UploadPart(Request{Session: b.id, Email: owner, ID: "r-part", Method: "PATCH", Path: "/uploads/" + uploadID}, uploadID, offset, bytes.NewReader(sealed), int64(len(sealed)))
}

// waitStored waits until the Index holds count Versions of entry.
func (v *testVault) waitStored(t *testing.T, entry journal.EntryID, count int) []content.Version {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if stored, _ := v.current().drive.Index.Entry(entry); len(stored.Versions) == count {
			var versions []content.Version
			for _, version := range stored.Versions {
				versions = append(versions, version.Version)
			}
			return versions
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s never had %d Versions", entry, count)
	return nil
}

func (v *testVault) read(t *testing.T, version content.Version) string {
	t.Helper()
	plaintext, err := content.ReadFrom(content.FromStore(t.Context(), v.current().drive.Content), v.master, version, 0, version.Size)
	if err != nil {
		t.Fatal(err)
	}
	return string(plaintext)
}

func TestAnUploadResumesInANewSessionAndIsStored(t *testing.T) {
	v, _ := unlockWithDrive(t)
	first := v.browser(t)
	created, err := first.create(t, map[string]any{"name": "a.txt", "size": 11})
	if err != nil || created.Upload == "" || created.Entry == "" {
		t.Fatalf("create = %+v, %v", created, err)
	}
	if offset, err := first.part(created.Upload, 0, "hello"); err != nil || offset != 5 {
		t.Fatalf("first Part: %d, %v", offset, err)
	}

	second := v.browser(t) // a reload: a new session
	offset, err := v.UploadOffset(Request{Session: second.id, Email: owner, Owner: true}, created.Upload)
	if err != nil || offset != 5 {
		t.Fatalf("offset in a new session: %d, %v", offset, err)
	}
	if _, err := second.part(created.Upload, 5, " worl"); err != nil {
		t.Fatal(err)
	}
	if _, err := second.part(created.Upload, 10, "d"); err != nil {
		t.Fatal(err)
	}
	if got := v.read(t, v.waitStored(t, created.Entry, 1)[0]); got != "hello world" {
		t.Errorf("Stored %q", got)
	}
}

func TestAPartThatBreaksOffKeepsTheSegmentsThatOpened(t *testing.T) {
	v, _ := unlockWithDrive(t)
	b := v.browser(t)
	plaintext := bytes.Repeat([]byte("x"), 3*seal.SegmentSize)
	created, _ := b.create(t, map[string]any{"name": "a.bin", "size": len(plaintext)})

	sealed, _ := transport.SealUploadPart(b.secret, created.Upload, 0, plaintext)
	cut := seal.HeaderSize + 2*(seal.SegmentSize+seal.SegmentOverhead) - 1
	offset, err := v.UploadPart(Request{Session: b.id, Email: owner}, created.Upload, 0, bytes.NewReader(sealed[:cut]), int64(len(sealed)))
	if !errors.Is(err, ErrBadRequest) || offset != seal.SegmentSize {
		t.Fatalf("broken off in the second segment: %d, %v", offset, err)
	}
	if offset, err := b.part(created.Upload, seal.SegmentSize, string(plaintext[seal.SegmentSize:])); err != nil || offset != int64(len(plaintext)) {
		t.Errorf("resumed: %d, %v", offset, err)
	}
}

func TestAPartThatDoesNotOpenReachesNothing(t *testing.T) {
	v, _ := unlockWithDrive(t)
	b := v.browser(t)
	created, _ := b.create(t, map[string]any{"name": "a.txt", "size": 5})

	sealed, _ := transport.SealUploadPart(b.secret, created.Upload, 0, []byte("hello"))
	sealed[len(sealed)-1] ^= 1
	_, err := v.UploadPart(Request{Session: b.id, Email: owner}, created.Upload, 0, bytes.NewReader(sealed), int64(len(sealed)))
	if !errors.Is(err, ErrBadRequest) {
		t.Errorf("altered Part: %v", err)
	}
	moved, _ := transport.SealUploadPart(b.secret, created.Upload, 1, []byte("hello"))
	if _, err := v.UploadPart(Request{Session: b.id, Email: owner}, created.Upload, 0, bytes.NewReader(moved), int64(len(moved))); !errors.Is(err, ErrBadRequest) {
		t.Errorf("Part sent at another offset than sealed for: %v", err)
	}
	if _, err := b.part(created.Upload, 1, "ello"); !errors.Is(err, ErrOffset) {
		t.Errorf("Part past the upload's offset: %v", err)
	}
	if offset, _ := v.UploadOffset(Request{Session: b.id, Email: owner, Owner: true}, created.Upload); offset != 0 {
		t.Errorf("offset after refused Parts: %d", offset)
	}
}

func TestNameClashesFollowTheOwnersChoice(t *testing.T) {
	v, _ := unlockWithDrive(t)
	b := v.browser(t)
	original, _ := b.create(t, map[string]any{"name": "a.txt", "size": 0})

	if _, err := b.create(t, map[string]any{"name": "a.txt", "size": 1}); !errors.Is(err, ErrConflict) {
		t.Errorf("no choice: %v", err)
	}
	if skipped, err := b.create(t, map[string]any{"name": "a.txt", "size": 1, "on_clash": "skip"}); err != nil || !skipped.Skipped || skipped.Upload != "" || skipped.Entry != original.Entry {
		t.Errorf("skip: %+v, %v", skipped, err)
	}
	if replaced, err := b.create(t, map[string]any{"name": "a.txt", "size": 0, "on_clash": "replace"}); err != nil || replaced.Entry != original.Entry {
		t.Errorf("replace: %+v, %v", replaced, err)
	}
	both, err := b.create(t, map[string]any{"name": "a.txt", "size": 0, "on_clash": "keep_both"})
	if err != nil || both.Entry == original.Entry {
		t.Fatalf("keep both: %+v, %v", both, err)
	}
	if entry, ok := v.current().files.Child("", "a (2).txt"); !ok || entry.ID != both.Entry {
		t.Errorf("keep both named it %+v", entry)
	}
	v.waitStored(t, original.Entry, 2)
}

func TestCreateRefusesOverTheStagingCap(t *testing.T) {
	v, _ := unlockWithDrive(t)
	b := v.browser(t)
	if _, err := b.create(t, map[string]any{"name": "huge", "size": 2 << 30}); !errors.Is(err, ErrFull) {
		t.Errorf("over the cap: %v", err)
	}
}

func TestCreateRefusesABodyForAnotherRequest(t *testing.T) {
	v, _ := unlockWithDrive(t)
	b := v.browser(t)
	sealed, _ := transport.SealRequest(b.secret, "r1", "POST", "/uploads", []byte(`{"name":"a","size":1}`))
	_, err := v.CreateUpload(Request{Session: b.id, Email: owner, ID: "r2", Method: "POST", Path: "/uploads", Body: sealed})
	if !errors.Is(err, ErrBadRequest) {
		t.Errorf("body sealed for another request: %v", err)
	}
	if bytes.Contains(sealed, []byte(`"name"`)) {
		t.Error("body not sealed")
	}
}
