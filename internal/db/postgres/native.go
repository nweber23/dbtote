package postgres

import (
	"bufio"
	"context"
	"database/sql"
	"fmt"
	"io"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/nweber23/dbtote/internal/driver"
)

// Native mode (target option dump: native) dumps and restores with pgx
// alone, so neither pg_dump nor pg_restore is needed. The output is plain
// SQL, wrapped in a single transaction, with table rows as COPY blocks.
//
// Covered: schemas, extensions, enum types, sequences (with current
// values), tables (columns, defaults, identity and generated columns,
// UNLOGGED), primary/unique/check/exclusion/foreign-key constraints,
// indexes, views, functions and procedures, and triggers.
//
// Not covered, and refused with an error rather than silently dropped:
// partitioned and inherited tables, materialized views, foreign tables,
// domains, composite and range types, aggregates. Ownership, grants,
// comments, row-level security and tablespaces are not dumped.
//
// Every statement is preceded by a "-- dbtote:<scope>" marker line so that
// selective restore can pick out one table's statements.

func (e *Engine) native() bool { return e.cfg.Extra["dump"] == "native" }

func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func quoteLiteral(s string) string { return `'` + strings.ReplaceAll(s, `'`, `''`) + `'` }

const userSchemas = `n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'`

// notExtOwned excludes objects that belong to an extension (rebuilt by CREATE EXTENSION).
func notExtOwned(oidExpr string) string {
	return "NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.objid = " + oidExpr + " AND d.deptype = 'e')"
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

type dumper struct {
	ctx  context.Context
	conn *sql.Conn
	w    *bufio.Writer
}

// emit writes one statement under a scope marker ("keep", "other" or "table s.t").
func (d *dumper) emit(scope, stmt string) {
	fmt.Fprintf(d.w, "-- dbtote:%s\n%s;\n", scope, stmt)
}

func (e *Engine) nativeBackup(ctx context.Context, opts driver.BackupOptions) (driver.BackupResult, error) {
	if e.db == nil {
		return driver.BackupResult{}, fmt.Errorf("postgres: native backup called before Connect")
	}
	var basis string
	if e.walEnabled() { // the slot must exist before the dump snapshot so no change falls between them
		var err error
		if basis, err = e.startWALChain(ctx); err != nil {
			return driver.BackupResult{}, err
		}
	}
	conn, err := e.db.Conn(ctx)
	if err != nil {
		return driver.BackupResult{}, fmt.Errorf("postgres: native backup: %w", err)
	}
	defer conn.Close()
	for _, stmt := range []string{
		"SELECT pg_catalog.set_config('search_path', '', false)", // forces schema-qualified definitions
		"BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY",        // one consistent snapshot
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			return driver.BackupResult{}, fmt.Errorf("postgres: native backup: %w", err)
		}
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "ROLLBACK") }()

	counting := &countingWriter{w: opts.Output}
	d := &dumper{ctx: ctx, conn: conn, w: bufio.NewWriterSize(counting, 1<<20)}
	if err := d.dumpAll(); err != nil {
		return driver.BackupResult{}, fmt.Errorf("postgres: native backup: %w", err)
	}
	if err := d.w.Flush(); err != nil {
		return driver.BackupResult{}, fmt.Errorf("postgres: native backup: %w", err)
	}
	return driver.BackupResult{BytesWritten: counting.n, Basis: basis}, nil
}

type tableInfo struct{ oid, schema, name, unlogged string }

func (t tableInfo) qname() string { return quoteIdent(t.schema) + "." + quoteIdent(t.name) }
func (t tableInfo) scope() string { return "table " + t.schema + "." + t.name }

