package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/nweber23/dbtote/internal/config"
)

func TestConfigValidate_FailsOnBrokenConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("version: 1\ndefaults:\n  storage: missing\n"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	root := NewRootCommand()
	buf := &bytes.Buffer{}
	root.SetOut(buf)
	root.SetErr(buf)
	root.SetArgs([]string{"config", "validate", "--config", path})

	if err := root.Execute(); err == nil {
		t.Fatal("expected an error for a config referencing an undefined storage backend")
	}
}

func TestConfigInit_WritesAStarterFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	root := NewRootCommand()
	buf := &bytes.Buffer{}
	root.SetOut(buf)
	root.SetIn(bytes.NewBufferString("/var/backups/dbtote\n"))
	root.SetArgs([]string{"config", "init", "--config", path})

	if err := root.Execute(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected config file to be written: %v", err)
	}
}

func TestConfigInit_WizardWritesAValidTarget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	root := NewRootCommand()
	root.SetOut(&bytes.Buffer{})
	// storage path, add target?, name, engine, host, port, user, database
	root.SetIn(bytes.NewBufferString("/backups\ny\nshop\npostgres\ndb.internal\n\nbackup_svc\nshopdb\n"))
	root.SetArgs([]string{"config", "init", "--config", path})
	if err := root.Execute(); err != nil {
		t.Fatalf("config init: %v", err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("generated config does not load: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("generated config is invalid: %v", err)
	}
	got := cfg.Targets["shop"]
	if got.Engine != "postgres" || got.Host != "db.internal" || got.Port != 5432 || got.User != "backup_svc" || got.Database != "shopdb" || got.Storage != "local-main" {
		t.Errorf("unexpected target: %+v", got)
	}
}
