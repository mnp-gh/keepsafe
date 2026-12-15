package config

import (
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
	storage := `"storage":{"telegram":{}}`
	for _, body := range []string{
		`{"data_dir":"/data","auth":{"owner":"me@example.com"},` + storage + `}`,
		`{"data_dir":"/data","auth":{"owner":"me@example.com","cloudflare":{},"oidc":{}},` + storage + `}`,
		`{"data_dir":"/data","auth":{"owner":"me@example.com","cloudflare":{}}}`,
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
	if cfg.StagingCap() != 30<<30 || cfg.CacheBytes() != 20<<30 {
		t.Errorf("StagingCap = %d, CacheBytes = %d; want 30 and 20 GB", cfg.StagingCap(), cfg.CacheBytes())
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
