package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/nweber23/dbtote/internal/backupjob"
	"github.com/nweber23/dbtote/internal/compress"
	"github.com/nweber23/dbtote/internal/config"
	"github.com/nweber23/dbtote/internal/crypto"
	"github.com/nweber23/dbtote/internal/driver"
	"github.com/nweber23/dbtote/internal/secrets"
	"github.com/nweber23/dbtote/internal/storage"
)

// unwrapPipeline reverses the backup pipeline based on filename.ext chain:
// strip and decrypt ".age" first, then strip and gunzip ".gz" — the exact
// inverse of the order backupjob.Run applies them.
func unwrapPipeline(r io.Reader, filename, decryptKeyPath string) (io.Reader, error) {
	name := filename
	if strings.HasSuffix(name, ".age") {
		identity, err := loadIdentity(decryptKeyPath)
		if err != nil {
			return nil, err
		}
		decrypted, err := crypto.NewDecryptReader(r, identity)
		if err != nil {
			return nil, fmt.Errorf("cli: decrypt: %w", err)
		}
		r = decrypted
		name = strings.TrimSuffix(name, ".age")
	}
	if strings.HasSuffix(name, ".gz") {
		gr, err := compress.NewReader("gzip", r)
		if err != nil {
			return nil, fmt.Errorf("cli: decompress: %w", err)
		}
		r = gr
	}
	return r, nil
}

func loadIdentity(path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("cli: --decrypt-key is required to restore an encrypted backup")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("cli: read identity file %q: %w", path, err)
	}
	return strings.TrimSpace(string(b)), nil
}

// openBackup opens a local backup file, or, if no such file exists and the
// target has a configured storage backend, fetches the named backup from it.
func openBackup(ctx context.Context, spec *config.StorageSpec, from string) (io.ReadCloser, error) {
	f, err := os.Open(from)
	if err == nil || spec == nil || !os.IsNotExist(err) {
		if err != nil {
			err = fmt.Errorf("cli: open backup file %q: %w", from, err)
		}
		return f, err
	}
	factory, ok := storage.Get(spec.Type)
	if !ok {
		return nil, fmt.Errorf("cli: unknown storage type %q", spec.Type)
	}
	backend, err := factory(spec.Map())
	if err != nil {
		return nil, err
	}
	return backend.Retrieve(ctx, from)
}

// resolvePointInTime finds the backup chain that reaches the requested time.
func resolvePointInTime(ctx context.Context, target, from, pointInTime string) (time.Time, []string, error) {
	if from != "" {
		return time.Time{}, nil, fmt.Errorf("cli: use either --from or --point-in-time, not both")
	}
	until, err := time.Parse(time.RFC3339, pointInTime)
	if err != nil {
		return time.Time{}, nil, fmt.Errorf("cli: --point-in-time must be RFC3339, e.g. 2026-09-22T14:30:00Z: %w", err)
	}
	statePath, err := config.DefaultStateDBPath()
	if err != nil {
		return time.Time{}, nil, err
	}
	state, err := backupjob.OpenStateDB(statePath)
	if err != nil {
		return time.Time{}, nil, err
	}
	defer state.Close()
	records, err := state.ListBackups(ctx, backupjob.ListFilter{Target: target})
	if err != nil {
		return time.Time{}, nil, err
	}
	chain, err := backupjob.ResolveChain(records, until)
	if err != nil {
		return time.Time{}, nil, err
	}
	names := make([]string, len(chain))
	for i, r := range chain {
		names[i] = r.Filename
	}
	return until, names, nil
}

// restoreFile restores one backup file: the first of a chain as a full
// restore, the rest as incrementals replayed up to `until`.
func restoreFile(ctx context.Context, rt resolvedTarget, restorer driver.Restorer, name, decryptKey string, first bool, tables []string, until time.Time) error {
	f, err := openBackup(ctx, rt.Storage, name)
	if err != nil {
		return err
	}
	defer f.Close()
	reader, err := unwrapPipeline(f, name, decryptKey)
	if err != nil {
		return err
	}
	if first {
		return restorer.Restore(ctx, driver.RestoreOptions{Database: rt.Connection.Database, Input: reader, Tables: tables})
	}
	applier, ok := restorer.(driver.IncrementalApplier)
	if !ok {
		return fmt.Errorf("cli: engine %q cannot replay incremental backups", rt.Engine)
	}
	return applier.ApplyIncrement(ctx, driver.ApplyOptions{Database: rt.Connection.Database, Input: reader, Until: until})
}

