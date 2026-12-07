package cli

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "github.com/nweber23/dbtote/internal/db/sqlite"
)

func TestRestoreCommand_SelectiveTableSQLite(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir) // keep the state DB out of the real config dir
	t.Setenv("XDG_CONFIG_HOME", dir)
	dbPath := filepath.Join(dir, "app.db")
	cfgPath := filepath.Join(dir, "config.yaml")
	backups := filepath.Join(dir, "backups")
	cfg := "version: 1\ndefaults:\n  storage: local-main\nstorage:\n  local-main:\n    type: local\n    path: " + filepath.ToSlash(backups) +
		"\ntargets:\n  app:\n    engine: sqlite\n    path: " + filepath.ToSlash(dbPath) + "\n    storage: local-main\n"
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"CREATE TABLE a (v TEXT)", "INSERT INTO a VALUES ('1'),('2')", "CREATE TABLE b (v TEXT)", "INSERT INTO b VALUES ('x')"} {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}

	run := func(args ...string) {
		t.Helper()
		root := NewRootCommand()
		root.SetOut(&bytes.Buffer{})
		root.SetErr(&bytes.Buffer{})
		root.SetArgs(append([]string{"--config", cfgPath}, args...))
		if err := root.Execute(); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	run("backup", "--target", "app", "--compress", "none")

	for _, s := range []string{"DELETE FROM a", "DELETE FROM b"} {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	entries, _ := os.ReadDir(backups)
	if len(entries) != 1 {
		t.Fatalf("expected 1 backup file, got %d", len(entries))
	}
	run("restore", "--target", "app", "--from", entries[0].Name(), "--table", "a", "--yes")

	db, err = sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var a, b int
	_ = db.QueryRow("SELECT COUNT(*) FROM a").Scan(&a)
	_ = db.QueryRow("SELECT COUNT(*) FROM b").Scan(&b)
	if a != 2 || b != 0 {
		t.Errorf("a=%d (want 2), b=%d (want 0)", a, b)
	}
}
