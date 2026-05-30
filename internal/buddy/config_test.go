package buddy

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfigServeDefaultsToHostname(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	err := os.WriteFile(path, []byte(`{
  "hostname": "backup-box",
  "state_dir": "./state/tsnet",
  "data_dir": "./data",
  "listen_addr": ":8000",
  "default_quota": "100GiB",
  "append_only": true,
  "allow_unknown_users": true,
  "users": {}
}`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Serve.Enabled {
		t.Fatal("Serve.Enabled = false, want true")
	}
	if cfg.Serve.Hostname != "backup-box" {
		t.Fatalf("Serve.Hostname = %q, want backup-box", cfg.Serve.Hostname)
	}
	if cfg.Serve.HTTPSPort != 443 {
		t.Fatalf("Serve.HTTPSPort = %d, want 443", cfg.Serve.HTTPSPort)
	}
}