func (d *dumper) dumpAll() error {
	if err := d.checkSupported(); err != nil {
		return err
	}
	fmt.Fprint(d.w, "-- dbtote native PostgreSQL dump\n")
	for _, s := range []string{
		"SET statement_timeout = 0", "SET lock_timeout = 0", "SET client_encoding = 'UTF8'",
		"SET standard_conforming_strings = on", "SELECT pg_catalog.set_config('search_path', '', false)",
		"SET check_function_bodies = false", "SET client_min_messages = warning", "SET row_security = off", "BEGIN",
	} {
		d.emit("keep", s)
	}

	tables, err := d.tables()
	if err != nil {
		return err
	}
	views, err := queryStrings(d.ctx, d.conn, `SELECT n.nspname, c.relname, pg_get_viewdef(c.oid, true) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind = 'v' AND `+userSchemas+` AND `+notExtOwned("c.oid")+` ORDER BY c.oid`)
	if err != nil {
		return err
	}
	funcs, err := queryStrings(d.ctx, d.conn, `SELECT n.nspname, p.proname, pg_get_function_identity_arguments(p.oid), p.prokind, pg_get_functiondef(p.oid)
		FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE `+userSchemas+` AND `+notExtOwned("p.oid")+` ORDER BY p.oid`)
	if err != nil {
		return err
	}
	enums, err := queryStrings(d.ctx, d.conn, `SELECT n.nspname, t.typname, string_agg(quote_literal(e.enumlabel), ', ' ORDER BY e.enumsortorder)
		FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace JOIN pg_enum e ON e.enumtypid = t.oid
		WHERE `+userSchemas+` AND `+notExtOwned("t.oid")+` GROUP BY 1, 2 ORDER BY 1, 2`)
	if err != nil {
		return err
	}
	seqs, err := d.sequences()
	if err != nil {
		return err
	}

	// Clean section: remove what this dump will recreate, dependents first.
	for i := len(views) - 1; i >= 0; i-- {
		d.emit("other", fmt.Sprintf("DROP VIEW IF EXISTS %s.%s CASCADE", quoteIdent(views[i][0]), quoteIdent(views[i][1])))
	}
	for _, t := range tables {
		d.emit("other", "DROP TABLE IF EXISTS "+t.qname()+" CASCADE")
	}
	for _, f := range funcs {
		kind := "FUNCTION"
		if f[3] == "p" {
			kind = "PROCEDURE"
		}
		d.emit("other", fmt.Sprintf("DROP %s IF EXISTS %s.%s(%s) CASCADE", kind, quoteIdent(f[0]), quoteIdent(f[1]), f[2]))
	}
	for _, en := range enums {
		d.emit("other", fmt.Sprintf("DROP TYPE IF EXISTS %s.%s CASCADE", quoteIdent(en[0]), quoteIdent(en[1])))
	}
	for _, s := range seqs {
		d.emit("other", "DROP SEQUENCE IF EXISTS "+s.qname+" CASCADE")
	}

	schemas, err := queryStrings(d.ctx, d.conn, `SELECT n.nspname FROM pg_namespace n WHERE `+userSchemas+` AND n.nspname <> 'public' ORDER BY 1`)
	if err != nil {
		return err
	}
	for _, s := range schemas {
		d.emit("other", "CREATE SCHEMA IF NOT EXISTS "+quoteIdent(s[0]))
	}
	exts, err := queryStrings(d.ctx, d.conn, `SELECT e.extname, n.nspname FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname <> 'plpgsql' ORDER BY 1`)
	if err != nil {
		return err
	}
	for _, x := range exts {
		d.emit("other", fmt.Sprintf("CREATE EXTENSION IF NOT EXISTS %s WITH SCHEMA %s", quoteIdent(x[0]), quoteIdent(x[1])))
	}
	for _, en := range enums {
		d.emit("other", fmt.Sprintf("CREATE TYPE %s.%s AS ENUM (%s)", quoteIdent(en[0]), quoteIdent(en[1]), en[2]))
	}
	for _, s := range seqs {
		if s.identity || s.owner != "" { // identity: made by its column; owned: made with its table
			continue
		}
		d.emit("other", s.createStmt())
	}
	for _, f := range funcs {
		d.emit("other", f[4])
	}

	for _, t := range tables {
		if err := d.dumpTable(t, seqs); err != nil {
			return fmt.Errorf("table %s.%s: %w", t.schema, t.name, err)
		}
	}
	for _, t := range tables {
		if err := d.dumpTablePostData(t); err != nil {
			return fmt.Errorf("table %s.%s: %w", t.schema, t.name, err)
		}
	}
	for _, s := range seqs {
		scope := "other"
		if s.owner != "" {
			scope = "table " + s.owner
		}
		d.emit(scope, fmt.Sprintf("SELECT pg_catalog.setval(%s, %s, %s)", quoteLiteral(s.qname), s.lastValue, s.isCalled))
	}
	for _, v := range views {
		d.emit("other", fmt.Sprintf("CREATE VIEW %s.%s AS %s", quoteIdent(v[0]), quoteIdent(v[1]), strings.TrimRight(strings.TrimSpace(v[2]), ";")))
	}
	d.emit("keep", "COMMIT")
	return nil
}

