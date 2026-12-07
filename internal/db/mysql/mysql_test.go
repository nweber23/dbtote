package mysql

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/nweber23/dbtote/internal/driver"
)

// writeFakeBinary drops a shell script named "name" onto PATH (prepended
// for the duration of the test) that behaves the way exitCode/stdout/stderr
// describe, so Backup()/Restore() can be exercised without a real MySQL
// server or the real mysqldump/mysql client installed.
func writeFakeBinary(t *testing.T, name, stdout, stderr string, exitCode int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake shell-script binaries are POSIX-shell only")
	}
	dir := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s' %q\nprintf '%%s' %q >&2\nexit %d\n", stdout, stderr, exitCode)
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestBackup_StreamsDumpOutput(t *testing.T) {
	writeFakeBinary(t, "mysqldump", "-- fake sql dump --", "", 0)

	_, backuper, _ := New(driver.ConnectionConfig{Host: "db", Port: 3306, User: "u", Password: "p", Database: "d"})
	var out bytes.Buffer
	result, err := backuper.Backup(context.Background(), driver.BackupOptions{Database: "d", Output: &out})
	if err != nil {
		t.Fatalf("Backup: %v", err)
	}
	if out.String() != "-- fake sql dump --" {
		t.Errorf("got %q, want %q", out.String(), "-- fake sql dump --")
	}
	if result.BytesWritten != int64(len(out.String())) {
		t.Errorf("BytesWritten = %d, want %d", result.BytesWritten, len(out.String()))
	}
}

func TestBackup_WrapsCommandFailure(t *testing.T) {
	writeFakeBinary(t, "mysqldump", "", "access denied", 1)

	_, backuper, _ := New(driver.ConnectionConfig{Host: "db", Port: 3306, User: "u", Password: "p", Database: "d"})
	_, err := backuper.Backup(context.Background(), driver.BackupOptions{Database: "d", Output: &bytes.Buffer{}})
	if err == nil {
		t.Fatal("expected an error")
	}
}

func TestRestore_FeedsInputToStdin(t *testing.T) {
	writeFakeBinary(t, "mysql", "", "", 0)

	_, _, restorer := New(driver.ConnectionConfig{Host: "db", Port: 3306, User: "u", Password: "p", Database: "d"})
	err := restorer.Restore(context.Background(), driver.RestoreOptions{Database: "d", Input: bytes.NewBufferString("INSERT INTO t VALUES (1);")})
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
}

func TestConnector_PingBeforeConnectErrors(t *testing.T) {
	connector, _, _ := New(driver.ConnectionConfig{})
	if err := connector.Ping(context.Background()); err == nil {
		t.Error("expected Ping before Connect to error")
	}
}

func TestCapabilities(t *testing.T) {
	_, backuper, restorer := New(driver.ConnectionConfig{})
	if !backuper.SupportsIncremental() {
		t.Error("expected SupportsIncremental() to be true")
	}
	if backuper.IncrementalBasis() != driver.BasisBinlog {
		t.Errorf("IncrementalBasis() = %v, want BasisBinlog", backuper.IncrementalBasis())
	}
	if !restorer.SupportsSelective() {
		t.Error("expected SupportsSelective() to be true")
	}
}

func TestParseBasis(t *testing.T) {
	file, pos, err := parseBasis("binlog.000003:157")
	if err != nil || file != "binlog.000003" || pos != 157 {
		t.Errorf("got %q, %d, %v", file, pos, err)
	}
	for _, bad := range []string{"", "binlog.000003", ":4", "binlog.000003:x"} {
		if _, _, err := parseBasis(bad); err == nil {
			t.Errorf("parseBasis(%q) should fail", bad)
		}
	}
}

func TestApplyIncrement_RejectsBadArchives(t *testing.T) {
	build := func(name string) *bytes.Buffer {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: 1, Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte("x"))
		_ = tw.Close()
		return &b
	}
	e := &Engine{}
	for _, name := range []string{"../escape", "a/b"} {
		if err := e.ApplyIncrement(context.Background(), driver.ApplyOptions{Input: build(name)}); err == nil {
			t.Errorf("entry %q should be rejected", name)
		}
	}
	if err := e.ApplyIncrement(context.Background(), driver.ApplyOptions{Input: build("binlog.000001")}); err == nil {
		t.Error("an archive without a manifest should be rejected")
	}
}
