package postgres

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/url"
	"os/exec"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/nweber23/dbtote/internal/driver"
)

func init() {
	driver.Register("postgres", New)
}

type Engine struct {
	cfg driver.ConnectionConfig
	db  *sql.DB
}

func New(cfg driver.ConnectionConfig) (driver.Connector, driver.Backuper, driver.Restorer) {
	e := &Engine{cfg: cfg}
	return e, e, e
}

func (e *Engine) dsn(cfg driver.ConnectionConfig) string {
	u := &url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(cfg.User, cfg.Password),
		Host:   fmt.Sprintf("%s:%d", cfg.Host, cfg.Port),
		Path:   "/" + cfg.Database,
	}
	sslmode := cfg.Extra["sslmode"]
	if sslmode == "" {
		sslmode = "disable"
	}
	q := url.Values{"sslmode": {sslmode}}
	u.RawQuery = q.Encode()
	return u.String()
}

func (e *Engine) Connect(ctx context.Context, cfg driver.ConnectionConfig) error {
	e.cfg = cfg
	db, err := sql.Open("pgx", e.dsn(cfg))
	if err != nil {
		return fmt.Errorf("postgres: open: %w", err)
	}
	e.db = db
	return nil
}

func (e *Engine) Ping(ctx context.Context) error {
	if e.db == nil {
		return fmt.Errorf("postgres: Ping called before Connect")
	}
	return e.db.PingContext(ctx)
}

func (e *Engine) Close() error {
	if e.db == nil {
		return nil
	}
	return e.db.Close()
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func (e *Engine) Backup(ctx context.Context, opts driver.BackupOptions) (driver.BackupResult, error) {
	if e.native() {
		return e.nativeBackup(ctx, opts)
	}
	cmd := exec.CommandContext(ctx, "pg_dump",
		"--host="+e.cfg.Host,
		fmt.Sprintf("--port=%d", e.cfg.Port),
		"--username="+e.cfg.User,
		"--format=custom",
		opts.Database,
	)
	cmd.Env = append(cmd.Env, "PGPASSWORD="+e.cfg.Password)

	counting := &countingWriter{w: opts.Output}
	cmd.Stdout = counting
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return driver.BackupResult{}, fmt.Errorf("pg_dump: %w: %s", err, stderr.String())
	}
	return driver.BackupResult{BytesWritten: counting.n}, nil
}

// Incremental backups would mean WAL archiving on top of a physical base
// backup, restored into a data directory while the server is down. That
// cannot be replayed into a running database the way dbtote restores, so
// Postgres is full-backup-only.
func (e *Engine) SupportsIncremental() bool  { return false }
func (e *Engine) SupportsDifferential() bool { return false }
func (e *Engine) IncrementalBasis() driver.IncrementalBasisKind {
	return driver.BasisNone
}

func restoreArgs(cfg driver.ConnectionConfig, opts driver.RestoreOptions) []string {
	args := []string{
		"--host=" + cfg.Host,
		fmt.Sprintf("--port=%d", cfg.Port),
		"--username=" + cfg.User,
		"--dbname=" + opts.Database,
		"--clean",
		"--if-exists",
	}
	for _, t := range opts.Tables {
		args = append(args, "--table="+t)
	}
	return args
}

func (e *Engine) Restore(ctx context.Context, opts driver.RestoreOptions) error {
	if e.native() {
		return e.nativeRestore(ctx, opts)
	}
	cmd := exec.CommandContext(ctx, "pg_restore", restoreArgs(e.cfg, opts)...)
	cmd.Env = append(cmd.Env, "PGPASSWORD="+e.cfg.Password)
	cmd.Stdin = opts.Input
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("pg_restore: %w: %s", err, stderr.String())
	}
	return nil
}

func (e *Engine) SupportsSelective() bool { return true }