// checkSupported refuses databases that use features the native dump cannot represent.
func (d *dumper) checkSupported() error {
	var problems []string
	rows, err := queryStrings(d.ctx, d.conn, `SELECT c.relkind::text, n.nspname || '.' || c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE (c.relkind IN ('p', 'm', 'f', 'c') OR c.relispartition OR EXISTS (SELECT 1 FROM pg_inherits i WHERE i.inhrelid = c.oid))
		AND `+userSchemas+` AND `+notExtOwned("c.oid"))
	if err != nil {
		return err
	}
	for _, r := range rows {
		problems = append(problems, fmt.Sprintf("%s (partitioned, inherited, materialized, foreign or composite; kind %q)", r[1], r[0]))
	}
	types, err := queryStrings(d.ctx, d.conn, `SELECT n.nspname || '.' || t.typname FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
		WHERE t.typtype IN ('d', 'r', 'm') AND `+userSchemas+` AND `+notExtOwned("t.oid"))
	if err != nil {
		return err
	}
	for _, r := range types {
		problems = append(problems, r[0]+" (domain or range type)")
	}
	aggs, err := queryStrings(d.ctx, d.conn, `SELECT n.nspname || '.' || p.proname FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE p.prokind IN ('a', 'w') AND `+userSchemas+` AND `+notExtOwned("p.oid"))
	if err != nil {
		return err
	}
	for _, r := range aggs {
		problems = append(problems, r[0]+" (aggregate or window function)")
	}
	if len(problems) > 0 {
		return fmt.Errorf("the native dump does not support: %s; use the default pg_dump mode for this database", strings.Join(problems, ", "))
	}
	return nil
}

func (d *dumper) tables() ([]tableInfo, error) {
	rows, err := queryStrings(d.ctx, d.conn, `SELECT c.oid::text, n.nspname, c.relname, c.relpersistence::text FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind = 'r' AND `+userSchemas+` AND `+notExtOwned("c.oid")+` ORDER BY n.nspname, c.relname`)
	if err != nil {
		return nil, err
	}
	out := make([]tableInfo, len(rows))
	for i, r := range rows {
		out[i] = tableInfo{oid: r[0], schema: r[1], name: r[2], unlogged: r[3]}
	}
	return out, nil
}

type seqInfo struct {
	qname, typ, start, inc, min, max, cache, cycle string
	identity                                       bool
	owner                                          string // "schema.table" that owns it, if any
	ownerCol                                       string
	lastValue, isCalled                            string
}

func (s seqInfo) createStmt() string {
	cycle := "NO CYCLE"
	if s.cycle == "true" {
		cycle = "CYCLE"
	}
	return fmt.Sprintf("CREATE SEQUENCE %s AS %s START WITH %s INCREMENT BY %s MINVALUE %s MAXVALUE %s CACHE %s %s",
		s.qname, s.typ, s.start, s.inc, s.min, s.max, s.cache, cycle)
}

func (d *dumper) sequences() ([]seqInfo, error) {
	rows, err := queryStrings(d.ctx, d.conn, `SELECT n.nspname, c.relname, format_type(s.seqtypid, NULL), s.seqstart::text, s.seqincrement::text, s.seqmin::text, s.seqmax::text, s.seqcache::text, s.seqcycle::text,
			COALESCE((SELECT 'i' FROM pg_depend d WHERE d.objid = c.oid AND d.deptype = 'i' LIMIT 1), 'n'),
			COALESCE((SELECT on2.nspname || '.' || oc.relname || '|' || a.attname FROM pg_depend d JOIN pg_class oc ON oc.oid = d.refobjid JOIN pg_namespace on2 ON on2.oid = oc.relnamespace
				JOIN pg_attribute a ON a.attrelid = d.refobjid AND a.attnum = d.refobjsubid WHERE d.objid = c.oid AND d.deptype IN ('a', 'i') LIMIT 1), '')
		FROM pg_sequence s JOIN pg_class c ON c.oid = s.seqrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE `+userSchemas+` AND `+notExtOwned("c.oid")+` ORDER BY n.nspname, c.relname`)
	if err != nil {
		return nil, err
	}
	out := make([]seqInfo, len(rows))
	for i, r := range rows {
		s := seqInfo{qname: quoteIdent(r[0]) + "." + quoteIdent(r[1]), typ: r[2], start: r[3], inc: r[4], min: r[5], max: r[6], cache: r[7], cycle: r[8], identity: r[9] == "i"}
		if r[10] != "" {
			s.owner, s.ownerCol, _ = strings.Cut(r[10], "|")
		}
		v, err := queryStrings(d.ctx, d.conn, "SELECT last_value::text, is_called::text FROM "+s.qname)
		if err != nil {
			return nil, err
		}
		s.lastValue, s.isCalled = v[0][0], v[0][1]
		out[i] = s
	}
	return out, nil
}

