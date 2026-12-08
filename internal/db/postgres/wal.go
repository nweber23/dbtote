package postgres

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/nweber23/dbtote/internal/driver"
)

// Incremental backups use logical decoding. With the target option
// wal: logical, a full native backup first creates a replication slot (using
// the pgoutput plugin), which pins the point the dump is consistent with and
// keeps the server from discarding the changes that follow. Each incremental
// backup reads the committed row changes between the previous backup's
// position and the current WAL position and writes them as JSON lines. They
// are replayed into the running database as upserts, updates and deletes.
//
// This needs wal_level=logical, the REPLICATION privilege (or superuser), and a
// primary key (or replica identity) on every table that changes. Only data
// changes are captured: a schema change or a sequence value needs a new full
// backup. The slot retains WAL on the server until the next incremental
// backup advances it, so unused chains should be dropped.

const publication = "dbtote"

var nonSlotChar = regexp.MustCompile(`[^a-z0-9_]`)

func (e *Engine) walEnabled() bool { return e.native() && e.cfg.Extra["wal"] == "logical" }

func (e *Engine) slotName() string {
	name := "dbtote_" + nonSlotChar.ReplaceAllString(strings.ToLower(e.cfg.Database), "_")
	if len(name) > 63 {
		name = name[:63]
	}
	return name
}

// startWALChain creates the publication and a fresh replication slot and
// returns the slot's consistent position, which becomes the full backup's basis.
func (e *Engine) startWALChain(ctx context.Context) (string, error) {
	var level string
	if err := e.db.QueryRowContext(ctx, "SHOW wal_level").Scan(&level); err != nil {
		return "", fmt.Errorf("postgres: incremental setup: %w", err)
	}
	if level != "logical" {
		return "", fmt.Errorf("postgres: incremental backups need wal_level=logical on the server (it is %q)", level)
	}
	var exists bool
	if err := e.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM pg_publication WHERE pubname = $1)", publication).Scan(&exists); err != nil {
		return "", fmt.Errorf("postgres: incremental setup: %w", err)
	}
	if !exists {
		if _, err := e.db.ExecContext(ctx, "CREATE PUBLICATION "+quoteIdent(publication)+" FOR ALL TABLES"); err != nil {
			return "", fmt.Errorf("postgres: incremental setup: create publication (FOR ALL TABLES needs a superuser; otherwise create the publication %q yourself): %w", publication, err)
		}
	}
	if _, err := e.db.ExecContext(ctx, "SELECT pg_drop_replication_slot(slot_name) FROM pg_replication_slots WHERE slot_name = $1", e.slotName()); err != nil {
		return "", fmt.Errorf("postgres: incremental setup: drop old slot: %w", err)
	}
	var lsn string
	if err := e.db.QueryRowContext(ctx, "SELECT lsn::text FROM pg_create_logical_replication_slot($1, 'pgoutput')", e.slotName()).Scan(&lsn); err != nil {
		return "", fmt.Errorf("postgres: incremental setup: create slot (needs the REPLICATION privilege): %w", err)
	}
	return lsn, nil
}

// record is one line of an incremental backup.
type record struct {
	Op     string             `json:"op"` // begin, commit, insert, update, delete, truncate
	TS     string             `json:"ts,omitempty"`
	Table  string             `json:"table,omitempty"` // schema.name
	Tables []string           `json:"tables,omitempty"`
	Cols   []string           `json:"cols,omitempty"`
	Vals   []*string          `json:"vals,omitempty"`
	Key    []string           `json:"key,omitempty"` // key column names
	Old    map[string]*string `json:"old,omitempty"` // previous key values when an update changed them, or a delete's key
}

type relation struct {
	schema, name string
	cols         []string
	key          []bool
}

func (r *relation) qname() string { return r.schema + "." + r.name }

