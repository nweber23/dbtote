package postgres

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

func cstr(s string) []byte { return append([]byte(s), 0) }

func be32(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }

func textCol(s string) []byte { return append(append([]byte{'t'}, be32(uint32(len(s)))...), s...) }

func TestDecodeMessage_InsertUpdateDelete(t *testing.T) {
	rels := map[uint32]*relation{}
	relMsg := bytes.Join([][]byte{{'R'}, be32(7), cstr("public"), cstr("items"), {'d'}, {0, 2},
		{1}, cstr("id"), be32(23), be32(0xffffffff),
		{0}, cstr("name"), be32(25), be32(0xffffffff)}, nil)
	if recs, err := decodeMessage(relMsg, rels); err != nil || len(recs) != 0 {
		t.Fatalf("relation: %v %v", recs, err)
	}

	ins := bytes.Join([][]byte{{'I'}, be32(7), {'N'}, {0, 2}, textCol("1"), textCol("it's")}, nil)
	recs, err := decodeMessage(ins, rels)
	if err != nil || len(recs) != 1 {
		t.Fatalf("insert: %v %v", recs, err)
	}
	want := `INSERT INTO "public"."items" ("id", "name") VALUES ('1', 'it''s') ON CONFLICT ("id") DO UPDATE SET "name" = EXCLUDED."name"`
	if got := recs[0].statement(); got != want {
		t.Errorf("insert SQL = %s, want %s", got, want)
	}

	// An update that changes the key carries the old key, and an unchanged TOAST column is skipped.
	upd := bytes.Join([][]byte{{'U'}, be32(7), {'K'}, {0, 2}, textCol("1"), {'n'}, {'N'}, {0, 2}, textCol("2"), {'u'}}, nil)
	recs, err = decodeMessage(upd, rels)
	if err != nil {
		t.Fatal(err)
	}
	want = `UPDATE "public"."items" SET "id" = '2' WHERE "id" IS NOT DISTINCT FROM '1'`
	if got := recs[0].statement(); got != want {
		t.Errorf("update SQL = %s, want %s", got, want)
	}

	del := bytes.Join([][]byte{{'D'}, be32(7), {'K'}, {0, 2}, textCol("2"), {'n'}}, nil)
	recs, err = decodeMessage(del, rels)
	if err != nil {
		t.Fatal(err)
	}
	want = `DELETE FROM "public"."items" WHERE "id" IS NOT DISTINCT FROM '2'`
	if got := recs[0].statement(); got != want {
		t.Errorf("delete SQL = %s, want %s", got, want)
	}
}

func TestDecodeMessage_TruncatedIsAnError(t *testing.T) {
	if _, err := decodeMessage([]byte{'I', 0, 0}, map[uint32]*relation{}); err == nil {
		t.Error("expected an error for a truncated message")
	}
}

func TestRecordStatement_TruncateAndNullKey(t *testing.T) {
	if got := (record{Op: "truncate", Tables: []string{"public.a", "s.b"}}).statement(); got != `TRUNCATE "public"."a", "s"."b"` {
		t.Errorf("truncate SQL = %s", got)
	}
	r := record{Op: "insert", Table: "public.t", Cols: []string{"a"}, Vals: []*string{nil}}
	if got := r.statement(); !strings.HasSuffix(got, "VALUES (NULL)") {
		t.Errorf("insert without a key = %s", got)
	}
}

func TestSlotName(t *testing.T) {
	e := &Engine{}
	e.cfg.Database = "My-Shop.DB"
	if got := e.slotName(); got != "dbtote_my_shop_db" {
		t.Errorf("slotName() = %q", got)
	}
}
