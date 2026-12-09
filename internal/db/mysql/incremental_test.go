package mysql

import (
	"archive/tar"
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/nweber23/dbtote/internal/driver"
)

func buildTar(t *testing.T, files map[string]string, order ...string) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, name := range order {
		if err := writeTarFile(tw, name, strings.NewReader(files[name]), int64(len(files[name]))); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf
}

func TestWriteTarFile_RoundTrips(t *testing.T) {
	buf := buildTar(t, map[string]string{"mysql-bin.000001": "log bytes"}, "mysql-bin.000001")
	tr := tar.NewReader(buf)
	hdr, err := tr.Next()
	if err != nil || hdr.Name != "mysql-bin.000001" || hdr.Size != 9 {
		t.Fatalf("header = %+v, %v", hdr, err)
	}
}

func TestIncrementalBackup_Guards(t *testing.T) {
	if _, err := (&Engine{}).incrementalBackup(context.Background(), driver.BackupOptions{Since: "f:4"}); err == nil || !strings.Contains(err.Error(), "dump: native") {
		t.Errorf("without native: err = %v", err)
	}
	e := &Engine{}
	e.cfg.Extra = map[string]string{"dump": "native"}
	if _, err := e.incrementalBackup(context.Background(), driver.BackupOptions{Since: "f:4"}); err == nil || !strings.Contains(err.Error(), "before Connect") {
		t.Errorf("before Connect: err = %v", err)
	}
}