func newRestoreCommand() *cobra.Command {
	var (
		target      string
		from        string
		host        string
		port        int
		user        string
		database    string
		passwordEnv string
		decryptKey  string
		tables      []string
		pointInTime string
		yes         bool
	)

	cmd := &cobra.Command{
		Use:   "restore",
		Short: "Restore a target from a backup file",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()

			if !yes {
				return exitError{code: 2, err: fmt.Errorf("cli: restore is destructive; re-run with --yes to proceed")}
			}

			rt := resolveTarget(cmd, target, host, user, database, port, passwordEnv, "", "")
			switch rt.Engine {
			case "sqlite":
				if rt.Connection.Database == "" {
					return exitError{code: 2, err: fmt.Errorf("cli: sqlite targets need --database (the .db file path) or a configured target")}
				}
			case "mongodb":
				if rt.Connection.Database == "" || rt.Connection.Extra["uri"] == "" {
					return exitError{code: 2, err: fmt.Errorf("cli: mongodb targets need --database and a configured uri_env, or a configured target")}
				}
			default:
				if rt.Connection.Host == "" || rt.Connection.User == "" || rt.Connection.Database == "" {
					return exitError{code: 2, err: fmt.Errorf("cli: --host, --user, and --database are required unless --target resolves them from config")}
				}
			}

			needsPassword := rt.Engine != "sqlite" && rt.Engine != "mongodb"
			var password string
			if needsPassword {
				var err error
				password, err = secrets.ResolvePassword(ctx, secrets.NewKeyringStore(), secrets.ResolveOptions{
					EnvVarName: rt.PasswordEnv,
					KeyringKey: target,
					Prompt:     promptForPassword,
				})
				if err != nil {
					return exitError{code: 2, err: err}
				}
			}
			rt.Connection.Password = password

			files := []string{from}
			var until time.Time
			if pointInTime != "" {
				var err error
				if until, files, err = resolvePointInTime(ctx, target, from, pointInTime); err != nil {
					return exitError{code: 2, err: err}
				}
			} else if from == "" {
				return exitError{code: 2, err: fmt.Errorf("cli: --from or --point-in-time is required")}
			}

			factory, ok := driver.Get(rt.Engine)
			if !ok {
				return exitError{code: 2, err: fmt.Errorf("cli: unknown engine %q", rt.Engine)}
			}
			conn, _, restorer := factory(rt.Connection)
			if len(tables) > 0 && !restorer.SupportsSelective() {
				return exitError{code: 2, err: fmt.Errorf("cli: engine %q does not support --table", rt.Engine)}
			}

			if err := conn.Connect(ctx, rt.Connection); err != nil {
				return exitError{code: 3, err: err}
			}
			defer conn.Close()
			if err := conn.Ping(ctx); err != nil {
				return exitError{code: 3, err: err}
			}

			for i, name := range files {
				if err := restoreFile(ctx, rt, restorer, name, decryptKey, i == 0, tables, until); err != nil {
					return exitError{code: 1, err: err}
				}
				fmt.Fprintln(cmd.OutOrStdout(), "restored", name)
			}

			from = files[len(files)-1]
			fmt.Fprintf(cmd.OutOrStdout(), "restore complete: %s\n", from)
			return nil
		},
	}

	cmd.Flags().StringVar(&target, "target", "", "Target to restore into (required)")
	cmd.Flags().StringVar(&from, "from", "", "Path to the backup file, or its name in the target's configured storage (required unless --point-in-time is given)")
	cmd.Flags().StringVar(&host, "host", "", "Database host")
	cmd.Flags().IntVar(&port, "port", 3306, "Database port")
	cmd.Flags().StringVar(&user, "user", "", "Database user")
	cmd.Flags().StringVar(&database, "database", "", "Database name")
	cmd.Flags().StringVar(&passwordEnv, "password-env", "", "Env var to read the password from instead of the keyring")
	cmd.Flags().StringVar(&pointInTime, "point-in-time", "", "Restore to this RFC3339 time: the newest full backup before it plus the incremental backups after (needs the state index)")
	cmd.Flags().StringVar(&decryptKey, "decrypt-key", "", "Path to an age private key file")
	cmd.Flags().StringSliceVar(&tables, "table", nil, "Restore only this table/collection (repeatable)")
	cmd.Flags().BoolVar(&yes, "yes", false, "Skip the destructive-restore confirmation")
	mustMarkFlagRequired(cmd, "target")

	return cmd
}
