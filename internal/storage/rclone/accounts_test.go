package rclone

import (
	"strings"
	"testing"
)

func TestRoomFromAbout(t *testing.T) {
	rc := &fakeRC{}
	pool, err := sidecar(t, rc).start(t.Context(), testAccounts)
	if err != nil {
		t.Fatal(err)
	}
	room, err := pool.Room(t.Context(), "gdrive", 0, true)
	if err != nil || room != 5<<30-JournalReserve {
		t.Errorf("Room = %d, %v", room, err)
	}
	if rc.inputs[len(rc.inputs)-1]["fs"] != "acct-gdrive:" {
		t.Errorf("operations/about %v", rc.inputs[len(rc.inputs)-1])
	}
	rc.noFree = true
	if _, err := pool.Room(t.Context(), "gdrive", 0, false); err == nil || !strings.Contains(err.Error(), "size_gb") {
		t.Errorf("no free room reported: %v", err)
	}
}
