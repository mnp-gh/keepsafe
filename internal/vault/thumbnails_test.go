package vault

import (
	"errors"
	"slices"
	"testing"

	"obsignet/internal/journal"
	"obsignet/internal/storage"
	"obsignet/internal/transport"
)

// thumbnail asks for a Version's thumbnail and opens it as the browser does.
func (b browser) thumbnail(t *testing.T, entry, version string) (string, error) {
	t.Helper()
	path := "/entries/" + entry + "/versions/" + version + "/thumbnail"
	sealed, err := b.v.Thumbnail(t.Context(), DownloadRequest{Session: b.id, Email: owner, Entry: entry, Version: version, Path: path})
	if err != nil {
		return "", err
	}
	opened, err := transport.OpenDownload(b.secret, path, version, 0, sealed)
	if err != nil {
		t.Fatal(err)
	}
	return string(opened), nil
}

func (b browser) listed(t *testing.T, entry string) item {
	t.Helper()
	page := b.list(t, "root", nil, 0)
	at := slices.IndexFunc(page.Entries, func(listed item) bool { return string(listed.ID) == entry })
	if at < 0 {
		t.Fatalf("%s isn't listed", entry)
	}
	return page.Entries[at]
}

func TestThumbnailsAreKeptServedAndPurged(t *testing.T) {
	v, _ := unlockWithDrive(t)
	b := v.browser(t)
	created := b.upload(t, map[string]any{"name": "cat.jpg", "thumbnail": []byte("small jpeg")}, "a big photo")
	listed := b.listed(t, string(created.Entry))
	if !listed.Thumbnail || listed.Protected {
		t.Fatalf("listed %+v", listed)
	}
	if got, err := b.thumbnail(t, string(created.Entry), listed.Version); err != nil || got != "small jpeg" {
		t.Fatalf("thumbnail = %q, %v", got, err)
	}

	stored := v.waitStored(t, created.Entry, 1)[0]
	if stored.Thumbnail == nil || stored.Thumbnail.Ref == "" {
		t.Fatalf("Stored without its thumbnail: %+v", stored.Thumbnail)
	}
	if got, err := b.thumbnail(t, string(created.Entry), stored.ID); err != nil || got != "small jpeg" {
		t.Fatalf("Stored thumbnail = %q, %v", got, err)
	}

	if err := v.current().files.Delete(t.Context(), created.Entry); err != nil {
		t.Fatal(err)
	}
	if err := v.current().files.Purge(t.Context(), created.Entry); err != nil {
		t.Fatal(err)
	}
	if _, err := v.current().drive.Content.Get(t.Context(), stored.Thumbnail.Ref, 0, 1); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("thumbnail still stored after Purge: %v", err)
	}
}

func TestProtectedVersionsCarryNoThumbnail(t *testing.T) {
	v, _ := unlockWithDrive(t)
	b := v.browser(t)
	if _, err := b.create(t, map[string]any{"name": "a.bin", "size": 3, "protected": true, "thumbnail": []byte("leak")}); !errors.Is(err, ErrBadRequest) {
		t.Errorf("a protected upload with a thumbnail: %v", err)
	}
	created := b.upload(t, map[string]any{"name": "a.bin", "protected": true}, "KSF")
	listed := b.listed(t, string(created.Entry))
	if !listed.Protected || listed.Thumbnail {
		t.Fatalf("listed %+v", listed)
	}
	if _, err := b.thumbnail(t, string(created.Entry), listed.Version); !errors.Is(err, ErrNotFound) {
		t.Errorf("thumbnail of a protected file: %v", err)
	}
	if stored := v.waitStored(t, journal.EntryID(created.Entry), 1)[0]; !stored.Protected {
		t.Error("Stored without its protected flag")
	}
}

// addThumbnail gives a Version a thumbnail as the Owner's browser does (#339).
func (b browser) addThumbnail(t *testing.T, entry journal.EntryID, version, jpeg string) error {
	t.Helper()
	path := "/entries/" + string(entry) + "/versions/" + version + "/thumbnail"
	return b.call(t, "PUT", path, map[string]any{"thumbnail": []byte(jpeg)}, func(q Request) ([]byte, error) {
		return b.v.AddThumbnail(t.Context(), q, string(entry), version)
	}, nil)
}

func TestAThumbnailIsAddedToAStoredVersion(t *testing.T) {
	v, _ := unlockWithDrive(t)
	b := v.browser(t)
	first := b.upload(t, map[string]any{"name": "clip.mov"}, "a video")
	same := b.upload(t, map[string]any{"name": "copy.mov"}, "a video") // shares the first's Chunks
	stored := v.waitStored(t, first.Entry, 1)[0]
	v.waitStored(t, same.Entry, 1)

	if err := b.addThumbnail(t, first.Entry, stored.ID, "frame"); err != nil {
		t.Fatal(err)
	}
	for _, created := range []createdBody{first, same} {
		listed := b.listed(t, string(created.Entry))
		if got, err := b.thumbnail(t, string(created.Entry), listed.Version); !listed.Thumbnail || err != nil || got != "frame" {
			t.Errorf("%s: listed %v, thumbnail %q, %v", created.Entry, listed.Thumbnail, got, err)
		}
	}
	if err := b.addThumbnail(t, first.Entry, stored.ID, "another"); err != nil {
		t.Fatal(err)
	}
	if got, _ := b.thumbnail(t, string(first.Entry), stored.ID); got != "frame" {
		t.Errorf("a second thumbnail replaced the first: %q", got)
	}

}

func TestAThumbnailIsRefusedWhereItDoesNotBelong(t *testing.T) {
	v, _ := unlockWithDrive(t)
	b := v.browser(t)
	locked := b.upload(t, map[string]any{"name": "a.mov", "protected": true}, "KSF")
	version := v.waitStored(t, locked.Entry, 1)[0].ID
	if err := b.addThumbnail(t, locked.Entry, version, "leak"); !errors.Is(err, ErrRefused) {
		t.Errorf("protected: %v", err)
	}
	if err := b.addThumbnail(t, locked.Entry, "nope", "frame"); !errors.Is(err, ErrNotFound) {
		t.Errorf("no such Version: %v", err)
	}
	if err := b.addThumbnail(t, locked.Entry, version, string(make([]byte, 65<<10))); !errors.Is(err, ErrBadRequest) {
		t.Errorf("too big: %v", err)
	}
}
