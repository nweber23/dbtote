//go:build integration

package postgres

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"testing"

	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/nweber23/dbtote/internal/driver"
)

func TestPostgresBackupRestoreRoundTrip_RealServer(t *testing.T) {
	ctx := context.Background()

	container, err := tcpostgres.Run(ctx, "postgres:18",
		tcpostgres.WithDatabase("dbtote_it"),
		tcpostgres.WithUsername("postgres"),
		tcpostgres.WithPassword("test-password"),
		tcpostgres.BasicWaitStrategies(),
	)
	if err != nil {
		t.Fatalf("start postgres container: %v", err)
	}
	defer container.Terminate(ctx)

	host, err := container.Host(ctx)
	if err != nil {
		t.Fatalf("container host: %v", err)
	}
	port, err := container.MappedPort(ctx, "5432/tcp")
	if err != nil {
		t.Fatalf("mapped port: %v", err)
	}

	cfg := driver.ConnectionConfig{
		Host:     host,
		Port:     int(port.Num()),
		User:     "postgres",
		Password: "test-password",
		Database: "dbtote_it",
	}

	dsn := fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable", cfg.User, cfg.Password, cfg.Host, cfg.Port, cfg.Database)
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open seed connection: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE widgets (id INT PRIMARY KEY, name TEXT)"); err != nil {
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

func TestPostgresNativeDumpRoundTrip_RealServer(t *testing.T) {
	ctx := context.Background()
	container, err := tcpostgres.Run(ctx, "postgres:18",
		tcpostgres.WithDatabase("dbtote_native"),
		tcpostgres.WithUsername("postgres"),
		tcpostgres.WithPassword("test-password"),
		tcpostgres.BasicWaitStrategies(),
	)
	if err != nil {
		t.Fatalf("start postgres container: %v", err)
	}
	defer container.Terminate(ctx)
	host, _ := container.Host(ctx)
	port, _ := container.MappedPort(ctx, "5432/tcp")

	cfg := driver.ConnectionConfig{
		Host: host, Port: int(port.Num()), User: "postgres", Password: "test-password", Database: "dbtote_native",
		Extra: map[string]string{"dump": "native"},
	}
	db, err := sql.Open("pgx", fmt.Sprintf("postgres://postgres:test-password@%s:%d/dbtote_native?sslmode=disable", cfg.Host, cfg.Port))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range []string{
		"CREATE SCHEMA shop",
		"CREATE TYPE mood AS ENUM ('sad', 'ok', 'happy')",
		`CREATE TABLE customers (id SERIAL PRIMARY KEY, name TEXT NOT NULL, mood mood DEFAULT 'ok', note TEXT, email TEXT UNIQUE, age INT CHECK (age >= 0))`,
		`CREATE TABLE shop.orders (id INT GENERATED ALWAYS AS IDENTITY PRIMARY KEY, customer_id INT NOT NULL REFERENCES customers(id), price NUMERIC(10,2), qty INT, total NUMERIC(12,2) GENERATED ALWAYS AS (price * qty) STORED, placed TIMESTAMPTZ DEFAULT '2024-02-29 13:14:15+00', data BYTEA, tags TEXT[])`,
		`CREATE INDEX orders_customer_idx ON shop.orders (customer_id, placed)`,
		`CREATE VIEW shop.big_orders AS SELECT id, total FROM shop.orders WHERE total > 10`,
		`CREATE FUNCTION touch_note() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.note := COALESCE(NEW.note, '') || ''; RETURN NEW; END; $$`,
		`CREATE TRIGGER customers_touch BEFORE INSERT ON customers FOR EACH ROW EXECUTE FUNCTION touch_note()`,
		"INSERT INTO customers (name, mood, note, email, age) VALUES ('Ada; \"Lovelace\"', 'happy', E'tab\\there\\nnewline \\\\ backslash \U0001F600', 'ada@example.com', 36), ('Bob', DEFAULT, NULL, NULL, NULL)",
		"INSERT INTO shop.orders (customer_id, price, qty, data, tags) VALUES (1, 12.50, 2, '\\x00ff10', ARRAY['a','b c']), (2, 3, 1, NULL, NULL)",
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
		var out string
		for _, q := range []string{
			"SELECT string_agg(c::text, '|' ORDER BY id) FROM customers c",
			"SELECT string_agg(o::text, '|' ORDER BY id) FROM shop.orders o",
			"SELECT string_agg(b::text, '|' ORDER BY id) FROM shop.big_orders b",
		} {
			var s sql.NullString
			if err := db.QueryRow(q).Scan(&s); err != nil {
				t.Fatalf("snapshot %q: %v", q, err)
			}
			out += s.String + "\n"
		}
		return out
	}
	want := snapshot()

	if _, err := db.Exec("DROP TABLE shop.orders CASCADE; DROP TABLE customers CASCADE; DROP TYPE mood CASCADE; DROP FUNCTION touch_note() CASCADE; DROP SCHEMA shop CASCADE"); err != nil {
		t.Fatal(err)
	}
	if err := restorer.Restore(ctx, driver.RestoreOptions{Database: cfg.Database, Input: bytes.NewReader(dump.Bytes())}); err != nil {
		t.Fatalf("native Restore: %v\n%s", err, dump.String())
	}
	if got := snapshot(); got != want {
		t.Errorf("restored data differs:\n got %q\nwant %q", got, want)
	}

	// Sequences continue from where they left off; the trigger and constraints came back.
	var id int
	if err := db.QueryRow("INSERT INTO customers (name) VALUES ('Cy') RETURNING id").Scan(&id); err != nil || id != 3 {
		t.Errorf("serial after restore: id=%d err=%v (want 3)", id, err)
	}
	if err := db.QueryRow("INSERT INTO shop.orders (customer_id, price, qty) VALUES (1, 1, 1) RETURNING id").Scan(&id); err != nil || id != 3 {
		t.Errorf("identity after restore: id=%d err=%v (want 3)", id, err)
	}
	if _, err := db.Exec("INSERT INTO customers (name, age) VALUES ('Bad', -1)"); err == nil {
		t.Error("check constraint was not restored")
	}
	if _, err := db.Exec("INSERT INTO shop.orders (customer_id, price, qty) VALUES (999, 1, 1)"); err == nil {
		t.Error("foreign key was not restored")
	}

	// Selective restore: only customers comes back; orders is left as it is.
	if _, err := db.Exec("DELETE FROM shop.orders; DELETE FROM customers"); err != nil {
		t.Fatal(err)
	}
	if err := restorer.Restore(ctx, driver.RestoreOptions{Database: cfg.Database, Input: bytes.NewReader(dump.Bytes()), Tables: []string{"customers"}}); err == nil {
		// customers is referenced by shop.orders, so a plain DROP TABLE must refuse and roll back.
		t.Error("expected selective restore of a referenced table to fail rather than cascade")
	}
	var n int
	db.QueryRow("SELECT COUNT(*) FROM customers").Scan(&n)
	if n != 0 {
		t.Errorf("failed selective restore must roll back, customers has %d rows", n)
	}

	// A table nothing references can be restored on its own.
	if err := restorer.Restore(ctx, driver.RestoreOptions{Database: cfg.Database, Input: bytes.NewReader(dump.Bytes())}); err != nil {
		t.Fatalf("full Restore: %v", err)
	}
	if _, err := db.Exec("DROP VIEW shop.big_orders; DELETE FROM shop.orders"); err != nil { // the view depends on the table, which a selective restore will not cascade over
		t.Fatal(err)
	}
	if err := restorer.Restore(ctx, driver.RestoreOptions{Database: cfg.Database, Input: bytes.NewReader(dump.Bytes()), Tables: []string{"shop.orders"}}); err != nil {
		t.Fatalf("selective Restore of shop.orders: %v", err)
	}
	var orders, customers int
	db.QueryRow("SELECT COUNT(*) FROM shop.orders").Scan(&orders)
	db.QueryRow("SELECT COUNT(*) FROM customers").Scan(&customers)
	if orders != 2 || customers != 2 {
		t.Errorf("selective restore: orders=%d (want 2), customers=%d (want 2)", orders, customers)
	}

	// Unsupported features are refused, not silently dropped.
	if _, err := db.Exec("CREATE TABLE parted (id INT) PARTITION BY RANGE (id)"); err != nil {
		t.Fatal(err)
	}
	if _, err := backuper.Backup(ctx, driver.BackupOptions{Database: cfg.Database, Output: &bytes.Buffer{}}); err == nil {
		t.Error("expected native Backup to refuse a partitioned table")
	}
}
