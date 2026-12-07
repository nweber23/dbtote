//go:build integration

package mysql

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"

	"github.com/nweber23/dbtote/internal/driver"
)

func TestMySQLBackupRestoreRoundTrip_RealServer(t *testing.T) {
	ctx := context.Background()

	container, err := tcmysql.Run(ctx, "mysql:8",
		tcmysql.WithDatabase("dbtote_it"),
		tcmysql.WithUsername("root"),
		tcmysql.WithPassword("test-password"),
	)
	if err != nil {
		t.Fatalf("start mysql container: %v", err)
	}
	defer container.Terminate(ctx)

	host, err := container.Host(ctx)
	if err != nil {
		t.Fatalf("container host: %v", err)
	}
	port, err := container.MappedPort(ctx, "3306/tcp")
	if err != nil {
		t.Fatalf("mapped port: %v", err)
	}

	cfg := driver.ConnectionConfig{
		Host:     host,
		Port:     int(port.Num()),
		User:     "root",
		Password: "test-password",
		Database: "dbtote_it",
	}

	// Seed a table directly via database/sql so the test has a known
	// row count to verify after restore.
	dsn := fmt.Sprintf("%s:%s@tcp(%s:%d)/%s", cfg.User, cfg.Password, cfg.Host, cfg.Port, cfg.Database)
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("open seed connection: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE widgets (id INT PRIMARY KEY, name VARCHAR(255))"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := db.Exec("INSERT INTO widgets VALUES (1, 'a'), (2, 'b'), (3, 'c')"); err != nil {
		t.Fatalf("seed rows: %v", err)
	}

	_, backuper, _ := New(cfg)
	var dump bytes.Buffer
	if _, err := backuper.Backup(ctx, driver.BackupOptions{Database: cfg.Database, Output: &dump}); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	if dump.Len() == 0 {
		t.Fatal("expected non-empty dump")
	}

	// Simulate data loss, then restore from the dump.
	if _, err := db.Exec("DROP TABLE widgets"); err != nil {
		t.Fatalf("drop table to simulate loss: %v", err)
	}

	_, _, restorer := New(cfg)
	if err := restorer.Restore(ctx, driver.RestoreOptions{Database: cfg.Database, Input: bytes.NewReader(dump.Bytes())}); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM widgets").Scan(&count); err != nil {
		t.Fatalf("verify row count: %v", err)
	}
	if count != 3 {
		t.Errorf("row count after restore = %d, want 3", count)
	}
}