func (e *Engine) incrementalBackup(ctx context.Context, opts driver.BackupOptions) (driver.BackupResult, error) {
	if !e.walEnabled() {
		return driver.BackupResult{}, fmt.Errorf("postgres: incremental backups need the target options dump: native and wal: logical")
	}
	if e.db == nil {
		return driver.BackupResult{}, fmt.Errorf("postgres: incremental backup called before Connect")
	}
	slot := e.slotName()
	var behind sql.NullBool
	err := e.db.QueryRowContext(ctx, "SELECT $2::pg_lsn > confirmed_flush_lsn FROM pg_replication_slots WHERE slot_name = $1", slot, opts.Since).Scan(&behind)
	if err == sql.ErrNoRows {
		return driver.BackupResult{}, fmt.Errorf("postgres: replication slot %s is gone; take a new full backup", slot)
	}
	if err != nil {
		return driver.BackupResult{}, fmt.Errorf("postgres: incremental backup: %w", err)
	}
	if behind.Bool { // the previous backup was recorded, so the server may release what it covered
		if _, err := e.db.ExecContext(ctx, "SELECT pg_replication_slot_advance($1, $2::pg_lsn)", slot, opts.Since); err != nil {
			return driver.BackupResult{}, fmt.Errorf("postgres: incremental backup: %w", err)
		}
	}
	var head string
	if err := e.db.QueryRowContext(ctx, "SELECT pg_current_wal_flush_lsn()::text").Scan(&head); err != nil {
		return driver.BackupResult{}, fmt.Errorf("postgres: incremental backup: %w", err)
	}
	rows, err := e.db.QueryContext(ctx, "SELECT data FROM pg_logical_slot_peek_binary_changes($1, $2::pg_lsn, NULL, 'proto_version', '1', 'publication_names', $3)", slot, head, publication)
	if err != nil {
		return driver.BackupResult{}, fmt.Errorf("postgres: incremental backup: %w", err)
	}
	defer rows.Close()

	counting := &countingWriter{w: opts.Output}
	enc := json.NewEncoder(counting)
	rels := map[uint32]*relation{}
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return driver.BackupResult{}, fmt.Errorf("postgres: incremental backup: %w", err)
		}
		recs, err := decodeMessage(data, rels)
		if err != nil {
			return driver.BackupResult{}, err
		}
		for _, r := range recs {
			if err := enc.Encode(r); err != nil {
				return driver.BackupResult{}, fmt.Errorf("postgres: incremental backup: %w", err)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return driver.BackupResult{}, fmt.Errorf("postgres: incremental backup: %w", err)
	}
	return driver.BackupResult{BytesWritten: counting.n, Basis: head}, nil
}

// reader walks a pgoutput message.
type reader struct {
	b   []byte
	err error
}

