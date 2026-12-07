package mongodb

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/nweber23/dbtote/internal/driver"
)

// Incremental backups are slices of the replica set oplog: every entry for
// the target database with since < ts <= head, written as concatenated BSON
// documents. Each slice is exact, so consecutive increments never overlap.
// They need a replica set (only replica set members keep an oplog) and are
// replayed with applyOps. Operations inside multi-document transactions are
// not captured.

const applyBatch = 500

func (e *Engine) oplog() *mongo.Collection {
	return e.client.Database("local").Collection("oplog.rs")
}

func formatTS(ts primitive.Timestamp) string { return fmt.Sprintf("%d:%d", ts.T, ts.I) }

func parseTS(s string) (primitive.Timestamp, error) {
	t, i, ok := strings.Cut(s, ":")
	tv, err1 := strconv.ParseUint(t, 10, 32)
	iv, err2 := strconv.ParseUint(i, 10, 32)
	if !ok || err1 != nil || err2 != nil {
		return primitive.Timestamp{}, fmt.Errorf("mongodb: malformed oplog basis %q", s)
	}
	return primitive.Timestamp{T: uint32(tv), I: uint32(iv)}, nil
}

// oplogEnd returns the timestamp of the newest (head=true) or oldest oplog entry.
func (e *Engine) oplogEnd(ctx context.Context, head bool) (primitive.Timestamp, error) {
	order := 1
	if head {
		order = -1
	}
	var entry struct {
		TS primitive.Timestamp `bson:"ts"`
	}
	err := e.oplog().FindOne(ctx, bson.D{}, options.FindOne().SetSort(bson.D{{Key: "$natural", Value: order}}).SetProjection(bson.D{{Key: "ts", Value: 1}})).Decode(&entry)
	if err != nil {
		return primitive.Timestamp{}, err
	}
	return entry.TS, nil
}

func (e *Engine) incrementalBackup(ctx context.Context, opts driver.BackupOptions) (driver.BackupResult, error) {
	if e.client == nil {
		return driver.BackupResult{}, fmt.Errorf("mongodb: incremental backup called before Connect")
	}
	since, err := parseTS(opts.Since)
	if err != nil {
		return driver.BackupResult{}, err
	}
	head, err := e.oplogEnd(ctx, true)
	if err != nil {
		return driver.BackupResult{}, fmt.Errorf("mongodb: incremental backup needs a replica set with a readable oplog: %w", err)
	}
	oldest, err := e.oplogEnd(ctx, false)
	if err != nil {
		return driver.BackupResult{}, fmt.Errorf("mongodb: incremental backup: %w", err)
	}
	if primitive.CompareTimestamp(oldest, since) > 0 {
		return driver.BackupResult{}, fmt.Errorf("mongodb: the oplog no longer reaches back to %s (oldest entry %s); take a new full backup", opts.Since, formatTS(oldest))
	}

	filter := bson.D{
		{Key: "ts", Value: bson.D{{Key: "$gt", Value: since}, {Key: "$lte", Value: head}}},
		{Key: "ns", Value: bson.D{{Key: "$regex", Value: "^" + regexp.QuoteMeta(opts.Database) + `\.`}}},
	}
	cur, err := e.oplog().Find(ctx, filter, options.Find().SetSort(bson.D{{Key: "$natural", Value: 1}}))
	if err != nil {
		return driver.BackupResult{}, fmt.Errorf("mongodb: incremental backup: %w", err)
	}
	defer cur.Close(ctx)
	var n int64
	for cur.Next(ctx) {
		w, err := opts.Output.Write(cur.Current)
		n += int64(w)
		if err != nil {
			return driver.BackupResult{}, fmt.Errorf("mongodb: incremental backup: %w", err)
		}
	}
	if err := cur.Err(); err != nil {
		return driver.BackupResult{}, fmt.Errorf("mongodb: incremental backup: %w", err)
	}
	return driver.BackupResult{BytesWritten: n, Basis: formatTS(head)}, nil
}