func TestMySQLNativeDumpRoundTrip_RealServer(t *testing.T) {
	ctx := context.Background()
	container, err := tcmysql.Run(ctx, "mysql:8",
		tcmysql.WithDatabase("dbtote_native"),
		tcmysql.WithUsername("root"),
		tcmysql.WithPassword("test-password"),
	)
	if err != nil {
		t.Fatalf("start mysql container: %v", err)
	}
	defer container.Terminate(ctx)
	host, _ := container.Host(ctx)
	port, _ := container.MappedPort(ctx, "3306/tcp")

	cfg := driver.ConnectionConfig{
		Host: host, Port: int(port.Num()), User: "root", Password: "test-password", Database: "dbtote_native",
		Extra: map[string]string{"dump": "native"},
	}
	db, err := sql.Open("mysql", fmt.Sprintf("root:test-password@tcp(%s:%d)/dbtote_native", cfg.Host, cfg.Port))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range []string{
		"CREATE TABLE items (id INT PRIMARY KEY AUTO_INCREMENT, name VARCHAR(255), note TEXT, price DECIMAL(10,2), data BLOB, meta JSON, made DATETIME, double_id DECIMAL(12,2) AS (price * 2) STORED)",
		"INSERT INTO items (name, note, price, data, meta, made) VALUES ('it''s; \"quoted\"', 'line1\nline2 \\\\ back; \U0001F600', 12.50, 0x00FF10, '{\"k\": [1, 2]}', '2024-02-29 13:14:15')",
		"INSERT INTO items (name, note, price, data, meta, made) VALUES (NULL, '', 0, '', NULL, NULL)",
		"CREATE TABLE other (v VARCHAR(10))",
		"INSERT INTO other VALUES ('keep')",
		"CREATE VIEW item_names AS SELECT name FROM items",
		"CREATE TRIGGER items_bi BEFORE INSERT ON items FOR EACH ROW SET NEW.note = CONCAT(IFNULL(NEW.note, ''), '')",
		"CREATE PROCEDURE count_items() SELECT COUNT(*) FROM items",
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}

	_, backuper, restorer := New(cfg)
	conn := backuper.(driver.Connector)
	if err := conn.Connect(ctx, cfg); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer conn.Close()
	var dump bytes.Buffer
	if _, err := backuper.Backup(ctx, driver.BackupOptions{Database: cfg.Database, Output: &dump}); err != nil {
		t.Fatalf("native Backup: %v", err)
	}

	snapshot := func() string {
		var name, note, price, data, meta, made, dbl string
		row := db.QueryRow("SELECT IFNULL(name,'<null>'), note, price, HEX(data), IFNULL(meta,'<null>'), IFNULL(made,'<null>'), double_id FROM items ORDER BY id LIMIT 1")
		if err := row.Scan(&name, &note, &price, &data, &meta, &made, &dbl); err != nil {
			t.Fatalf("snapshot: %v", err)
		}
		var n int
		db.QueryRow("SELECT COUNT(*) FROM items").Scan(&n)
		return fmt.Sprintf("%d|%s|%s|%s|%s|%s|%s|%s", n, name, note, price, data, meta, made, dbl)
	}
	want := snapshot()

	for _, stmt := range []string{"DROP VIEW item_names", "DROP PROCEDURE count_items", "DROP TABLE items", "DROP TABLE other"} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := restorer.Restore(ctx, driver.RestoreOptions{Database: cfg.Database, Input: bytes.NewReader(dump.Bytes())}); err != nil {
		t.Fatalf("native Restore: %v\n%s", err, dump.String())
	}
	if got := snapshot(); got != want {
		t.Errorf("restored data differs:\n got %q\nwant %q", got, want)
	}
	var v string
	if err := db.QueryRow("SELECT v FROM other").Scan(&v); err != nil || v != "keep" {
		t.Errorf("table other: %q, %v", v, err)
	}
	if _, err := db.Exec("CALL count_items()"); err != nil {
		t.Errorf("procedure not restored: %v", err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM item_names").Scan(new(int)); err != nil {
		t.Errorf("view not restored: %v", err)
	}

	// Selective restore from the same native dump.
	db.Exec("DELETE FROM other")
	db.Exec("DELETE FROM items")
	if err := restorer.Restore(ctx, driver.RestoreOptions{Database: cfg.Database, Input: bytes.NewReader(dump.Bytes()), Tables: []string{"other"}}); err != nil {
		t.Fatalf("selective Restore: %v", err)
	}
	var items, other int
	db.QueryRow("SELECT COUNT(*) FROM items").Scan(&items)
	db.QueryRow("SELECT COUNT(*) FROM other").Scan(&other)
	if items != 0 || other != 1 {
		t.Errorf("selective restore: items=%d (want 0), other=%d (want 1)", items, other)
	}
}

func TestMySQLIncrementalAndPointInTime_RealServer(t *testing.T) {
	for _, tool := range []string{"mysqlbinlog", "mysql"} {
		if _, err := exec.LookPath(tool); err != nil {
			if os.Getenv("CI") != "" {
				t.Fatalf("%s not on PATH, but CI must exercise incremental MySQL backups", tool)
			}
			t.Skipf("%s not on PATH", tool)
		}
	}
	ctx := context.Background()
	container, err := tcmysql.Run(ctx, "mysql:8",
		tcmysql.WithDatabase("dbtote_inc"),
		tcmysql.WithUsername("root"),
		tcmysql.WithPassword("test-password"),
	)
	if err != nil {
		t.Fatalf("start mysql container: %v", err)
	}
	defer container.Terminate(ctx)
	host, _ := container.Host(ctx)
	port, _ := container.MappedPort(ctx, "3306/tcp")

	cfg := driver.ConnectionConfig{
		Host: host, Port: int(port.Num()), User: "root", Password: "test-password", Database: "dbtote_inc",
		Extra: map[string]string{"dump": "native"},
	}
	db, err := sql.Open("mysql", fmt.Sprintf("root:test-password@tcp(%s:%d)/dbtote_inc", cfg.Host, cfg.Port))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mustExec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	count := func() int {
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM t").Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}
	mustExec("CREATE TABLE t (id INT PRIMARY KEY, v VARCHAR(20))")
	mustExec("INSERT INTO t VALUES (1,'a'),(2,'b'),(3,'c')")

	_, backuper, restorer := New(cfg)
	conn := backuper.(driver.Connector)
	if err := conn.Connect(ctx, cfg); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer conn.Close()

	var full bytes.Buffer
	res, err := backuper.Backup(ctx, driver.BackupOptions{Database: cfg.Database, Output: &full})
	if err != nil || res.Basis == "" {
		t.Fatalf("full Backup: basis=%q err=%v (a root user on a binlog-enabled server should yield a basis)", res.Basis, err)
	}

	mustExec("INSERT INTO t VALUES (4,'d'),(5,'e')")
	var inc1, inc2 bytes.Buffer
	r1, err := backuper.Backup(ctx, driver.BackupOptions{Database: cfg.Database, Output: &inc1, Type: "incremental", Since: res.Basis})
	if err != nil {
		t.Fatalf("incremental 1: %v", err)
	}

	time.Sleep(2 * time.Second)
	pit := time.Now().UTC()
	time.Sleep(2 * time.Second)
	mustExec("INSERT INTO t VALUES (6,'f'),(7,'g')")
	if _, err := backuper.Backup(ctx, driver.BackupOptions{Database: cfg.Database, Output: &inc2, Type: "incremental", Since: r1.Basis}); err != nil {
		t.Fatalf("incremental 2: %v", err)
	}

	applier := restorer.(driver.IncrementalApplier)
	restoreTo := func(until time.Time) int {
		t.Helper()
		mustExec("DROP TABLE t")
		if err := restorer.Restore(ctx, driver.RestoreOptions{Database: cfg.Database, Input: bytes.NewReader(full.Bytes())}); err != nil {
			t.Fatalf("Restore full: %v", err)
		}
		for _, inc := range []*bytes.Buffer{&inc1, &inc2} {
			if err := applier.ApplyIncrement(ctx, driver.ApplyOptions{Database: cfg.Database, Input: bytes.NewReader(inc.Bytes()), Until: until}); err != nil {
				t.Fatalf("ApplyIncrement: %v", err)
			}
		}
		return count()
	}
	if got := restoreTo(time.Time{}); got != 7 {
		t.Errorf("full chain: %d rows, want 7", got)
	}
	if got := restoreTo(pit); got != 5 {
		t.Errorf("point in time: %d rows, want 5 (rows 6 and 7 came after it)", got)
	}
}
