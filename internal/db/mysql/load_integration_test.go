//go:build integration

package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"

	"github.com/nweber23/dbtote/internal/driver"
)

// TestMySQLNativeLoad dumps and restores a large table to check throughput
// and that memory stays flat (the dump must stream). It only runs when
// DBTOTE_LOAD_ROWS is set, e.g. DBTOTE_LOAD_ROWS=2000000 make loadtest.
func TestMySQLNativeLoad(t *testing.T) {
	rows, _ := strconv.Atoi(os.Getenv("DBTOTE_LOAD_ROWS"))
	if rows == 0 {
		t.Skip("set DBTOTE_LOAD_ROWS to run the load test")
	}
	ctx := context.Background()
	container, err := tcmysql.Run(ctx, "mysql:8",
		tcmysql.WithDatabase("dbtote_load"), tcmysql.WithUsername("root"), tcmysql.WithPassword("test-password"))
	if err != nil {
		t.Fatalf("start mysql container: %v", err)
	}
	defer container.Terminate(ctx)
	host, _ := container.Host(ctx)
	port, _ := container.MappedPort(ctx, "3306/tcp")
	cfg := driver.ConnectionConfig{Host: host, Port: int(port.Num()), User: "root", Password: "test-password", Database: "dbtote_load", Extra: map[string]string{"dump": "native"}}

	db, err := sql.Open("mysql", fmt.Sprintf("root:test-password@tcp(%s:%d)/dbtote_load", cfg.Host, cfg.Port))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"CREATE TABLE big (id INT PRIMARY KEY, name VARCHAR(64), payload VARCHAR(200), made DATETIME)",
		fmt.Sprintf("SET SESSION cte_max_recursion_depth = %d", rows+10),
		fmt.Sprintf("INSERT INTO big WITH RECURSIVE seq AS (SELECT 1 AS n UNION ALL SELECT n + 1 FROM seq WHERE n < %d) SELECT n, CONCAT('name-', n), REPEAT('x', 150), NOW() FROM seq", rows),
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatalf("seed %q: %v", q, err)
		}
	}
	conn.Close()

	_, backuper, restorer := New(cfg)
	c := backuper.(driver.Connector)
	if err := c.Connect(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	var peak atomic.Uint64
	stop := make(chan struct{})
	go func() {
		var m runtime.MemStats
		for {
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond):
				runtime.ReadMemStats(&m)
				if m.HeapInuse > peak.Load() {
					peak.Store(m.HeapInuse)
				}
			}
		}
	}()

	dump, err := os.Create(filepath.Join(t.TempDir(), "load.sql"))
	if err != nil {
		t.Fatal(err)
	}
	defer dump.Close()
	start := time.Now()
	res, err := backuper.Backup(ctx, driver.BackupOptions{Database: cfg.Database, Output: dump})
	if err != nil {
		t.Fatalf("Backup: %v", err)
	}
	dumpTime := time.Since(start)
	t.Logf("dump:    %d rows, %.1f MB in %s (%.1f MB/s)", rows, float64(res.BytesWritten)/1e6, dumpTime.Round(time.Millisecond), float64(res.BytesWritten)/1e6/dumpTime.Seconds())

	if _, err := db.Exec("DROP TABLE big"); err != nil {
		t.Fatal(err)
	}
	if _, err := dump.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	start = time.Now()
	if err := restorer.Restore(ctx, driver.RestoreOptions{Database: cfg.Database, Input: dump}); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	restoreTime := time.Since(start)
	close(stop)
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM big").Scan(&n); err != nil || n != rows {
		t.Fatalf("restored %d rows, want %d (%v)", n, rows, err)
	}
	t.Logf("restore: %d rows in %s (%.0f rows/s)", rows, restoreTime.Round(time.Millisecond), float64(rows)/restoreTime.Seconds())
	t.Logf("peak heap in use: %.1f MB for a %.1f MB dump", float64(peak.Load())/1e6, float64(res.BytesWritten)/1e6)
}
