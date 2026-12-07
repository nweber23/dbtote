package mongodb

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/bson"

	"github.com/nweber23/dbtote/internal/driver"
)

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

func TestBackup_StreamsArchiveOutput(t *testing.T) {
	writeFakeBinary(t, "mongodump", "-- fake bson archive --", "", 0)

	_, backuper, _ := New(driver.ConnectionConfig{Database: "d", Extra: map[string]string{"uri": "mongodb://localhost:27017"}})
	var out bytes.Buffer
	result, err := backuper.Backup(context.Background(), driver.BackupOptions{Database: "d", Output: &out})
	if err != nil {
		t.Fatalf("Backup: %v", err)
	}
	if out.String() != "-- fake bson archive --" {
		t.Errorf("got %q", out.String())
	}
	if result.BytesWritten != int64(len(out.String())) {
		t.Errorf("BytesWritten = %d, want %d", result.BytesWritten, len(out.String()))
	}
}

func TestBackup_WrapsCommandFailure(t *testing.T) {
	writeFakeBinary(t, "mongodump", "", "connection refused", 1)

	_, backuper, _ := New(driver.ConnectionConfig{Database: "d", Extra: map[string]string{"uri": "mongodb://localhost:27017"}})
	_, err := backuper.Backup(context.Background(), driver.BackupOptions{Database: "d", Output: &bytes.Buffer{}})
	if err == nil {
		t.Fatal("expected an error")
	}
}

func TestRestore_FeedsInputToStdin(t *testing.T) {
	writeFakeBinary(t, "mongorestore", "", "", 0)

	_, _, restorer := New(driver.ConnectionConfig{Database: "d", Extra: map[string]string{"uri": "mongodb://localhost:27017"}})
	err := restorer.Restore(context.Background(), driver.RestoreOptions{Database: "d", Input: bytes.NewBufferString("archive-bytes")})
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
	if backuper.IncrementalBasis() != driver.BasisOplog {
		t.Errorf("IncrementalBasis() = %v, want BasisOplog", backuper.IncrementalBasis())
	}
	if !restorer.SupportsSelective() {
		t.Error("expected SupportsSelective() to be true")
	}
}

func TestRestoreArgs(t *testing.T) {
	full := strings.Join(restoreArgs("c", driver.RestoreOptions{Database: "d"}), " ")
	if !strings.Contains(full, "--nsInclude=d.*") {
		t.Errorf("full restore args: %s", full)
	}
	sel := strings.Join(restoreArgs("c", driver.RestoreOptions{Database: "d", Tables: []string{"users", "orders"}}), " ")
	if !strings.Contains(sel, "--nsInclude=d.users --nsInclude=d.orders") || strings.Contains(sel, "d.*") {
		t.Errorf("selective restore args: %s", sel)
	}
}

func TestParseTS(t *testing.T) {
	ts, err := parseTS("1700000000:7")
	if err != nil || ts.T != 1700000000 || ts.I != 7 || formatTS(ts) != "1700000000:7" {
		t.Errorf("got %+v, %v", ts, err)
	}
	for _, bad := range []string{"", "12", "a:b", "1:", ":1"} {
		if _, err := parseTS(bad); err == nil {
			t.Errorf("parseTS(%q) should fail", bad)
		}
	}
}

func TestReadBSON(t *testing.T) {
	var buf bytes.Buffer
	for _, v := range []string{"a", "b"} {
		doc, _ := bson.Marshal(bson.D{{Key: "v", Value: v}})
		buf.Write(doc)
	}
	var got []string
	for {
		raw, err := readBSON(&buf)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, raw.Lookup("v").StringValue())
	}
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("got %v", got)
	}
	if _, err := readBSON(bytes.NewReader([]byte{0xff, 0xff, 0xff, 0x7f})); err == nil {
		t.Error("an absurd document size should be rejected")
	}
}