func (d *dumper) dumpTable(t tableInfo, seqs []seqInfo) error {
	cols, err := queryStrings(d.ctx, d.conn, `SELECT a.attname, format_type(a.atttypid, a.atttypmod), a.attnotnull::text, COALESCE(pg_get_expr(ad.adbin, ad.adrelid), ''), a.attidentity::text, a.attgenerated::text,
			CASE WHEN a.attcollation <> t.typcollation THEN (SELECT quote_ident(cn.nspname) || '.' || quote_ident(co.collname) FROM pg_collation co JOIN pg_namespace cn ON cn.oid = co.collnamespace WHERE co.oid = a.attcollation) ELSE '' END
		FROM pg_attribute a JOIN pg_type t ON t.oid = a.atttypid LEFT JOIN pg_attrdef ad ON ad.adrelid = a.attrelid AND ad.adnum = a.attnum
		WHERE a.attrelid = $1::oid AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum`, t.oid)
	if err != nil {
		return err
	}
	defs := make([]string, 0, len(cols))
	var copyCols []string
	for _, c := range cols {
		def := quoteIdent(c[0]) + " " + c[1]
		if c[6] != "" {
			def += " COLLATE " + c[6]
		}
		switch {
		case c[5] == "s":
			def += " GENERATED ALWAYS AS (" + c[3] + ") STORED"
		case c[4] == "a":
			def += " GENERATED ALWAYS AS IDENTITY"
		case c[4] == "d":
			def += " GENERATED BY DEFAULT AS IDENTITY"
		case c[3] != "":
			def += " DEFAULT " + c[3]
		}
		if c[2] == "true" {
			def += " NOT NULL"
		}
		defs = append(defs, def)
		if c[5] != "s" {
			copyCols = append(copyCols, quoteIdent(c[0]))
		}
	}
	kind := "TABLE"
	if t.unlogged == "u" {
		kind = "UNLOGGED TABLE"
	}
	d.emit(t.scope(), "DROP TABLE IF EXISTS "+t.qname())
	for _, s := range seqs { // serial sequences are dropped with their table, so they are recreated with it
		if s.owner == t.schema+"."+t.name && !s.identity {
			d.emit(t.scope(), s.createStmt())
		}
	}
	d.emit(t.scope(), fmt.Sprintf("CREATE %s %s (\n    %s\n)", kind, t.qname(), strings.Join(defs, ",\n    ")))
	for _, s := range seqs {
		if s.owner == t.schema+"."+t.name && !s.identity {
			d.emit(t.scope(), fmt.Sprintf("ALTER SEQUENCE %s OWNED BY %s.%s", s.qname, t.qname(), quoteIdent(s.ownerCol)))
		}
	}
	if len(copyCols) == 0 {
		return nil
	}
	fmt.Fprintf(d.w, "-- dbtote:%s\nCOPY %s (%s) FROM stdin;\n", t.scope(), t.qname(), strings.Join(copyCols, ", "))
	if err := d.copyOut(fmt.Sprintf("COPY %s (%s) TO STDOUT", t.qname(), strings.Join(copyCols, ", "))); err != nil {
		return err
	}
	fmt.Fprint(d.w, "\\.\n")
	return nil
}

func (d *dumper) copyOut(query string) error {
	return d.conn.Raw(func(dc any) error {
		sc, ok := dc.(*stdlib.Conn)
		if !ok {
			return fmt.Errorf("unexpected driver connection %T", dc)
		}
		_, err := sc.Conn().PgConn().CopyTo(d.ctx, d.w, query)
		return err
	})
}

