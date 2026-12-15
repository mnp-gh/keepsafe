package vault

import (
	"errors"
	"slices"
	"testing"

	"keepsafe/internal/journal"
	"keepsafe/internal/storage"
	"keepsafe/internal/transport"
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

	if err := v.files.Delete(t.Context(), created.Entry); err != nil {
		t.Fatal(err)
	}
	if err := v.files.Purge(t.Context(), created.Entry); err != nil {
		t.Fatal(err)
	}
	if _, err := v.drive.Content.Get(t.Context(), stored.Thumbnail.Ref, 0, 1); !errors.Is(err, storage.ErrNotFound) {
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
