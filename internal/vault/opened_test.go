package vault

import (
	"testing"

	"obsignet/internal/journal"
)

func TestDownloadsAndShownPhotosAreSavedAsOpensButBackgroundReadsAreNot(t *testing.T) {
	v, _ := unlockWithDrive(t)
	opened, thumbnailed := v.storeFile(t, "f", "read by the Owner"), v.storeFile(t, "g", "read for a thumbnail")
	v.storeFile(t, "h", "read ahead, then shown")
	id, _ := v.openSession(t)
	if _, err := v.download(t, id, "f", opened, Range{Start: 0, End: -1}); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Download(t.Context(), DownloadRequest{
		Session: id, Email: owner, Entry: "g", Version: thumbnailed.ID,
		Path: "/entries/g/versions/" + thumbnailed.ID, Range: Range{Start: 0, End: -1}, Background: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Opened(Request{Session: id, Email: owner, Owner: true}, "h"); err != nil {
		t.Fatal(err)
	}
	u := v.current()
	if err := u.files.RecordOpened(t.Context()); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[journal.EntryID]bool{"f": true, "g": false, "h": true} {
		if entry, _ := u.drive.Index.Entry(name); entry.Opened.IsZero() == want {
			t.Errorf("%s opened at %v", name, entry.Opened)
		}
	}
}