// dumpTablePostData emits constraints, indexes, foreign keys and triggers,
// which are created after all rows are loaded.
func (d *dumper) dumpTablePostData(t tableInfo) error {
	cons, err := queryStrings(d.ctx, d.conn, `SELECT conname, pg_get_constraintdef(oid) FROM pg_constraint WHERE conrelid = $1::oid AND contype IN ('p', 'u', 'c', 'x') ORDER BY contype <> 'p', conname`, t.oid)
	if err != nil {
		return err
	}
	for _, c := range cons {
		d.emit(t.scope(), fmt.Sprintf("ALTER TABLE ONLY %s ADD CONSTRAINT %s %s", t.qname(), quoteIdent(c[0]), c[1]))
	}
	idx, err := queryStrings(d.ctx, d.conn, `SELECT pg_get_indexdef(i.indexrelid) FROM pg_index i
		WHERE i.indrelid = $1::oid AND NOT EXISTS (SELECT 1 FROM pg_constraint c WHERE c.conindid = i.indexrelid) ORDER BY i.indexrelid`, t.oid)
	if err != nil {
		return err
	}
	for _, i := range idx {
		d.emit(t.scope(), i[0])
	}
	fks, err := queryStrings(d.ctx, d.conn, `SELECT conname, pg_get_constraintdef(oid) FROM pg_constraint WHERE conrelid = $1::oid AND contype = 'f' ORDER BY conname`, t.oid)
	if err != nil {
		return err
	}
	for _, c := range fks {
		d.emit(t.scope(), fmt.Sprintf("ALTER TABLE ONLY %s ADD CONSTRAINT %s %s", t.qname(), quoteIdent(c[0]), c[1]))
	}
	trig, err := queryStrings(d.ctx, d.conn, `SELECT pg_get_triggerdef(oid) FROM pg_trigger WHERE tgrelid = $1::oid AND NOT tgisinternal ORDER BY tgname`, t.oid)
	if err != nil {
		return err
	}
	for _, tr := range trig {
		d.emit(t.scope(), tr[0])
	}
	return nil
}

// markerScope returns the scope of a statement's "-- dbtote:<scope>" marker
// line, or "" if it has none.
func markerScope(stmt string) string {
	for _, line := range strings.Split(stmt, "\n") {
		if rest, ok := strings.CutPrefix(line, "-- dbtote:"); ok {
			return strings.TrimSpace(rest)
		}
		if !strings.HasPrefix(line, "--") {
			break
		}
	}
	return ""
}

func (e *Engine) nativeRestore(ctx context.Context, opts driver.RestoreOptions) error {
	if e.db == nil {
		return fmt.Errorf("postgres: native restore called before Connect")
	}
	var want map[string]bool
	if len(opts.Tables) > 0 {
		want = map[string]bool{}
		for _, t := range opts.Tables {
			if !strings.Contains(t, ".") {
				t = "public." + t
			}
			want["table "+t] = true
		}
	}
	conn, err := e.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("postgres: native restore: %w", err)
	}
	defer conn.Close()

	err = conn.Raw(func(dc any) error {
		sc, ok := dc.(*stdlib.Conn)
		if !ok {
			return fmt.Errorf("unexpected driver connection %T", dc)
		}
		pgc := sc.Conn().PgConn()
		sawMarker := false
		err := splitStatements(opts.Input, func(stmt string, data io.Reader) error {
			scope := markerScope(stmt)
			if scope != "" {
				sawMarker = true
			}
			if want != nil && scope != "keep" && !want[scope] {
				return nil
			}
			if data != nil {
				if _, err := pgc.CopyFrom(ctx, data, stmt); err != nil {
					return fmt.Errorf("%w (statement: %s)", err, abbreviate(stmt))
				}
				return nil
			}
			if _, err := pgc.Exec(ctx, stmt).ReadAll(); err != nil {
				return fmt.Errorf("%w (statement: %s)", err, abbreviate(stmt))
			}
			return nil
		})
		if err == nil && want != nil && !sawMarker {
			err = fmt.Errorf("selective restore needs a dbtote native dump (no scope markers found)")
		}
		if err != nil {
			rollback(pgc)
		}
		return err
	})
	if err != nil {
		return fmt.Errorf("postgres: native restore: %w", err)
	}
	return nil
}

func rollback(pgc *pgconn.PgConn) {
	_, _ = pgc.Exec(context.Background(), "ROLLBACK").ReadAll()
}

func abbreviate(s string) string {
	if len(s) > 200 {
		return s[:200] + "..."
	}
	return s
}
