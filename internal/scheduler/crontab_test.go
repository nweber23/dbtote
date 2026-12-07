package scheduler

import (
	"strings"
	"testing"

	"github.com/nweber23/dbtote/internal/config"
)

func TestCrontab(t *testing.T) {
	out, err := Crontab([]config.Schedule{{ID: "nightly", Target: "prod", Cron: "0 2 * * *"}}, "/usr/bin/dbtote", "/etc/dbtote.yaml")
	if err != nil {
		t.Fatal(err)
	}
	want := `0 2 * * * "/usr/bin/dbtote" --config "/etc/dbtote.yaml" backup --target "prod" --type full`
	if !strings.Contains(out, want) {
		t.Errorf("got %q, want it to contain %q", out, want)
	}
}

func TestCrontab_PassesBackupType(t *testing.T) {
	out, err := Crontab([]config.Schedule{{ID: "x", Target: "p", Cron: "0 * * * *", Type: "incremental"}}, "dbtote", "c.yaml")
	if err != nil || !strings.Contains(out, "--type incremental") {
		t.Errorf("got %q, %v", out, err)
	}
}

func TestCrontab_RejectsUnknownType(t *testing.T) {
	_, err := Crontab([]config.Schedule{{ID: "x", Target: "p", Cron: "* * * * *", Type: "weekly"}}, "dbtote", "c.yaml")
	if err == nil {
		t.Error("expected error for unknown type")
	}
}
