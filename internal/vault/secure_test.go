package vault

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/journal"
	"obsignet/internal/keys"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
	"obsignet/internal/transport"
)

// uploadInto uploads text as a new file in Compartment id's root.
func (b browser) uploadInto(t *testing.T, id, fileName, text string) (journal.EntryID, error) {
	t.Helper()
	plaintext, _ := json.Marshal(map[string]any{"parent": "", "name": fileName, "size": len(text)})
	sealed, _ := transport.SealRequest(b.secret, "r-create", "POST", "/uploads", plaintext)
	request := Request{Session: b.id, Email: b.as, Owner: true, Compartment: id, Secure: b.secure, ID: "r-create", Method: "POST", Path: "/uploads", Body: sealed}
	created, err := b.v.CreateUpload(request)
	if err != nil {
		return "", err
	}
	opened, _ := transport.OpenResponse(b.secret, "r-create", "POST", "/uploads", created.Sealed)
	var answer createdBody
	json.Unmarshal(opened, &answer)
	part, _ := transport.SealUploadPart(b.secret, created.Upload, 0, []byte(text))
	request = Request{Session: b.id, Email: b.as, Owner: true, Compartment: id, Secure: b.secure, ID: "r-part", Method: "PATCH", Path: "/uploads/" + created.Upload}
	if _, err := b.v.UploadPart(request, created.Upload, 0, bytes.NewReader(part), int64(len(part))); err != nil {
		return "", err
	}
	return answer.Entry, nil
}

func (b browser) compartments(t *testing.T) []compartmentItem {
	t.Helper()
	var listed struct{ Compartments []compartmentItem }
	if err := b.call(t, "POST", "/compartments/list", nil, func(r Request) ([]byte, error) { return b.v.ListCompartments(r) }, &listed); err != nil {
		t.Fatal(err)
	}
	return listed.Compartments
}

func (b browser) makeCompartment(t *testing.T, name string, secure bool) (string, error) {
	var created struct{ ID string }
	err := b.call(t, "POST", "/compartments", map[string]any{"name": name, "secure": secure}, func(r Request) ([]byte, error) {
		return b.v.CreateCompartment(t.Context(), r)
	}, &created)
	return created.ID, err
}

// waitIn waits until space's Index holds a Version of entry, and reads it
// under key.
func waitIn(t *testing.T, space *space, key keys.MasterKeys, entry journal.EntryID) (content.Version, string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if stored, _ := space.Drive.Index.Entry(entry); len(stored.Versions) == 1 {
			version := stored.Versions[0].Version
			plaintext, err := content.ReadFrom(content.FromStore(t.Context(), space.Drive.Content), key, version, 0, version.Size)
			if err != nil {
				t.Fatal(err)
			}
			return version, string(plaintext)
		}
	}
	t.Fatalf("%s was never Stored", entry)
	return content.Version{}, ""
}

// waitOpen waits until the Compartments have opened after Unlock (#459).
func (v *testVault) waitOpen(t *testing.T) {
	t.Helper()
	eventually(t, "Compartments open", func() bool {
		v.mu.Lock()
		defer v.mu.Unlock()
		return v.current().files != nil && !v.current().opening
	})
}

func (v *testVault) space(id string) *space {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, each := range v.current().compartments {
		if each.ID == id {
			return each
		}
	}
	return nil
}