// readBSON reads one length-prefixed BSON document, or io.EOF at a clean end.
func readBSON(r io.Reader) (bson.Raw, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return nil, err // io.EOF when nothing is left
	}
	size := binary.LittleEndian.Uint32(lenBuf[:])
	if size < 5 || size > 48<<20 {
		return nil, fmt.Errorf("mongodb: corrupt oplog backup (document size %d)", size)
	}
	doc := make([]byte, size)
	copy(doc, lenBuf[:])
	if _, err := io.ReadFull(r, doc[4:]); err != nil {
		return nil, fmt.Errorf("mongodb: truncated oplog backup: %w", err)
	}
	return bson.Raw(doc), nil
}

// ApplyIncrement replays an oplog slice with applyOps, stopping after the
// last entry whose timestamp is at or before opts.Until.
func (e *Engine) ApplyIncrement(ctx context.Context, opts driver.ApplyOptions) error {
	if e.client == nil {
		return fmt.Errorf("mongodb: apply incremental called before Connect")
	}
	var batch bson.A
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		defer func() { batch = batch[:0] }()
		if err := e.applyOps(ctx, batch); err == nil {
			return nil
		}
		// A batch fails as a whole on e.g. a duplicate key (writes made while the full
		// backup ran are in it and in the oplog), so retry one at a time and tolerate those.
		for _, op := range batch {
			if err := e.applyOps(ctx, bson.A{op}); err != nil && !tolerable(err) {
				return err
			}
		}
		return nil
	}
	for {
		raw, err := readBSON(opts.Input)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if sec, _, ok := raw.Lookup("ts").TimestampOK(); ok && !opts.Until.IsZero() && int64(sec) > opts.Until.Unix() {
			break
		}
		op, err := applyOpFromEntry(raw)
		if err != nil {
			return err
		}
		batch = append(batch, op)
		if len(batch) >= applyBatch {
			if err := flush(); err != nil {
				return fmt.Errorf("mongodb: apply incremental: %w", err)
			}
		}
	}
	if err := flush(); err != nil {
		return fmt.Errorf("mongodb: apply incremental: %w", err)
	}
	return nil
}

// applyOpFromEntry turns an oplog entry into an applyOps operation, dropping
// the replication bookkeeping fields (and the collection UUID, which differs
// on a restored database; the namespace identifies the collection).
func applyOpFromEntry(raw bson.Raw) (bson.D, error) {
	var entry bson.D
	if err := bson.Unmarshal(raw, &entry); err != nil {
		return nil, fmt.Errorf("mongodb: corrupt oplog entry: %w", err)
	}
	op := make(bson.D, 0, len(entry))
	for _, kv := range entry {
		switch kv.Key {
		case "ts", "t", "v", "wall", "ui", "lsid", "txnNumber", "stmtId", "prevOpTime", "h", "fromMigrate":
		default:
			op = append(op, kv)
		}
	}
	return op, nil
}

func (e *Engine) applyOps(ctx context.Context, ops bson.A) error {
	var res bson.M
	err := e.client.Database("admin").RunCommand(ctx, bson.D{{Key: "applyOps", Value: ops}}).Decode(&res)
	if err != nil {
		return err
	}
	if ok, _ := res["ok"].(float64); ok != 1 {
		return fmt.Errorf("applyOps failed: %v", res)
	}
	return nil
}

// tolerable reports errors that mean "this operation was already applied".
func tolerable(err error) bool {
	var ce mongo.CommandError
	if asCommandError(err, &ce) && ce.Code == 11000 { // duplicate key
		return true
	}
	return strings.Contains(err.Error(), "E11000")
}

func asCommandError(err error, target *mongo.CommandError) bool {
	ce, ok := err.(mongo.CommandError)
	if ok {
		*target = ce
	}
	return ok
}
