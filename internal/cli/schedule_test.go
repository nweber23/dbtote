package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const scheduleConfig = `version: 1
defaults:
  storage: local
storage:
  local:
    type: local
    path: /tmp/backups
targets:
  prod:
    engine: mysql
    host: h
    user: u
    database: d
schedules:
  - id: nightly
    target: prod
    cron: "0 2 * * *"
`

func writeScheduleConfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(scheduleConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestScheduleCrontab(t *testing.T) {
	cfg := writeScheduleConfig(t)
	root := NewRootCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"--config", cfg, "schedule", "crontab"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "0 2 * * *") || !strings.Contains(out.String(), `backup --target "prod" --type full`) {
		t.Errorf("unexpected output: %q", out.String())
	}
}

func TestScheduleSystemd(t *testing.T) {
	cfg := writeScheduleConfig(t)
	dir := t.TempDir()
	root := NewRootCommand()
	root.SetOut(&bytes.Buffer{})
	root.SetArgs([]string{"--config", cfg, "schedule", "systemd", "--dir", dir})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"dbtote-nightly.service", "dbtote-nightly.timer"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("missing %s: %v", f, err)
		}
	}
}
