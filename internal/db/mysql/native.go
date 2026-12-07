package mysql

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"strings"

	"github.com/nweber23/dbtote/internal/driver"
)

// Native mode (target option dump: native) dumps and restores with
// database/sql alone, so neither mysqldump nor the mysql client is needed.
// The output is plain SQL in mysqldump's section layout, readable by the
// mysql client and by selective restore.
//
// Covered: tables (DDL + rows), views, triggers, stored procedures and
// functions. Not covered: events, users/grants, and tablespaces.

const (
	rowsPerInsert  = 500
	maxInsertBytes = 1 << 20 // keep each INSERT well under max_allowed_packet
	trailerLine    = "/*!40103 SET TIME_ZONE=@OLD_TIME_ZONE */;\n"
)

func (e *Engine) native() bool { return e.cfg.Extra["dump"] == "native" }

func quoteID(s string) string { return "`" + strings.ReplaceAll(s, "`", "``") + "`" }

// sqlString renders a text value as a MySQL string literal (default
// sql_mode, where backslash is an escape character).
func sqlString(b []byte) string {
	var sb strings.Builder
	sb.Grow(len(b) + 2)
	sb.WriteByte('\'')
	for _, c := range b {
		switch c {
		case 0:
			sb.WriteString(`\0`)
		case '\n':
			sb.WriteString(`\n`)
		case '\r':
			sb.WriteString(`\r`)
		case '\\':
			sb.WriteString(`\\`)
		case '\'':
			sb.WriteString(`\'`)
		case 0x1a:
			sb.WriteString(`\Z`)
		default:
			sb.WriteByte(c)
		}
	}
	sb.WriteByte('\'')
	return sb.String()
}

type valueKind int

const (
	kindText valueKind = iota
	kindNumber
	kindBinary
)

func kindOf(typeName string) valueKind {
	n := strings.TrimPrefix(typeName, "UNSIGNED ")
	switch n {
	case "TINYINT", "SMALLINT", "MEDIUMINT", "INT", "BIGINT", "DECIMAL", "FLOAT", "DOUBLE", "YEAR":
		return kindNumber
	case "BIT", "BINARY", "VARBINARY", "BLOB", "TINYBLOB", "MEDIUMBLOB", "LONGBLOB", "GEOMETRY":
		return kindBinary
	}
	return kindText
}

func formatValue(v sql.RawBytes, k valueKind) string {
	switch {
	case v == nil:
		return "NULL"
	case k == kindNumber:
		return string(v)
	case k == kindBinary:
		if len(v) == 0 {
			return "''"
		}
		return "0x" + hex.EncodeToString(v)
	}
	return sqlString(v)
}

// showCreate runs a SHOW CREATE statement and returns column idx of its row.
func showCreate(ctx context.Context, conn *sql.Conn, stmt string, idx int) (string, error) {
	rows, err := conn.QueryContext(ctx, stmt)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return "", err
	}
	if !rows.Next() {
		return "", fmt.Errorf("%s returned no rows", stmt)
	}
	vals := make([]sql.RawBytes, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return "", err
	}
	if idx >= len(vals) || vals[idx] == nil {
		return "", fmt.Errorf("%s: no definition returned (missing privilege?)", stmt)
	}
	return string(vals[idx]), nil
}

