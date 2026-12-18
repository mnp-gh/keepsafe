package passkey

import (
	"bytes"
	"testing"
)

func TestSealOpens(t *testing.T) {
	userID, prf, bound := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32), []byte("bound")
	phrases := []byte("phrase a\nphrase b")
	for name, secret := range map[string][]byte{"user ID": nil, "user ID and PRF": prf} {
		sealed, err := Seal(userID, secret, bound, phrases)
		if err != nil {
			t.Fatal(err)
		}
		if sealed[0] != 2 || bytes.Contains(sealed, phrases) {
			t.Errorf("%s: not sealed in format 2", name)
		}
		if got, err := Open(userID, secret, bound, sealed); err != nil || !bytes.Equal(got, phrases) {
			t.Errorf("%s: round trip %q, %v", name, got, err)
		}
		other := bytes.Repeat([]byte{3}, 32)
		for wrong, open := range map[string]func() ([]byte, error){
			"another user ID": func() ([]byte, error) { return Open(other, secret, bound, sealed) },
			"another binding": func() ([]byte, error) { return Open(userID, secret, []byte("elsewhere"), sealed) },
			"PRF changed":     func() ([]byte, error) { return Open(userID, other, bound, sealed) },
		} {
			if _, err := open(); err == nil {
				t.Errorf("%s: opened with %s", name, wrong)
			}
		}
	}
	if _, err := Seal([]byte("short"), nil, nil, phrases); err != ErrUserID {
		t.Errorf("short user ID = %v", err)
	}
}
