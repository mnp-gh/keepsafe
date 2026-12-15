package files

import (
	"testing"

	"keepsafe/internal/index"
	"keepsafe/internal/journal"
)

func names(entries []Entry) []string {
	var listed []string
	for _, entry := range entries {
		listed = append(listed, entry.Name)
	}
	return listed
}

func TestPagesGoFoldersFirstByFoldedNFCName(t *testing.T) {
	var entries []Entry
	for i, name := range []string{"b.txt", "Zeta", "a.txt", "éclair", "B.txt", "Alpha", "éclair 2"} {
		entries = append(entries, Entry{Entry: index.Entry{ID: journal.EntryID(rune('a' + i)), Name: name, Folder: name == "Zeta" || name == "Alpha"}})
	}
	var all []string
	var cursor *Cursor
	for pages := 0; ; pages++ {
		page, next := Page(entries, cursor, 2)
		all = append(all, names(page)...)
		if next == nil {
			break
		}
		cursor = next
		if pages > 10 {
			t.Fatal("paging never ends")
		}
	}
	want := []string{"Alpha", "Zeta", "a.txt", "b.txt", "B.txt", "éclair", "éclair 2"}
	if len(all) != len(want) {
		t.Fatalf("listed %q", all)
	}
	for i := range want {
		if all[i] != want[i] {
			t.Fatalf("listed %q, want %q", all, want)
		}
	}
}

func TestChildrenAndTrash(t *testing.T) {
	f := newFiles(t)
	ctx := t.Context()
	docs, _ := f.MakeFolder(ctx, "", "Docs", "")
	old, _ := f.MakeFolder(ctx, "", "Old", "")
	f.newFile(t, docs, "staged.txt", "x")
	f.drive.Record(ctx,
		journal.Change{Kind: journal.Create, Entry: "kept", Parent: old, Name: "kept.txt"},
		journal.Change{Kind: journal.Create, Entry: "early", Parent: old, Name: "early.txt"})
	f.Delete(ctx, "early") // deleted before its folder
	f.Delete(ctx, old)

	if root, _ := f.Children(""); len(root) != 1 || root[0].ID != docs {
		t.Errorf("root: %q", names(root))
	}
	if inDocs, _ := f.Children(docs); len(inDocs) != 1 || inDocs[0].Name != "staged.txt" {
		t.Errorf("Docs: %q", names(inDocs))
	}
	if trash := f.Trash(); len(trash) != 1 || trash[0].ID != old {
		t.Errorf("Trash: %q", names(trash))
	}
	if inOld, _ := f.Children(old); len(inOld) != 2 {
		t.Errorf("inside a deleted folder: %q", names(inOld))
	}
	if _, err := f.Children("missing"); err != ErrNotFound {
		t.Errorf("missing folder: %v", err)
	}
}

func TestMarkedCoversWhatIsInsideAMirroredFolder(t *testing.T) {
	f := newFiles(t)
	ctx := t.Context()
	photos, _ := f.MakeFolder(ctx, "", "Photos", "")
	inner, _ := f.MakeFolder(ctx, photos, "2026", "")
	if err := f.Mirror(ctx, photos, true); err != nil {
		t.Fatal(err)
	}
	staged := f.newFile(t, inner, "a.jpg", "x")

	for _, id := range []journal.EntryID{photos, inner, staged} {
		if entry, _ := f.entry(id); !f.Marked(entry) {
			t.Errorf("%s not marked", entry.Name)
		}
	}
	f.Mirror(ctx, photos, false)
	if entry, _ := f.entry(staged); f.Marked(entry) {
		t.Error("still marked after unmarking")
	}
}
