// Package scheduler turns config schedules into crontab lines, systemd
// units, or an in-process cron loop.
package scheduler

import (
	"fmt"
	"strings"

	"github.com/nweber23/dbtote/internal/config"
)

// command returns the shell command that runs one scheduled backup.
func command(exe, cfgPath string, s config.Schedule) string {
	typ := s.Type
	if typ == "" {
		typ = "full"
	}
	return fmt.Sprintf("%q --config %q backup --target %q --type %s", exe, cfgPath, s.Target, typ)
}

// checkSupported rejects schedules with an unknown backup type.
func checkSupported(s config.Schedule) error {
	switch s.Type {
	case "", "full", "incremental", "differential":
		return nil
	}
	return fmt.Errorf("schedule %q: type %q must be full, incremental or differential", s.ID, s.Type)
}

// Crontab renders one crontab line per schedule.
func Crontab(schedules []config.Schedule, exe, cfgPath string) (string, error) {
	var b strings.Builder
	for _, s := range schedules {
		if err := checkSupported(s); err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "# dbtote schedule %s\n%s %s\n", s.ID, s.Cron, command(exe, cfgPath, s))
	}
	return b.String(), nil
}
