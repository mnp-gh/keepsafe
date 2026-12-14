package telegram

import (
	"encoding/json"
	"testing"
)

func TestConfigureFailsClosed(t *testing.T) {
	t.Setenv("TELEGRAM_API_ID", "12345")
	t.Setenv("TELEGRAM_API_HASH", "hash")
	for section, ok := range map[string]bool{
		`{"proxy":"127.0.0.1:1080"}`: true,
		`{"insecure_direct":true}`:   true,
		`{}`:                         false,
		`[]`:                         false,
	} {
		if _, err := Configure(t.TempDir(), json.RawMessage(section)); (err == nil) != ok {
			t.Errorf("%s: err = %v, want ok=%v", section, err, ok)
		}
	}

	t.Setenv("TELEGRAM_API_ID", "")
	if _, err := Configure(t.TempDir(), json.RawMessage(`{"proxy":"127.0.0.1:1080"}`)); err == nil {
		t.Error("configured without the app credentials")
	}
}
