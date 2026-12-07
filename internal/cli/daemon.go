package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/nweber23/dbtote/internal/config"
	"github.com/nweber23/dbtote/internal/logging"
	"github.com/nweber23/dbtote/internal/scheduler"
)

func newDaemonCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "daemon",
		Short: "Run the configured schedules in-process until interrupted",
		RunE: func(cmd *cobra.Command, args []string) error {
			level, err := logging.ParseLevel(logLevel)
			if err != nil {
				return exitError{code: 2, err: err}
			}
			logger := logging.New(logFormat, level, cmd.OutOrStdout())

			schedules, exe, cfgPath, err := loadSchedules()
			if err != nil {
				return err
			}

			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			// Each run is a child `dbtote backup` so a failing job cannot take the daemon
			// down; the child is not tied to ctx, so shutdown lets a running backup finish.
			run := func(_ context.Context, s config.Schedule) error {
				typ := s.Type
				if typ == "" {
					typ = "full"
				}
				c := exec.Command(exe, "--config", cfgPath, "backup", "--target", s.Target, "--type", typ)
				c.Stdout, c.Stderr = cmd.OutOrStdout(), cmd.ErrOrStderr()
				return c.Run()
			}
			logger.Info("daemon started", "schedules", len(schedules))
			if err := scheduler.Daemon(ctx, schedules, run, logger); err != nil {
				return exitError{code: 2, err: fmt.Errorf("cli: %w", err)}
			}
			logger.Info("daemon stopped")
			return nil
		},
	}
}
