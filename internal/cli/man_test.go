package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestManWritesPages(t *testing.T) {
	dir := t.TempDir()
	root := NewRootCommand()
	root.SetOut(&bytes.Buffer{})
	root.SetArgs([]string{"man", "--dir", dir})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "dbtote-backup.1")); err != nil {
		t.Errorf("missing backup man page: %v", err)
	}
}
