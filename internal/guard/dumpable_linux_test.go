package guard

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestUndumpableOnLinux(t *testing.T) {
	if err := DisableDumps(); err != nil {
		t.Fatal(err)
	}
	if dumpable, err := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0); err != nil || dumpable != 0 {
		t.Errorf("dumpable = %d, %v", dumpable, err)
	}
}
