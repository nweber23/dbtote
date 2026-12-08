//go:build integration

package postgres

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/nweber23/dbtote/internal/driver"
)

func TestPostgresIncrementalAndPointInTime_RealServer(t *testing.T) {
	ctx := context.Background()
	container, err := tcpostgres.Run(ctx, "postgres:18",
		tcpostgres.WithDatabase("dbtote_wal"), tcpostgres.WithUsername("postgres"), tcpostgres.WithPassword("test-password"),
		testcontainers.CustomizeRequest(testcontainers.GenericContainerRequest{ContainerRequest: testcontainers.ContainerRequest{
			Cmd: []string{"-c", "wal_level=logical"},
		}}),
		tcpostgres.BasicWaitStrategies(),
	)
	if err != nil {
		t.Fatalf("start postgres container: %v", err)
	}
	defer container.Terminate(ctx)
	host, _ := container.Host(ctx)
	port, _ := container.MappedPort(ctx, "5432/tcp")
	cfg := func(database string) driver.ConnectionConfig {
		return driver.ConnectionConfig{Host: host, Port: int(port.Num()), User: "postgres", Password: "test-password", Database: database,
			Extra: map[string]string{"dump": "native", "wal": "logical"}}
	}
	open := func(database string) *sql.DB {
		db, err := sql.Open("pgx", fmt.Sprintf("postgres://postgres:test-password@%s:%d/%s?sslmode=disable", host, port.Num(), database))
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	src := open("dbtote_wal")
	defer src.Close()
	exec := func(db *sql.DB, q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(src, "CREATE TABLE items (id SERIAL PRIMARY KEY, name TEXT, note TEXT)")
	exec(src, "CREATE TABLE logs (id INT PRIMARY KEY, msg TEXT)")
	exec(src, "INSERT INTO items (name, note) VALUES ('a', 'one'), ('b', NULL), ('it''s', E'tab\there')")
	exec(src, "INSERT INTO logs VALUES (1, 'x')")

	engine := func(database string) (driver.Connector, driver.Backuper, driver.Restorer) {
		c, b, r := New(cfg(database))
		if err := c.Connect(ctx, cfg(database)); err != nil {
			t.Fatal(err)
		}
		return c, b, r
	}
	conn, backuper, _ := engine("dbtote_wal")
	defer conn.Close()

	var full bytes.Buffer
	res, err := backuper.Backup(ctx, driver.BackupOptions{Database: "dbtote_wal", Output: &full})
	if err != nil || res.Basis == "" {
		t.Fatalf("full backup: basis %q, %v", res.Basis, err)
	}

	// changes made after the full backup: inserts, an update that changes the key, a delete, a truncate
	exec(src, "INSERT INTO items (name, note) VALUES ('c', 'three')")
	exec(src, "UPDATE items SET name = 'a2', note = 'changed' WHERE name = 'a'")
	exec(src, "UPDATE items SET id = 100 WHERE name = 'b'")
	exec(src, "DELETE FROM items WHERE name = 'it''s'")
	exec(src, "TRUNCATE logs")
	var cut time.Time
	if err := src.QueryRow("SELECT clock_timestamp()").Scan(&cut); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	exec(src, "INSERT INTO items (id, name) VALUES (200, 'after the cut')")

	var inc1 bytes.Buffer
	res1, err := backuper.Backup(ctx, driver.BackupOptions{Database: "dbtote_wal", Output: &inc1, Type: "incremental", Since: res.Basis})
	if err != nil || res1.Basis == "" || inc1.Len() == 0 {
		t.Fatalf("incremental backup: basis %q, %d bytes, %v", res1.Basis, inc1.Len(), err)
	}
	exec(src, "INSERT INTO logs VALUES (2, 'second increment')")
	var inc2 bytes.Buffer
	if _, err := backuper.Backup(ctx, driver.BackupOptions{Database: "dbtote_wal", Output: &inc2, Type: "incremental", Since: res1.Basis}); err != nil {
		t.Fatalf("second incremental backup: %v", err)
	}

	snapshot := func(db *sql.DB) string {
		var out string
		for _, q := range []string{"SELECT id, name, coalesce(note, '<null>') FROM items ORDER BY id", "SELECT id, msg FROM logs ORDER BY id"} {
			rows, err := db.Query(q)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var id int
				var a, b sql.NullString
				if len(mustCols(t, rows)) == 3 {
					_ = rows.Scan(&id, &a, &b)
				} else {
					_ = rows.Scan(&id, &a)
				}
				out += fmt.Sprintf("%d|%s|%s;", id, a.String, b.String)
			}
			rows.Close()
			out += "\n"
		}
		return out
	}
	restoreInto := func(database string, until time.Time, increments ...*bytes.Buffer) string {
		exec(open("postgres"), "CREATE DATABASE "+database)
		db := open(database)
		defer db.Close()
		c, _, restorer := engine(database)
		defer c.Close()
		if err := restorer.Restore(ctx, driver.RestoreOptions{Database: database, Input: bytes.NewReader(full.Bytes())}); err != nil {
			t.Fatalf("restore full: %v", err)
		}
		for _, inc := range increments {
			if err := restorer.(driver.IncrementalApplier).ApplyIncrement(ctx, driver.ApplyOptions{Database: database, Input: bytes.NewReader(inc.Bytes()), Until: until}); err != nil {
				t.Fatalf("apply increment: %v", err)
			}
		}
		return snapshot(db)
	}

	want := snapshot(src)
	if got := restoreInto("restored_all", time.Time{}, &inc1, &inc2); got != want {
		t.Errorf("full chain restore differs\n got: %s\nwant: %s", got, want)
	}
	pit := restoreInto("restored_pit", cut, &inc1)
	if want := "1|a2|changed;4|c|three;100|b|<null>;"; pit[:len(want)] != want || bytes.Contains([]byte(pit), []byte("after the cut")) {
		t.Errorf("point-in-time restore = %s", pit)
	}
}

func mustCols(t *testing.T, rows *sql.Rows) []string {
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	return cols
}