func TestSecureCompartments(t *testing.T) {
	v := newVault(t)
	backend := reopenedBackend{&storagetest.Backend{}, make(chan struct{}, 2)}
	v.newBackend = func(keys.MasterKeys) storage.Backend { return backend }
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
		t.Fatal(err)
	}
	<-backend.opened
	for deadline := time.Now().Add(5 * time.Second); v.Status().Index == "rebuilding" || v.Status().Index == "not loaded"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the drive never opened")
		}
	}
	v.writeKeyCheckC = func([]byte) error { return nil }
	b := v.browser(t)
	if _, err := b.makeCompartment(t, "Diaries", true); !errors.Is(err, ErrNoKeyC) {
		t.Fatalf("secure before Master Key C = %v", err)
	}
	phrase, err := b.newKeyC(t)
	if err != nil {
		t.Fatal(err)
	}
	keyC, _ := keys.ParseRecoveryPhraseC([]byte(phrase))
	words := keyC.Words()
	if err := b.confirmKeyC(t, map[int]string{1: words[0], 2: words[1], 3: words[2]}); err != nil {
		t.Fatal(err)
	}
	withC := v.master.WithC(keyC)

	// Secure traffic needs its own secure transport secret (#310).
	if _, err := b.makeCompartment(t, "Diaries", true); !errors.Is(err, ErrNeedsSecure) {
		t.Fatalf("secure, sealed with the Session Secret = %v", err)
	}
	plain := b
	if b, err = b.secured(t); err != nil {
		t.Fatal(err)
	}
	id, err := b.makeCompartment(t, "Diaries", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plain.makeCompartment(t, "Photos", false); err != nil {
		t.Fatal(err)
	}
	if _, err := plain.uploadInto(t, id, "x.txt", "x"); !errors.Is(err, ErrNeedsSecure) {
		t.Errorf("upload into a secure Compartment with the Session Secret = %v", err)
	}
	if listed := plain.compartments(t); len(listed) != 2 || !listed[0].Closed || listed[0].Name != "" {
		t.Errorf("an ordinary list named a secure Compartment: %+v", listed)
	}
	if other, err := v.browser(t).secured(t); err != nil || other.secure != true {
		t.Errorf("another session's own handoff: %v", err)
	}
	entry, err := b.uploadInto(t, id, "day.txt", "a secret day")
	if err != nil {
		t.Fatal(err)
	}
	version, got := waitIn(t, v.space(id), withC, entry)
	if got != "a secret day" || version.WrappedKey[0] != 3 {
		t.Fatalf("read back %q, wrapped in format %d", got, version.WrappedKey[0])
	}
	if _, err := content.ReadFrom(content.FromStore(t.Context(), v.space(id).Drive.Content), v.master, version, 0, version.Size); err == nil {
		t.Error("a secure Version opened without C")
	}

	// Copied out to the drive, it is sealed again without C.
	var copied copiedBody
	body := map[string]any{"from": map[string]any{"compartment": id, "entry": entry}, "to": map[string]any{"parent": ""}, "on_clash": "keep_both"}
	if err := b.call(t, "POST", "/copies", body, func(r Request) ([]byte, error) { return v.Copy(t.Context(), r) }, &copied); err != nil {
		t.Fatal(err)
	}
	out := v.waitStored(t, copied.Entry, 1)[0]
	if v.read(t, out) != "a secret day" || out.WrappedKey[0] != 2 {
		t.Fatalf("copy out: wrapped in format %d", out.WrappedKey[0])
	}
	// And a drive file copied in is sealed again with C.
	v.storeFile(t, "plain", "an ordinary file")
	body = map[string]any{"from": map[string]any{"entry": "plain"}, "to": map[string]any{"compartment": id, "parent": ""}, "on_clash": "keep_both"}
	if err := b.call(t, "POST", "/copies", body, func(r Request) ([]byte, error) { return v.Copy(t.Context(), r) }, &copied); err != nil {
		t.Fatal(err)
	}
	if in, got := waitIn(t, v.space(id), withC, copied.Entry); got != "an ordinary file" || in.WrappedKey[0] != 3 {
		t.Fatalf("copy in = %q, wrapped in format %d", got, in.WrappedKey[0])
	}

	// Closed: listed without a name, and out of reach.
	if err := b.call(t, "POST", "/secure/close", nil, func(r Request) ([]byte, error) { return v.CloseSecure(r) }, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := b.makeCompartment(t, "More", false); !errors.Is(err, ErrNeedsSecure) {
		t.Errorf("a secure transport secret outlived Close: %v", err)
	}
	b = plain
	if _, err := b.secured(t); !errors.Is(err, ErrSecureClosed) {
		t.Errorf("secure handoff while closed = %v", err)
	}
	listed := b.compartments(t)
	if len(listed) != 2 || !listed[0].Closed || listed[0].Name != "" || listed[0].ID != id || listed[1].Name != "Photos" {
		t.Fatalf("listed %+v", listed)
	}
	if _, err := b.uploadInto(t, id, "more.txt", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("upload into a closed secure Compartment = %v", err)
	}
	if _, err := b.makeCompartment(t, "More", true); !errors.Is(err, ErrSecureClosed) {
		t.Errorf("secure while closed = %v", err)
	}

	// Lock, Unlock: still closed until phrase C, then it all opens again.
	v.Lock()
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
		t.Fatal(err)
	}
	<-backend.opened
	b = v.browser(t)
	for deadline := time.Now().Add(5 * time.Second); len(b.compartments(t)) < 2 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
	}
	if listed := b.compartments(t); len(listed) != 2 || !listed[0].Closed {
		t.Fatalf("after Unlock: %+v", listed)
	}
	if err := b.openSecure(t, phrase); err != nil {
		t.Fatal(err)
	}
	if b, err = b.secured(t); err != nil {
		t.Fatal(err)
	}
	listed = b.compartments(t)
	var diaries compartmentItem
	for _, each := range listed {
		if each.ID == id {
			diaries = each
		}
	}
	if diaries.Name != "Diaries" || !diaries.Secure || diaries.Closed {
		t.Fatalf("opened: %+v", listed)
	}
	if _, got := waitIn(t, v.space(id), withC, entry); got != "a secret day" {
		t.Fatalf("after reopening: %q", got)
	}
	infos, _ := backend.Stores(t.Context())
	for _, info := range infos {
		if strings.Contains(info.Title, "Diaries") {
			t.Error("the name reached the Storage Backend")
		}
	}
}
