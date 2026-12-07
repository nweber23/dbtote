// Package scheduler turns config schedules into crontab lines, systemd
// units, or an in-process cron loop.
package scheduler

import (
	"fmt"
	"strings"

	"github.com/nweber23/dbtote/internal/config"
)

// command returns the shell command that runs one scheduled backup.
func command(exe, cfgPath, target string) string {
	return fmt.Sprintf("%q --config %q backup --target %q", exe, cfgPath, target)
}

// checkSupported rejects schedule types that Phase 6 cannot run yet.
func checkSupported(s config.Schedule) error {
	if s.Type != "" && s.Type != "full" {
		return fmt.Errorf("schedule %q: type %q is not supported (only full)", s.ID, s.Type)
	}
	return nil
}

// Crontab renders one crontab line per schedule.
func Crontab(schedules []config.Schedule, exe, cfgPath string) (string, error) {
	var b strings.Builder
	for _, s := range schedules {
		if err := checkSupported(s); err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "# dbtote schedule %s\n%s %s\n", s.ID, s.Cron, command(exe, cfgPath, s.Target))
	}
	return b.String(), nil
}
