package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/nweber23/dbtote/internal/config"
)

func TestRestoreCommand_RequiresYesFlag(t *testing.T) {
	root := NewRootCommand()
	buf := &bytes.Buffer{}
	root.SetOut(buf)
	root.SetErr(buf)
	root.SetArgs([]string{"restore", "--target", "t", "--from", "backup.sql", "--host", "h", "--user", "u", "--database", "d"})

	err := root.Execute()
	if err == nil {
		t.Fatal("expected an error when --yes is omitted for a destructive restore")
	}
}

func TestOpenBackup_FallsBackToConfiguredStorage(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "b.sql"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	rc, err := openBackup(context.Background(), &config.StorageSpec{Type: "local", Path: dir}, "b.sql")
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	got, _ := io.ReadAll(rc)
	if string(got) != "data" {
		t.Errorf("got %q", got)
	}
}
