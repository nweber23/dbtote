package scheduler

import (
	"strings"
	"testing"

	"github.com/nweber23/dbtote/internal/config"
)

func TestOnCalendar(t *testing.T) {
	tests := []struct{ cron, want string }{
		{"0 2 * * *", "*-*-* 2:0:00"},
		{"*/15 * * * *", "*-*-* *:*/15:00"},
		{"30 3 * * 1-5", "Mon..Fri *-*-* 3:30:00"},
		{"0 0 1 * *", "*-*-1 0:0:00"},
		{"0 4 * * 0,6", "Sun,Sat *-*-* 4:0:00"},
	}
	for _, tc := range tests {
		got, err := onCalendar(tc.cron)
		if err != nil || got != tc.want {
			t.Errorf("onCalendar(%q) = %q, %v; want %q", tc.cron, got, err, tc.want)
		}
	}
}

func TestOnCalendar_RejectsDomAndDow(t *testing.T) {
	if _, err := onCalendar("0 0 1 * 1"); err == nil {
		t.Error("expected error when both dom and dow are set")
	}
}

func TestSystemdUnits(t *testing.T) {
	svc, timer, err := SystemdUnits(config.Schedule{ID: "n", Target: "prod", Cron: "0 2 * * *"}, "dbtote", "c.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(svc, `backup --target "prod" --type full`) || !strings.Contains(timer, "OnCalendar=*-*-* 2:0:00") {
		t.Errorf("unexpected units:\n%s\n%s", svc, timer)
	}
}
