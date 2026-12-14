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

const valid = `{"data_dir":"/data","auth":{"owner":"me@example.com","cloudflare":{"team_domain":"team.cloudflareaccess.com"}},"proxy":"127.0.0.1:1080"}`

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

func TestAuthHasExactlyOneProvider(t *testing.T) {
	cfg, err := Load(writeConfig(t, valid))
	if err != nil {
		t.Fatal(err)
	}
	if name, section := cfg.Auth.Provider(); name != "cloudflare" || !strings.Contains(string(section), "team_domain") {
		t.Errorf("Provider = %q, %s", name, section)
	}
	for _, auth := range []string{
		`{"owner":"me@example.com"}`,
		`{"owner":"me@example.com","cloudflare":{},"oidc":{}}`,
	} {
		body := `{"data_dir":"/data","auth":` + auth + `}`
		if _, err := Load(writeConfig(t, body)); err == nil {
			t.Errorf("accepted auth %s", auth)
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
}

func TestProxyOptionalOnlyWithInsecureDirect(t *testing.T) {
	body := `{"data_dir":"/data","auth":{"owner":"me@example.com","cloudflare":{}}}`
	cfg, err := Load(writeConfig(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.CheckProxy(false) == nil {
		t.Error("no proxy accepted without --insecure-direct")
	}
	if err := cfg.CheckProxy(true); err != nil {
		t.Errorf("--insecure-direct: %v", err)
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
