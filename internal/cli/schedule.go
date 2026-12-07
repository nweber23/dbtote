package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/nweber23/dbtote/internal/config"
	"github.com/nweber23/dbtote/internal/scheduler"
)

// loadSchedules returns the configured schedules plus the absolute config and
// executable paths that generated commands must embed.
func loadSchedules() (schedules []config.Schedule, exe, cfgPath string, err error) {
	path, err := resolveConfigPath()
	if err != nil {
		return nil, "", "", exitError{code: 2, err: err}
	}
	cfg, err := config.Load(path)
	if err != nil {
		return nil, "", "", exitError{code: 2, err: err}
	}
	if len(cfg.Schedules) == 0 {
		return nil, "", "", exitError{code: 2, err: fmt.Errorf("cli: config defines no schedules")}
	}
	if cfgPath, err = filepath.Abs(path); err != nil {
		return nil, "", "", exitError{code: 2, err: err}
	}
	if exe, err = os.Executable(); err != nil {
		return nil, "", "", exitError{code: 1, err: err}
	}
	return cfg.Schedules, exe, cfgPath, nil
}

func newScheduleCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "schedule", Short: "Generate crontab or systemd units from the config schedules"}
	cmd.AddCommand(newScheduleCrontabCommand(), newScheduleSystemdCommand())
	return cmd
}

func newScheduleCrontabCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "crontab",
		Short: "Print crontab lines for every schedule",
		RunE: func(cmd *cobra.Command, args []string) error {
			schedules, exe, cfgPath, err := loadSchedules()
			if err != nil {
				return err
			}
			out, err := scheduler.Crontab(schedules, exe, cfgPath)
			if err != nil {
				return exitError{code: 2, err: err}
			}
			fmt.Fprint(cmd.OutOrStdout(), out)
			return nil
		},
	}
}

func newScheduleSystemdCommand() *cobra.Command {
	var dir string
	cmd := &cobra.Command{
		Use:   "systemd",
		Short: "Write a systemd .service and .timer file for every schedule",
		RunE: func(cmd *cobra.Command, args []string) error {
			schedules, exe, cfgPath, err := loadSchedules()
			if err != nil {
				return err
			}
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return exitError{code: 1, err: err}
			}
			for _, s := range schedules {
				service, timer, err := scheduler.SystemdUnits(s, exe, cfgPath)
				if err != nil {
					return exitError{code: 2, err: err}
				}
				base := filepath.Join(dir, "dbtote-"+s.ID)
				for ext, body := range map[string]string{".service": service, ".timer": timer} {
					if err := os.WriteFile(base+ext, []byte(body), 0o644); err != nil {
						return exitError{code: 1, err: err}
					}
					fmt.Fprintln(cmd.OutOrStdout(), base+ext)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&dir, "dir", ".", "Directory to write the unit files into")
	return cmd
}
