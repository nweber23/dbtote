package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/nweber23/dbtote/internal/driver"
)

// fakeEngine is an in-memory database engine that records what the CLI
// hands to it, so the whole backup and restore pipeline can run in a unit test.
type fakeEngine struct {
	pingErr   error
	restored  []string // full restores, in order
	increment []string // applied incremental payloads, in order
	untils    []time.Time
}

func (f *fakeEngine) Connect(context.Context, driver.ConnectionConfig) error { return nil }
func (f *fakeEngine) Ping(context.Context) error                             { return f.pingErr }
func (f *fakeEngine) Close() error                                           { return nil }
func (f *fakeEngine) SupportsIncremental() bool                              { return true }
func (f *fakeEngine) SupportsDifferential() bool                             { return false }
func (f *fakeEngine) SupportsSelective() bool                                { return true }
func (f *fakeEngine) IncrementalBasis() driver.IncrementalBasisKind          { return driver.BasisOplog }

func (f *fakeEngine) Backup(_ context.Context, opts driver.BackupOptions) (driver.BackupResult, error) {
	payload, basis := "full dump", "pos-1"
	if opts.Type == "incremental" {
		payload, basis = "changes since "+opts.Since, "pos-2"
	}
	n, err := io.WriteString(opts.Output, payload)
	return driver.BackupResult{BytesWritten: int64(n), Basis: basis}, err
}

func (f *fakeEngine) Restore(_ context.Context, opts driver.RestoreOptions) error {
	b, err := io.ReadAll(opts.Input)
	f.restored = append(f.restored, string(b))
	return err
}

func (f *fakeEngine) ApplyIncrement(_ context.Context, opts driver.ApplyOptions) error {
	b, err := io.ReadAll(opts.Input)
	f.increment = append(f.increment, string(b))
	f.untils = append(f.untils, opts.Until)
	return err
}

// newFakeEnv registers a fake engine, writes a config using it and isolates
// the state index in a temp directory.
func newFakeEnv(t *testing.T, name string) (*fakeEngine, string, string) {
	t.Helper()
	dir := t.TempDir()
	for _, key := range []string{"XDG_CONFIG_HOME", "APPDATA", "HOME", "USERPROFILE"} {
		t.Setenv(key, dir)
	}
	t.Setenv("DBTOTE_FAKE_PW", "pw")
	eng := &fakeEngine{}
	driver.Register(name, func(driver.ConnectionConfig) (driver.Connector, driver.Backuper, driver.Restorer) {
		return eng, eng, eng
	})
	store := filepath.Join(dir, "store")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "config.yaml")
	body := "version: 1\ndefaults:\n  storage: local-main\nstorage:\n  local-main:\n    type: local\n    path: " + store + "\n" +
		"targets:\n  shop:\n    engine: " + name + "\n    host: h\n    user: u\n    database: d\n    password_env: DBTOTE_FAKE_PW\n    storage: local-main\n" +
		"    retention:\n      keep_last: 5\n"
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return eng, cfg, store
}

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := NewRootCommand()
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	root.SetArgs(args)
	err := root.Execute()
	return buf.String(), err
}

