package mongodb

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"

	"github.com/nweber23/dbtote/internal/driver"
)

func TestTimestampBasis_RoundTrip(t *testing.T) {
	ts := primitive.Timestamp{T: 1700000000, I: 7}
	got, err := parseTS(formatTS(ts))
	if err != nil || got != ts {
		t.Fatalf("parseTS(formatTS(%v)) = %v, %v", ts, got, err)
	}
}

func TestParseTS_RejectsMalformedBasis(t *testing.T) {
	for _, s := range []string{"", "12", "a:b", "1:", ":1", "1:2:3x", "99999999999:1"} {
		if _, err := parseTS(s); err == nil {
			t.Errorf("parseTS(%q) = nil error, want one", s)
		}
	}
}

func marshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := bson.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestReadBSON_ReadsConcatenatedDocumentsThenEOF(t *testing.T) {
	var buf bytes.Buffer
	buf.Write(marshal(t, bson.D{{Key: "a", Value: 1}}))
	buf.Write(marshal(t, bson.D{{Key: "b", Value: "two"}}))
	for _, want := range []string{"a", "b"} {
		doc, err := readBSON(&buf)
		if err != nil {
			t.Fatalf("readBSON: %v", err)
		}
		if _, err := doc.LookupErr(want); err != nil {
			t.Errorf("document missing key %q: %v", want, err)
		}
	}
	if _, err := readBSON(&buf); err != io.EOF {
		t.Errorf("readBSON at end = %v, want io.EOF", err)
	}
}

func TestReadBSON_DetectsCorruptAndTruncatedInput(t *testing.T) {
	if _, err := readBSON(bytes.NewReader([]byte{2, 0, 0, 0})); err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Errorf("tiny size: err = %v, want corrupt", err)
	}
	if _, err := readBSON(bytes.NewReader([]byte{0xff, 0xff, 0xff, 0x7f})); err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Errorf("huge size: err = %v, want corrupt", err)
	}
	full := marshal(t, bson.D{{Key: "a", Value: 1}})
	if _, err := readBSON(bytes.NewReader(full[:len(full)-2])); err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Errorf("cut document: err = %v, want truncated", err)
	}
}

func TestApplyOpFromEntry_DropsReplicationBookkeeping(t *testing.T) {
	entry := marshal(t, bson.D{
		{Key: "op", Value: "i"}, {Key: "ns", Value: "shop.items"}, {Key: "o", Value: bson.D{{Key: "_id", Value: 1}}},
		{Key: "ts", Value: primitive.Timestamp{T: 1, I: 1}}, {Key: "t", Value: int64(1)}, {Key: "v", Value: int64(2)},
		{Key: "wall", Value: primitive.DateTime(0)}, {Key: "ui", Value: primitive.Binary{Data: []byte{1}}},
	})
	op, err := applyOpFromEntry(entry)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, kv := range op {
		keys = append(keys, kv.Key)
	}
	if got := strings.Join(keys, ","); got != "op,ns,o" {
		t.Errorf("kept keys = %s, want op,ns,o", got)
	}
	if _, err := applyOpFromEntry([]byte{1, 2, 3}); err == nil {
		t.Error("expected an error for a corrupt entry")
	}
}

func TestTolerable_OnlyDuplicateKeyErrors(t *testing.T) {
	if !tolerable(mongo.CommandError{Code: 11000, Message: "dup"}) {
		t.Error("a duplicate key command error should be tolerated")
	}
	if !tolerable(errors.New("write error: E11000 duplicate key")) {
		t.Error("an E11000 message should be tolerated")
	}
	if tolerable(mongo.CommandError{Code: 2, Message: "bad value"}) || tolerable(errors.New("connection reset")) {
		t.Error("other errors must not be tolerated")
	}
}

func TestIncrementalBackupAndApply_RequireConnect(t *testing.T) {
	e := &Engine{}
	if _, err := e.incrementalBackup(context.Background(), driver.BackupOptions{Type: "incremental", Since: "1:1"}); err == nil {
		t.Error("incrementalBackup before Connect should fail")
	}
	if err := e.ApplyIncrement(context.Background(), driver.ApplyOptions{Input: bytes.NewReader(nil)}); err == nil {
		t.Error("ApplyIncrement before Connect should fail")
	}
}