func (r *reader) take(n int) []byte {
	if r.err != nil || len(r.b) < n {
		r.err = fmt.Errorf("postgres: truncated replication message")
		return make([]byte, n)
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}
func (r *reader) u8() byte    { return r.take(1)[0] }
func (r *reader) u16() uint16 { return binary.BigEndian.Uint16(r.take(2)) }
func (r *reader) u32() uint32 { return binary.BigEndian.Uint32(r.take(4)) }
func (r *reader) u64() uint64 { return binary.BigEndian.Uint64(r.take(8)) }
func (r *reader) cstring() string {
	i := 0
	for i < len(r.b) && r.b[i] != 0 {
		i++
	}
	if i == len(r.b) {
		r.err = fmt.Errorf("postgres: truncated replication message")
		return ""
	}
	s := string(r.b[:i])
	r.b = r.b[i+1:]
	return s
}

// tuple reads a TupleData: a value per column, nil for NULL, and ok=false
// for a TOASTed column the server did not resend because it is unchanged.
func (r *reader) tuple() (vals []*string, present []bool) {
	n := int(r.u16())
	for i := 0; i < n && r.err == nil; i++ {
		switch kind := r.u8(); kind {
		case 'n':
			vals, present = append(vals, nil), append(present, true)
		case 'u':
			vals, present = append(vals, nil), append(present, false)
		case 't':
			s := string(r.take(int(r.u32())))
			vals, present = append(vals, &s), append(present, true)
		default:
			r.err = fmt.Errorf("postgres: unsupported tuple column format %q", kind)
		}
	}
	return vals, present
}

var pgEpoch = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

func decodeMessage(data []byte, rels map[uint32]*relation) ([]record, error) {
	r := &reader{b: data}
	var out []record
	switch kind := r.u8(); kind {
	case 'B':
		r.u64()
		ts := pgEpoch.Add(time.Duration(int64(r.u64())) * time.Microsecond)
		out = append(out, record{Op: "begin", TS: ts.Format(time.RFC3339Nano)})
	case 'C':
		out = append(out, record{Op: "commit"})
	case 'R':
		id := r.u32()
		rel := &relation{schema: r.cstring(), name: r.cstring()}
		r.u8() // replica identity setting
		for i, n := 0, int(r.u16()); i < n && r.err == nil; i++ {
			rel.key = append(rel.key, r.u8()&1 == 1)
			rel.cols = append(rel.cols, r.cstring())
			r.u32() // type oid
			r.u32() // type modifier
		}
		rels[id] = rel
	case 'I', 'U', 'D':
		rel, ok := rels[r.u32()]
		if !ok {
			return nil, fmt.Errorf("postgres: replication message for an unknown relation")
		}
		rec := record{Table: rel.qname()}
		for i, k := range rel.key {
			if k {
				rec.Key = append(rec.Key, rel.cols[i])
			}
		}
		switch kind {
		case 'I':
			rec.Op = "insert"
			r.u8() // 'N'
			rec.Cols, rec.Vals = rowOf(rel, r)
		case 'U':
			rec.Op = "update"
			next := r.u8()
			if next == 'K' || next == 'O' {
				rec.Old = keyValues(rel, r)
				next = r.u8()
			}
			_ = next // 'N'
			rec.Cols, rec.Vals = rowOf(rel, r)
		case 'D':
			rec.Op = "delete"
			r.u8() // 'K' or 'O'
			rec.Old = keyValues(rel, r)
		}
		out = append(out, rec)
	case 'T':
		n := int(r.u32())
		r.u8()
		rec := record{Op: "truncate"}
		for i := 0; i < n && r.err == nil; i++ {
			if rel, ok := rels[r.u32()]; ok {
				rec.Tables = append(rec.Tables, rel.qname())
			}
		}
		out = append(out, rec)
	}
	if r.err != nil {
		return nil, r.err
	}
	return out, nil
}

// rowOf returns the columns of a tuple, leaving out unchanged TOASTed ones.
func rowOf(rel *relation, r *reader) ([]string, []*string) {
	vals, present := r.tuple()
	var cols []string
	var kept []*string
	for i := range vals {
		if i < len(rel.cols) && present[i] {
			cols, kept = append(cols, rel.cols[i]), append(kept, vals[i])
		}
	}
	return cols, kept
}

// keyValues returns the key columns of an old-row tuple.
func keyValues(rel *relation, r *reader) map[string]*string {
	vals, _ := r.tuple()
	out := map[string]*string{}
	for i := range vals {
		if i < len(rel.cols) && rel.key[i] {
			out[rel.cols[i]] = vals[i]
		}
	}
	return out
}

func literal(v *string) string {
	if v == nil {
		return "NULL"
	}
	return quoteLiteral(*v)
}

func qualified(table string) string {
	schema, name, _ := strings.Cut(table, ".")
	return quoteIdent(schema) + "." + quoteIdent(name)
}

// statement turns a record into SQL; "" means nothing to run.
func (r record) statement() string {
	switch r.Op {
	case "insert":
		cols := make([]string, len(r.Cols))
		vals := make([]string, len(r.Cols))
		for i, c := range r.Cols {
			cols[i], vals[i] = quoteIdent(c), literal(r.Vals[i])
		}
		stmt := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", qualified(r.Table), strings.Join(cols, ", "), strings.Join(vals, ", "))
		if len(r.Key) == 0 || len(r.Key) == len(r.Cols) { // no usable key to conflict on
			return stmt
		}
		isKey := map[string]bool{}
		keys := make([]string, len(r.Key))
		for i, k := range r.Key {
			isKey[k], keys[i] = true, quoteIdent(k)
		}
		var sets []string
		for _, c := range r.Cols {
			if !isKey[c] {
				sets = append(sets, quoteIdent(c)+" = EXCLUDED."+quoteIdent(c))
			}
		}
		return stmt + " ON CONFLICT (" + strings.Join(keys, ", ") + ") DO UPDATE SET " + strings.Join(sets, ", ")
	case "update":
		sets := make([]string, len(r.Cols))
		now := map[string]*string{}
		for i, c := range r.Cols {
			sets[i] = quoteIdent(c) + " = " + literal(r.Vals[i])
			now[c] = r.Vals[i]
		}
		if len(sets) == 0 {
			return ""
		}
		where := make([]string, len(r.Key))
		for i, k := range r.Key {
			v, ok := r.Old[k]
			if !ok {
				v = now[k]
			}
			where[i] = quoteIdent(k) + " IS NOT DISTINCT FROM " + literal(v)
		}
		return fmt.Sprintf("UPDATE %s SET %s WHERE %s", qualified(r.Table), strings.Join(sets, ", "), strings.Join(where, " AND "))
	case "delete":
		where := make([]string, len(r.Key))
		for i, k := range r.Key {
			where[i] = quoteIdent(k) + " IS NOT DISTINCT FROM " + literal(r.Old[k])
		}
		return fmt.Sprintf("DELETE FROM %s WHERE %s", qualified(r.Table), strings.Join(where, " AND "))
	case "truncate":
		names := make([]string, len(r.Tables))
		for i, t := range r.Tables {
			names[i] = qualified(t)
		}
		return "TRUNCATE " + strings.Join(names, ", ")
	}
	return ""
}

// ApplyIncrement replays an incremental backup transaction by transaction,
// stopping before the first one that committed after opts.Until.
func (e *Engine) ApplyIncrement(ctx context.Context, opts driver.ApplyOptions) error {
	if e.db == nil {
		return fmt.Errorf("postgres: apply incremental called before Connect")
	}
	conn, err := e.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("postgres: apply incremental: %w", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "SET standard_conforming_strings = on"); err != nil {
		return fmt.Errorf("postgres: apply incremental: %w", err)
	}
	open := false
	defer func() {
		if open {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()
	dec := json.NewDecoder(opts.Input)
	for {
		var r record
		if err := dec.Decode(&r); err == io.EOF {
			return nil
		} else if err != nil {
			return fmt.Errorf("postgres: apply incremental: corrupt backup: %w", err)
		}
		stmt := r.statement()
		switch r.Op {
		case "begin":
			if ts, err := time.Parse(time.RFC3339Nano, r.TS); err == nil && !opts.Until.IsZero() && ts.After(opts.Until) {
				return nil
			}
			stmt, open = "BEGIN", true
		case "commit":
			stmt, open = "COMMIT", false
		}
		if stmt == "" {
			continue
		}
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("postgres: apply incremental: %s: %w", abbreviate(stmt), err)
		}
	}
}
