package cli

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nweber23/dbtote/internal/config"
	"github.com/nweber23/dbtote/internal/secrets"
)

func newConfigCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "config", Short: "Validate or initialize the dbtote config file"}
	cmd.AddCommand(newConfigValidateCommand(), newConfigInitCommand())
	return cmd
}

func resolveConfigPath() (string, error) {
	if cfgFile != "" {
		return cfgFile, nil
	}
	return config.DefaultPath()
}

func newConfigValidateCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "validate",
		Short: "Validate schema, storage references, age keys, cron expressions, and credential resolvability",
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := resolveConfigPath()
			if err != nil {
				return exitError{code: 2, err: err}
			}
			cfg, err := config.Load(path)
			if err != nil {
				return exitError{code: 2, err: err}
			}
			if err := cfg.Validate(); err != nil {
				return exitError{code: 2, err: err}
			}
			if err := cfg.ValidateCredentials(cmd.Context(), secrets.NewKeyringStore()); err != nil {
				return exitError{code: 2, err: err}
			}
			fmt.Fprintf(cmd.OutOrStdout(), "config %q is valid\n", path)
			return nil
		},
	}
}

func newConfigInitCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Write a starter config.yaml",
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := resolveConfigPath()
			if err != nil {
				return exitError{code: 2, err: err}
			}

			in := bufio.NewReader(cmd.InOrStdin())
			out := cmd.OutOrStdout()
			storagePath := prompt(in, out, "Local backup storage path", "/var/backups/dbtote")
			targets := "targets: {}\n"
			if strings.EqualFold(prompt(in, out, "Add a database target now? (y/N)", "n"), "y") {
				targets = promptTarget(in, out)
			}

			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return exitError{code: 1, err: fmt.Errorf("cli: create config directory: %w", err)}
			}
			contents := fmt.Sprintf(starterTemplate, storagePath) + targets
			if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
				return exitError{code: 1, err: fmt.Errorf("cli: write config: %w", err)}
			}

			fmt.Fprintf(cmd.OutOrStdout(), "wrote %s\n", path)
			return nil
		},
	}
}

// prompt asks one question and returns the trimmed answer, or def if it is empty.
func prompt(in *bufio.Reader, out io.Writer, label, def string) string {
	fmt.Fprintf(out, "%s [%s]: ", label, def)
	line, _ := in.ReadString('\n')
	if line = strings.TrimSpace(line); line != "" {
		return line
	}
	return def
}

// promptTarget asks for one database target and returns its "targets:" block.
func promptTarget(in *bufio.Reader, out io.Writer) string {
	name := prompt(in, out, "Target name", "prod")
	engine := prompt(in, out, "Engine (mysql, postgres, sqlite, mongodb)", "mysql")
	var b strings.Builder
	fmt.Fprintf(&b, "targets:\n  %s:\n    engine: %s\n", name, engine)
	switch engine {
	case "sqlite":
		fmt.Fprintf(&b, "    path: %s\n", prompt(in, out, "Path to the .db file", "/var/lib/app/app.db"))
	case "mongodb":
		fmt.Fprintf(&b, "    uri_env: %s\n    database: %s\n", prompt(in, out, "Env var holding the connection URI", "MONGODB_URI"), prompt(in, out, "Database", "app"))
	default:
		port := "3306"
		if engine == "postgres" {
			port = "5432"
		}
		fmt.Fprintf(&b, "    host: %s\n    port: %s\n    user: %s\n    database: %s\n",
			prompt(in, out, "Host", "localhost"), prompt(in, out, "Port", port), prompt(in, out, "User", "backup_svc"), prompt(in, out, "Database", "app"))
	}
	b.WriteString("    storage: local-main\n")
	return b.String()
}

const starterTemplate = `version: 1

defaults:
  compress: gzip
  encrypt: false
  storage: local-main
  retention:
    keep_last: 7
    keep_days: 30

storage:
  local-main:
    type: local
    path: %s

# More targets, e.g.:
# targets:
#   prod-mysql:
#     engine: mysql
#     host: db1.internal
#     port: 3306
#     user: backup_svc
#     database: app_production
#     storage: local-main
`
