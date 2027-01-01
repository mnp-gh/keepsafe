package telegram

import (
	"encoding/json"
	"strings"
	"testing"

	"obsignet/internal/accounts"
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

func TestAccountsRefuseWhatTheyCantStart(t *testing.T) {
	t.Setenv("TELEGRAM_API_ID", "12345")
	t.Setenv("TELEGRAM_API_HASH", "hash")
	sidecar, err := ConfigureAccounts(json.RawMessage(`{"proxy":"127.0.0.1:1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !sidecar.ValidID("telegram-2") || sidecar.ValidID("Telegram") {
		t.Error("ValidID")
	}
	if _, err := sidecar.Start(t.Context(), []accounts.Account{{ID: "Bad", Type: "telegram"}}); err == nil || !strings.Contains(err.Error(), "Bad") {
		t.Errorf("a bad ID started: %v", err)
	}
	if _, err := ConfigureAccounts(json.RawMessage(`{}`)); err == nil {
		t.Error("configured without a proxy")
	}
	if channelTitle("telegram-2", "content") != "telegram-2/content" {
		t.Error(channelTitle("telegram-2", "content"))
	}
}
