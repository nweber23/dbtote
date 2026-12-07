package driver

import (
	"context"
	"io"
	"time"
)

// IncrementalBasisKind names what an incremental backup for a given engine is anchored to.
type IncrementalBasisKind int

const (
	BasisNone IncrementalBasisKind = iota
	BasisBinlog
	BasisWAL
	BasisOplog
)

func (k IncrementalBasisKind) String() string {
	switch k {
	case BasisBinlog:
		return "binlog"
	case BasisWAL:
		return "wal"
	case BasisOplog:
		return "oplog"
	default:
		return "none"
	}
}

type ConnectionConfig struct {
	Host     string
	Port     int
	User     string
	Password string
	Database string
	Extra    map[string]string
}

type Connector interface {
	Connect(ctx context.Context, cfg ConnectionConfig) error
	Ping(ctx context.Context) error
	Close() error
}

type BackupOptions struct {
	Database string
	Output   io.Writer
	Type     string // "" or "full"; "incremental" or "differential" capture changes since Since
	Since    string // the basis pointer to capture changes after (incremental/differential only)
}

type BackupResult struct {
	BytesWritten int64
	Basis        string // engine-specific position this backup reached; "" if it cannot anchor an incremental
}

type Backuper interface {
	Backup(ctx context.Context, opts BackupOptions) (BackupResult, error)
	SupportsIncremental() bool
	SupportsDifferential() bool
	IncrementalBasis() IncrementalBasisKind
}

type RestoreOptions struct {
	Database string
	Input    io.Reader
	Tables   []string // restore only these tables/collections; empty means everything
}

// ApplyOptions describes replaying one incremental backup onto a restored database.
type ApplyOptions struct {
	Database string
	Input    io.Reader
	Until    time.Time // stop at this point in time; zero means apply everything
}

// IncrementalApplier is implemented by engines whose incremental backups can be replayed.
type IncrementalApplier interface {
	ApplyIncrement(ctx context.Context, opts ApplyOptions) error
}

type Restorer interface {
	Restore(ctx context.Context, opts RestoreOptions) error
	SupportsSelective() bool
}
