package vault

import (
	"testing"

	"keepsafe/internal/journal"
	"keepsafe/internal/transport"
)

// A Staged Version downloads like a Stored one, and a download that spans
// the moment it is Stored carries on from the Content Store (#69).
func TestDownloadAStagedVersion(t *testing.T) {
	v, fake := unlockWithDrive(t)
	hold := make(chan struct{})
	fake.hold.Store(&hold)
	b := v.browser(t)
	created := b.upload(t, map[string]any{"name": "a.txt"}, "hello staged world")
	listed := b.listed(t, string(created.Entry))
	if listed.State != "staged" {
		t.Fatalf("not Staged: %+v", listed)
	}

	read := func(start int64) string {
		t.Helper()
		path := "/entries/" + string(created.Entry) + "/versions/" + listed.Version
		download, err := v.Download(t.Context(), DownloadRequest{Session: b.id, Email: owner, Entry: string(created.Entry), Version: listed.Version, Path: path, Range: Range{Start: start, End: -1}})
		if err != nil {
			t.Fatalf("download from %d: %v", start, err)
		}
		opened, err := transport.OpenDownload(b.secret, path, listed.Version, start, download.Sealed)
		if err != nil {
			t.Fatal(err)
		}
		return string(opened)
	}
	if got := read(6); got != "staged world" {
		t.Errorf("Staged download = %q", got)
	}

	close(hold)
	if stored := v.waitStored(t, journal.EntryID(created.Entry), 1)[0]; stored.ID != listed.Version {
		t.Fatalf("Stored as %s, listed as %s", stored.ID, listed.Version)
	}
	if got := read(13); got != "world" {
		t.Errorf("download once Stored = %q", got)
	}
}
