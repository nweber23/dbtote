package cli

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/nweber23/dbtote/internal/backupjob"
	"github.com/nweber23/dbtote/internal/config"
)

func TestResolvePointInTime_PicksFullPlusIncrementals(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir) // keep the state DB out of the real config dir
	t.Setenv("XDG_CONFIG_HOME", dir)
	path, err := config.DefaultStateDBPath()
	if err != nil {
		t.Fatal(err)
	}
	state, err := backupjob.OpenStateDB(path)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	for i, r := range []struct{ name, typ string }{{"f", "full"}, {"i1", "incremental"}, {"i2", "incremental"}} {
		if err := state.RecordBackup(context.Background(), backupjob.BackupRecord{
			Filename: r.name, Target: "prod", Type: r.typ, Storage: "s", Timestamp: base.Add(time.Duration(i) * time.Hour), BasisPointer: "x",
		}); err != nil {
			t.Fatal(err)
		}
	}
	state.Close()

	until, names, err := resolvePointInTime(context.Background(), "prod", "", base.Add(90*time.Minute).Format(time.RFC3339))
	if err != nil || !reflect.DeepEqual(names, []string{"f", "i1"}) || until.IsZero() {
		t.Errorf("got %v, %v, %v", until, names, err)
	}
	if _, _, err := resolvePointInTime(context.Background(), "prod", "some-file", base.Format(time.RFC3339)); err == nil {
		t.Error("--from together with --point-in-time must be rejected")
	}
	if _, _, err := resolvePointInTime(context.Background(), "prod", "", "yesterday"); err == nil {
		t.Error("a non-RFC3339 time must be rejected")
	}
	if _, _, err := resolvePointInTime(context.Background(), "prod", "", base.Add(-time.Hour).Format(time.RFC3339)); err == nil {
		t.Error("a time before the first full backup must be rejected")
	}
}
