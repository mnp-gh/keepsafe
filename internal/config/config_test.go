package config

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const valid = `{"data_dir":"/data","auth":{"owner":"me@example.com","cloudflare":{"team_domain":"team.cloudflareaccess.com"}},"storage":{"telegram":{"proxy":"127.0.0.1:1080"}}}`

func TestLoadValid(t *testing.T) {
	if _, err := Load(writeConfig(t, valid)); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRequiredFields(t *testing.T) {
	for _, field := range []string{"data_dir", "owner"} {
		body := strings.Replace(valid, `"`+field+`"`, `"x_`+field+`"`, 1)
		if _, err := Load(writeConfig(t, body)); err == nil || !strings.Contains(err.Error(), field) {
			t.Errorf("missing %s: err = %v", field, err)
		}
	}
}

func TestExactlyOneProviderEach(t *testing.T) {
	cfg, err := Load(writeConfig(t, valid))
	if err != nil {
		t.Fatal(err)
	}
	if name, section := cfg.Auth.Only(); name != "cloudflare" || !strings.Contains(string(section), "team_domain") {
		t.Errorf("auth provider = %q, %s", name, section)
	}
	if name, section := cfg.Storage.Only(); name != "telegram" || !strings.Contains(string(section), "proxy") {
		t.Errorf("Storage Backend = %q, %s", name, section)
	}
	if name, _ := cfg.Mirror.Only(); name != "" {
		t.Errorf("Mirror is optional, got %q", name)
	}
	if _, err := Load(writeConfig(t, `{"data_dir":"/data","auth":{"owner":"me@example.com","cloudflare":{}}}`)); err != nil {
		t.Errorf("without a storage section (#545): %v", err)
	}
	storage := `"storage":{"telegram":{}}`
	for _, body := range []string{
		`{"data_dir":"/data","auth":{"owner":"me@example.com"},` + storage + `}`,
		`{"data_dir":"/data","auth":{"owner":"me@example.com","cloudflare":{},"oidc":{}},` + storage + `}`,
		`{"data_dir":"/data","auth":{"owner":"me@example.com","cloudflare":{}},"storage":{"telegram":{},"b2":{}}}`,
		`{"data_dir":"/data","auth":{"owner":"me@example.com","cloudflare":{}},` + storage + `,"mirror":{"r2":{},"s3":{}}}`,
	} {
		if _, err := Load(writeConfig(t, body)); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}

func TestListenDefaultsToLoopback(t *testing.T) {
	cfg, err := Load(writeConfig(t, valid))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:8080" {
		t.Errorf("Listen = %q", cfg.Listen)
	}
	if cfg.StagingCap() != 50<<30 || cfg.CacheBytes() != 20<<30 {
		t.Errorf("StagingCap = %d, CacheBytes = %d; want 50 and 20 GB", cfg.StagingCap(), cfg.CacheBytes())
	}
}

func TestPrepareDataDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	cfg := Config{DataDir: dir}
	if err := cfg.PrepareDataDir(); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(dir); info.Mode().Perm() != 0o700 {
		t.Errorf("created with mode %v", info.Mode().Perm())
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := cfg.PrepareDataDir(); err == nil {
		t.Error("accepted a world-readable data dir")
	}
}

func TestAccounts(t *testing.T) {
	withAccounts := func(accounts string) string {
		return strings.TrimSuffix(valid, "}") + `,"accounts":[` + accounts + `]}`
	}
	two := `{"id":"gdrive-main","type":"drive","options":{"scope":"drive.file"},"secrets":["token"],"journal":true},` +
		`{"id":"b2-free","type":"b2","secrets":["account","key"],"journal":true,"size_gb":10}`
	cfg, err := Load(writeConfig(t, withAccounts(two)))
	if err != nil {
		t.Fatal(err)
	}
	account, ok := cfg.Account("b2-free")
	if !ok || account.Type != "b2" || account.SizeGB != 10 || len(account.Secrets) != 2 || !account.Journal {
		t.Errorf("Account(b2-free) = %+v, %v", account, ok)
	}
	if _, ok := cfg.Account("gone"); ok {
		t.Error("found an account that isn't listed")
	}
	if name, _ := cfg.Sidecar.Only(); name != "" {
		t.Errorf("sidecar section %q without one in the file", name)
	}

	for name, accounts := range map[string]string{
		"bad ID":         `{"id":"Drive","type":"drive","journal":true},{"id":"b2-free","type":"b2","journal":true}`,
		"duplicate ID":   `{"id":"b2-free","type":"drive","journal":true},{"id":"b2-free","type":"b2","journal":true}`,
		"no type":        `{"id":"gdrive","journal":true},{"id":"b2-free","type":"b2","journal":true}`,
		"one journal":    `{"id":"gdrive","type":"drive","journal":true},{"id":"b2-free","type":"b2"}`,
		"three journals": two + `,{"id":"third","type":"b2","journal":true}`,
		"secret option":  `{"id":"gdrive","type":"drive","options":{"token":"x"},"secrets":["token"],"journal":true},{"id":"b2-free","type":"b2","journal":true}`,
		"negative size":  `{"id":"gdrive","type":"drive","journal":true},{"id":"b2-free","type":"b2","journal":true,"size_gb":-1}`,
	} {
		if _, err := Load(writeConfig(t, withAccounts(accounts))); err == nil {
			t.Errorf("%s: loaded", name)
		}
	}
}

func TestLoadMovesTheOldSidecarSection(t *testing.T) {
	old := strings.TrimSuffix(valid, "}") + `,"rclone":{"rc":"http://elsewhere:5572"}}`
	cfg, err := Load(writeConfig(t, old))
	if err != nil {
		t.Fatal(err)
	}
	if name, section := cfg.Sidecar.Only(); name != "rclone" || !strings.Contains(string(section), "elsewhere") {
		t.Errorf("sidecar = %q %s", name, section)
	}
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	both := strings.TrimSuffix(old, "}") + `,"sidecar":{"rclone":{"rc":"http://new:5572"}}}`
	cfg, err = Load(writeConfig(t, both))
	if err != nil {
		t.Fatal(err)
	}
	if _, section := cfg.Sidecar.Only(); !strings.Contains(string(section), "new") || strings.Contains(string(section), "elsewhere") {
		t.Errorf("sidecar given both ways = %s", section)
	}
	if strings.Count(logged.String(), "ignored") != 1 {
		t.Errorf("logged %q", logged.String())
	}
	withTelegram := strings.TrimSuffix(old, "}") + `,"sidecar":{"telegram":{"proxy":"127.0.0.1:1080"}}}`
	cfg, err = Load(writeConfig(t, withTelegram))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cfg.Sidecar["rclone"]), "elsewhere") || !strings.Contains(string(cfg.Sidecar["telegram"]), "1080") {
		t.Errorf("the old section beside telegram's = %v", cfg.Sidecar)
	}
}
