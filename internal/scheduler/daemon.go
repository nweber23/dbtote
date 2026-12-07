package scheduler

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/robfig/cron/v3"

	"github.com/nweber23/dbtote/internal/config"
)

// RunFunc executes one scheduled backup.
type RunFunc func(ctx context.Context, s config.Schedule) error

// Daemon runs each schedule on its cron expression until ctx is cancelled.
// A run that is still going when its next tick fires is skipped, and
// shutdown waits for running backups to finish.
func Daemon(ctx context.Context, schedules []config.Schedule, run RunFunc, logger *slog.Logger) error {
	c := cron.New(cron.WithChain(cron.SkipIfStillRunning(cron.DiscardLogger)))
	for _, s := range schedules {
		if err := checkSupported(s); err != nil {
			return err
		}
		if _, err := c.AddFunc(s.Cron, func() {
			logger.Info("scheduled backup starting", "schedule", s.ID, "target", s.Target)
			if err := run(ctx, s); err != nil {
				logger.Error("scheduled backup failed", "schedule", s.ID, "target", s.Target, "error", err)
				return
			}
			logger.Info("scheduled backup finished", "schedule", s.ID, "target", s.Target)
		}); err != nil {
			return fmt.Errorf("scheduler: schedule %q: %w", s.ID, err)
		}
	}
	c.Start()
	<-ctx.Done()
	<-c.Stop().Done()
	return nil
}
