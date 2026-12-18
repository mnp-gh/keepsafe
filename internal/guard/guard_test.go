package guard

import (
	"bytes"
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

func TestSecretHoldsThenWipes(t *testing.T) {
	secret, err := NewSecret([]byte("thirty-two bytes of key material"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(secret.Bytes(), []byte("thirty-two bytes of key material")) {
		t.Error("secret not stored")
	}
	held := secret.Bytes()
	secret.wipe()
	if !bytes.Equal(held, make([]byte, 32)) {
		t.Error("wipe did not zero the secret")
	}
	secret.Destroy()
	if secret.Bytes() != nil {
		t.Error("Destroy left the page reachable")
	}
}

func TestDisableDumps(t *testing.T) {
	if err := DisableDumps(); err != nil {
		t.Fatal(err)
	}
	var limit unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_CORE, &limit); err != nil || limit.Cur != 0 {
		t.Errorf("core limit = %+v, %v", limit, err)
	}
}

func TestASecretLargerThanAPageFits(t *testing.T) {
	value := bytes.Repeat([]byte{7}, 2*os.Getpagesize()+1)
	secret, err := NewSecret(value)
	if err != nil {
		t.Fatal(err)
	}
	defer secret.Destroy()
	if !bytes.Equal(secret.Bytes(), value) {
		t.Errorf("kept %d of %d bytes", len(secret.Bytes()), len(value))
	}
}