func queryStrings(ctx context.Context, conn *sql.Conn, q string, args ...any) ([][]string, error) {
	rows, err := conn.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var out [][]string
	for rows.Next() {
		vals := make([]sql.NullString, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := make([]string, len(cols))
		for i, v := range vals {
			row[i] = v.String
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (e *Engine) nativeBackup(ctx context.Context, opts driver.BackupOptions) (driver.BackupResult, error) {
	if e.db == nil {
		return driver.BackupResult{}, fmt.Errorf("mysql: native backup called before Connect")
	}
	conn, err := e.db.Conn(ctx)
	if err != nil {
		return driver.BackupResult{}, fmt.Errorf("mysql: native backup: %w", err)
	}
	defer conn.Close()
	// One consistent snapshot for the whole dump (InnoDB).
	if _, err := conn.ExecContext(ctx, "SET SESSION TRANSACTION ISOLATION LEVEL REPEATABLE READ"); err != nil {
		return driver.BackupResult{}, fmt.Errorf("mysql: native backup: %w", err)
	}
	// Like mysqldump --source-data: hold a global read lock just long enough to read the binlog
	// position that matches the snapshot. Without the RELOAD privilege the backup still works but
	// cannot anchor incremental backups.
	locked := false
	if _, err := conn.ExecContext(ctx, "FLUSH TABLES WITH READ LOCK"); err == nil {
		locked = true
	}
	if _, err := conn.ExecContext(ctx, "START TRANSACTION WITH CONSISTENT SNAPSHOT"); err != nil {
		if locked {
			conn.ExecContext(context.Background(), "UNLOCK TABLES")
		}
		return driver.BackupResult{}, fmt.Errorf("mysql: native backup: %w", err)
	}
	var basis string
	if locked {
		basis, _ = binlogPosition(ctx, conn)
		conn.ExecContext(ctx, "UNLOCK TABLES")
	}
	defer conn.ExecContext(context.Background(), "ROLLBACK")

	counting := &countingWriter{w: opts.Output}
	w := bufio.NewWriterSize(counting, 1<<20)
	if err := dumpAll(ctx, conn, w); err != nil {
		return driver.BackupResult{}, fmt.Errorf("mysql: native backup: %w", err)
	}
	if err := w.Flush(); err != nil {
		return driver.BackupResult{}, fmt.Errorf("mysql: native backup: %w", err)
	}
	return driver.BackupResult{BytesWritten: counting.n, Basis: basis}, nil
}

func dumpAll(ctx context.Context, conn *sql.Conn, w *bufio.Writer) error {
	objects, err := queryStrings(ctx, conn, "SHOW FULL TABLES")
	if err != nil {
		return err
	}
	var tables, views []string
	for _, o := range objects {
		if o[1] == "VIEW" {
			views = append(views, o[0])
		} else {
			tables = append(tables, o[0])
		}
	}

	io.WriteString(w, "-- dbtote native MySQL dump\n/*!40101 SET NAMES utf8mb4 */;\n/*!40103 SET @OLD_TIME_ZONE=@@TIME_ZONE */;\n/*!40103 SET TIME_ZONE='+00:00' */;\n/*!40014 SET @OLD_FOREIGN_KEY_CHECKS=@@FOREIGN_KEY_CHECKS, FOREIGN_KEY_CHECKS=0 */;\n/*!40014 SET @OLD_UNIQUE_CHECKS=@@UNIQUE_CHECKS, UNIQUE_CHECKS=0 */;\n/*!40101 SET @OLD_SQL_MODE=@@SQL_MODE, SQL_MODE='NO_AUTO_VALUE_ON_ZERO' */;\n\n")
	for _, t := range tables {
		if err := dumpTable(ctx, conn, w, t); err != nil {
			return fmt.Errorf("table %q: %w", t, err)
		}
	}
	for _, v := range views {
		ddl, err := showCreate(ctx, conn, "SHOW CREATE VIEW "+quoteID(v), 1)
		if err != nil {
			return fmt.Errorf("view %q: %w", v, err)
		}
		fmt.Fprintf(w, "-- View structure for view `%s`\nDROP VIEW IF EXISTS %s;\n%s;\n\n", v, quoteID(v), ddl)
	}
	if err := dumpProgrammable(ctx, conn, w); err != nil {
		return err
	}
	io.WriteString(w, "/*!40101 SET SQL_MODE=@OLD_SQL_MODE */;\n/*!40014 SET FOREIGN_KEY_CHECKS=@OLD_FOREIGN_KEY_CHECKS */;\n/*!40014 SET UNIQUE_CHECKS=@OLD_UNIQUE_CHECKS */;\n")
	io.WriteString(w, trailerLine)
	return nil
}

// dumpProgrammable writes triggers, procedures and functions using the
// mysql client's DELIMITER convention.
func dumpProgrammable(ctx context.Context, conn *sql.Conn, w *bufio.Writer) error {
	type item struct{ kind, name string }
	var items []item
	trig, err := queryStrings(ctx, conn, "SHOW TRIGGERS")
	if err != nil {
		return err
	}
	for _, r := range trig {
		items = append(items, item{"TRIGGER", r[0]})
	}
	for _, kind := range []string{"PROCEDURE", "FUNCTION"} {
		rs, err := queryStrings(ctx, conn, "SELECT ROUTINE_NAME FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = DATABASE() AND ROUTINE_TYPE = ?", kind)
		if err != nil {
			return err
		}
		for _, r := range rs {
			items = append(items, item{kind, r[0]})
		}
	}
	for _, it := range items {
		idx := 2 // trigger: sql original statement; procedure/function: create statement
		ddl, err := showCreate(ctx, conn, fmt.Sprintf("SHOW CREATE %s %s", it.kind, quoteID(it.name)), idx)
		if err != nil {
			return fmt.Errorf("%s %q: %w", strings.ToLower(it.kind), it.name, err)
		}
		fmt.Fprintf(w, "-- %s `%s`\nDROP %s IF EXISTS %s;\nDELIMITER ;;\n%s ;;\nDELIMITER ;\n\n", it.kind, it.name, it.kind, quoteID(it.name), ddl)
	}
	return nil
}

func dumpTable(ctx context.Context, conn *sql.Conn, w *bufio.Writer, table string) error {
	ddl, err := showCreate(ctx, conn, "SHOW CREATE TABLE "+quoteID(table), 1)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "-- Table structure for table `%s`\nDROP TABLE IF EXISTS %s;\n%s;\n\n-- Dumping data for table `%s`\n", table, quoteID(table), ddl, table)

	// Generated columns are recomputed by the server and cannot be inserted into.
	colRows, err := queryStrings(ctx, conn, "SELECT COLUMN_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND EXTRA NOT LIKE '%GENERATED%' ORDER BY ORDINAL_POSITION", table)
	if err != nil {
		return err
	}
	if len(colRows) == 0 {
		return nil
	}
	quoted := make([]string, len(colRows))
	for i, c := range colRows {
		quoted[i] = quoteID(c[0])
	}
	colList := strings.Join(quoted, ", ")

	rows, err := conn.QueryContext(ctx, "SELECT "+colList+" FROM "+quoteID(table))
	if err != nil {
		return err
	}
	defer rows.Close()
	types, err := rows.ColumnTypes()
	if err != nil {
		return err
	}
	kinds := make([]valueKind, len(types))
	for i, ct := range types {
		kinds[i] = kindOf(ct.DatabaseTypeName())
	}
	vals := make([]sql.RawBytes, len(types))
	ptrs := make([]any, len(types))
	for i := range vals {
		ptrs[i] = &vals[i]
	}

	inRows, size := 0, 0
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		if inRows == 0 {
			head := fmt.Sprintf("INSERT INTO %s (%s) VALUES\n", quoteID(table), colList)
			io.WriteString(w, head)
			size = len(head)
		} else {
			io.WriteString(w, ",\n")
		}
		var sb strings.Builder
		sb.WriteByte('(')
		for i, v := range vals {
			if i > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString(formatValue(v, kinds[i]))
		}
		sb.WriteByte(')')
		io.WriteString(w, sb.String())
		inRows++
		size += sb.Len()
		if inRows >= rowsPerInsert || size >= maxInsertBytes {
			io.WriteString(w, ";\n")
			inRows = 0
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if inRows > 0 {
		io.WriteString(w, ";\n")
	}
	io.WriteString(w, "\n")
	return nil
}

func (e *Engine) nativeRestore(ctx context.Context, opts driver.RestoreOptions) error {
	if e.db == nil {
		return fmt.Errorf("mysql: native restore called before Connect")
	}
	var in io.Reader = opts.Input
	if len(opts.Tables) > 0 {
		filtered := filterTables(opts.Input, opts.Tables)
		defer filtered.Close()
		in = filtered
	}
	conn, err := e.db.Conn(ctx) // one session, so SET FOREIGN_KEY_CHECKS etc. apply to what follows
	if err != nil {
		return fmt.Errorf("mysql: native restore: %w", err)
	}
	defer conn.Close()
	if err := splitStatements(in, func(stmt string) error {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			if len(stmt) > 200 {
				stmt = stmt[:200] + "..."
			}
			return fmt.Errorf("%w (statement: %s)", err, stmt)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("mysql: native restore: %w", err)
	}
	return nil
}