func storedFiles(t *testing.T, store string) []string {
	t.Helper()
	entries, err := os.ReadDir(store)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestEndToEnd_EncryptedBackupRestoresThroughTheCLI(t *testing.T) {
	eng, cfg, store := newFakeEnv(t, "cli-e2e-encrypted")
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(t.TempDir(), "identity.txt")
	if err := os.WriteFile(keyFile, []byte(id.String()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if out, err := run(t, "backup", "--target", "shop", "--config", cfg, "--encrypt", "--recipient", id.Recipient().String()); err != nil {
		t.Fatalf("backup: %v\n%s", err, out)
	}
	files := storedFiles(t, store)
	if len(files) != 1 || !strings.HasSuffix(files[0], ".sql.gz.age") {
		t.Fatalf("stored files = %v, want one .sql.gz.age", files)
	}

	if out, err := run(t, "restore", "--target", "shop", "--config", cfg, "--from", files[0], "--decrypt-key", keyFile, "--yes"); err != nil {
		t.Fatalf("restore: %v\n%s", err, out)
	}
	if len(eng.restored) != 1 || eng.restored[0] != "full dump" {
		t.Errorf("restored = %q, want the original dump", eng.restored)
	}

	if _, err := run(t, "restore", "--target", "shop", "--config", cfg, "--from", files[0], "--yes"); err == nil || !strings.Contains(err.Error(), "decrypt-key") {
		t.Errorf("restoring without a key: err = %v, want a --decrypt-key hint", err)
	}
	if _, err := run(t, "restore", "--target", "shop", "--config", cfg, "--from", files[0], "--decrypt-key", filepath.Join(t.TempDir(), "missing"), "--yes"); err == nil {
		t.Error("restoring with an unreadable key file should fail")
	}
}

func TestEndToEnd_PointInTimeRestoreReplaysTheChain(t *testing.T) {
	eng, cfg, _ := newFakeEnv(t, "cli-e2e-chain")
	for _, typ := range []string{"full", "incremental"} {
		if out, err := run(t, "backup", "--target", "shop", "--config", cfg, "--type", typ, "--compress", "none"); err != nil {
			t.Fatalf("%s backup: %v\n%s", typ, err, out)
		}
	}
	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if out, err := run(t, "restore", "--target", "shop", "--config", cfg, "--point-in-time", until, "--yes"); err != nil {
		t.Fatalf("point-in-time restore: %v\n%s", err, out)
	}
	if len(eng.restored) != 1 || eng.restored[0] != "full dump" {
		t.Errorf("full restores = %q", eng.restored)
	}
	if len(eng.increment) != 1 || eng.increment[0] != "changes since pos-1" || eng.untils[0].IsZero() {
		t.Errorf("increments = %q (until %v), want the one incremental replayed up to the requested time", eng.increment, eng.untils)
	}

	for name, args := range map[string][]string{
		"both flags":   {"--from", "x", "--point-in-time", until},
		"bad time":     {"--point-in-time", "yesterday"},
		"neither flag": {},
		"before first": {"--point-in-time", "2001-01-01T00:00:00Z"},
	} {
		if _, err := run(t, append([]string{"restore", "--target", "shop", "--config", cfg, "--yes"}, args...)...); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestEndToEnd_BackupRejectsUnsupportedOrBadRequests(t *testing.T) {
	_, cfg, _ := newFakeEnv(t, "cli-e2e-bad")
	if _, err := run(t, "backup", "--target", "shop", "--config", cfg, "--type", "weekly"); err == nil {
		t.Error("an unknown --type should fail")
	}
	if _, err := run(t, "backup", "--target", "shop", "--config", cfg, "--type", "incremental"); err == nil {
		t.Error("an incremental backup with no earlier backup should fail")
	}
	if _, err := run(t, "backup", "--target", "shop", "--config", cfg, "--compress", "zip"); err == nil {
		t.Error("an unknown compression should fail")
	}
}

func TestTestConnectionCommand(t *testing.T) {
	eng, cfg, _ := newFakeEnv(t, "cli-e2e-ping")
	if out, err := run(t, "test-connection", "--target", "shop", "--config", cfg); err != nil || !strings.Contains(out, "connection OK") {
		t.Fatalf("test-connection = %v, %q", err, out)
	}
	eng.pingErr = errors.New("refused")
	if _, err := run(t, "test-connection", "--target", "shop", "--config", cfg); err == nil {
		t.Error("a failing ping should fail the command")
	}
	if _, err := run(t, "test-connection", "--target", "nope", "--config", cfg); err == nil {
		t.Error("an unknown target should fail")
	}
}

func TestRetentionCommands_PruneOldBackups(t *testing.T) {
	_, cfg, store := newFakeEnv(t, "cli-e2e-retention")
	for _, typ := range []string{"full", "incremental"} {
		if _, err := run(t, "backup", "--target", "shop", "--config", cfg, "--type", typ, "--compress", "none"); err != nil {
			t.Fatal(err)
		}
	}
	body, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(strings.Replace(string(body), "keep_last: 5", "keep_last: 1", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, "retention", "preview", "--target", "shop", "--config", cfg)
	if err != nil || !strings.Contains(out, "_full_") {
		t.Fatalf("retention preview should list the older full backup: %v\n%s", err, out)
	}
	if _, err := run(t, "retention", "apply", "--target", "shop", "--config", cfg); err != nil {
		t.Fatalf("retention apply: %v", err)
	}
	if files := storedFiles(t, store); len(files) != 1 || !strings.Contains(files[0], "_incremental_") {
		t.Errorf("after retention apply the store holds %v, want only the incremental", files)
	}
}
