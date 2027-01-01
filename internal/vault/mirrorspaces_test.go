package vault

import (
	"testing"

	"obsignet/internal/keys"
	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

func TestAMirroredCompartment(t *testing.T) {
	v := newVault(t)
	fake := newFakeBackend()
	mirror := &storagetest.Backend{}
	v.newBackend = func(keys.MasterKeys) storage.Backend { return fake }
	v.newMirror = func(keys.MasterKeys) storage.Backend { return mirror }
	if err := v.unlock(v.master.RecoveryPhrases(), "a"); err != nil {
		t.Fatal(err)
	}
	<-fake.connected
	v.waitOpen(t)
	b := v.browser(t)
	id, err := b.makeCompartment(t, "Photos", false)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := b.uploadInto(t, id, "a.jpg", "in a Compartment")
	if err != nil {
		t.Fatal(err)
	}
	version, _ := waitIn(t, v.space(id), v.master, entry)
	whole := func(marked bool) error {
		method := map[bool]string{true: "PUT", false: "DELETE"}[marked]
		return b.call(t, method, "/compartments/"+id+"/mirror", nil, func(r Request) ([]byte, error) {
			return v.MirrorCompartment(t.Context(), r, id, marked)
		}, nil)
	}
	if err := v.browserAs(t, "guest@example.com").call(t, "PUT", "/compartments/"+id+"/mirror", nil, func(r Request) ([]byte, error) {
		return v.MirrorCompartment(t.Context(), r, id, true)
	}, nil); err == nil {
		t.Error("a Guest Mirrored a Compartment")
	}
	if err := whole(true); err != nil {
		t.Fatal(err)
	}
	contentName, journalName := v.master.CompartmentMirrorStoreNames(id)
	toContent, toJournal := mirror.Named(contentName), mirror.Named(journalName)
	eventually(t, "the Mirror to hold the whole Compartment", func() bool {
		return len(mirrored(t, toContent)) == len(version.Objects()) && len(mirrored(t, toJournal)) > 0 &&
			v.Status().Mirror == "up to date"
	})
	if listed := b.compartments(t); !listed[0].Mirrored {
		t.Errorf("listed %+v", listed)
	}

	if err := whole(false); err != nil {
		t.Fatal(err)
	}
	eventually(t, "stopping to empty its Mirror Stores and drop the record", func() bool {
		_, still := v.current().drive.Index.MirroredCompartments()[id]
		return !still && len(mirrored(t, toContent)) == 0 && len(mirrored(t, toJournal)) == 0
	})

	if err := whole(true); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the Mirror to hold it again", func() bool { return len(mirrored(t, toContent)) > 0 })
	if err := b.call(t, "POST", "/compartments/"+id+"/shred", map[string]any{"name": "Photos"}, func(r Request) ([]byte, error) {
		return v.ShredCompartment(t.Context(), r, id)
	}, nil); err != nil {
		t.Fatal(err)
	}
	eventually(t, "Shred to empty its Mirror Stores", func() bool {
		_, still := v.current().drive.Index.MirroredCompartments()[id]
		return !still && len(mirrored(t, toContent)) == 0 && len(mirrored(t, toJournal)) == 0
	})
}
