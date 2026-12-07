package scheduler

import (
	"fmt"
	"strings"

	"github.com/nweber23/dbtote/internal/config"
)

var weekdays = []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}

// onCalendar converts a 5-field cron expression to a systemd OnCalendar value.
// Lists, ranges and steps carry over unchanged; the one gap is a cron
// expression restricting both day-of-month and day-of-week, which cron ORs
// and systemd ANDs, so it is rejected rather than silently changed.
func onCalendar(cron string) (string, error) {
	f := strings.Fields(cron)
	if len(f) != 5 {
		return "", fmt.Errorf("cron %q: want 5 fields", cron)
	}
	min, hour, dom, mon, dow := f[0], f[1], f[2], f[3], f[4]
	if dom != "*" && dow != "*" {
		return "", fmt.Errorf("cron %q: systemd cannot express both day-of-month and day-of-week", cron)
	}
	day := ""
	if dow != "*" {
		parts := strings.Split(dow, ",")
		for i, p := range parts {
			ends := strings.Split(p, "-")
			for j, e := range ends {
				var n int
				if _, err := fmt.Sscanf(e, "%d", &n); err != nil || n < 0 || n > 7 {
					return "", fmt.Errorf("cron %q: unsupported day-of-week %q", cron, dow)
				}
				ends[j] = weekdays[n%7]
			}
			parts[i] = strings.Join(ends, "..")
		}
		day = strings.Join(parts, ",") + " "
	}
	return fmt.Sprintf("%s*-%s-%s %s:%s:00", day, mon, dom, hour, min), nil
}

// SystemdUnits returns the .service and .timer file contents for a schedule.
func SystemdUnits(s config.Schedule, exe, cfgPath string) (service, timer string, err error) {
	if err := checkSupported(s); err != nil {
		return "", "", err
	}
	cal, err := onCalendar(s.Cron)
	if err != nil {
		return "", "", err
	}
	service = fmt.Sprintf("[Unit]\nDescription=dbtote backup %s\n\n[Service]\nType=oneshot\nExecStart=%s\n", s.ID, command(exe, cfgPath, s.Target))
	timer = fmt.Sprintf("[Unit]\nDescription=dbtote schedule %s\n\n[Timer]\nOnCalendar=%s\nPersistent=true\n\n[Install]\nWantedBy=timers.target\n", s.ID, cal)
	return service, timer, nil
}
