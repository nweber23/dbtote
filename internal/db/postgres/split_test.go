package postgres

import (
	"io"
	"reflect"
	"strings"
	"testing"
)

type stmt struct{ sql, data string }

func split(t *testing.T, in string) []stmt {
	t.Helper()
	var got []stmt
	err := splitStatements(strings.NewReader(in), func(s string, d io.Reader) error {
		var data string
		if d != nil {
			b, _ := io.ReadAll(d)
			data = string(b)
		}
		got = append(got, stmt{s, data})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSplitStatements_QuotesCommentsAndDollarBodies(t *testing.T) {
	in := "-- header\nSET a = 'x;y';\n" +
		"CREATE FUNCTION f() RETURNS int AS $fn$ BEGIN RETURN 1; END; $fn$ LANGUAGE plpgsql;\n" +
		"SELECT \"we;ird\", E'it\\'s;', $$a;b$$; /* c; /* nested; */ */ SELECT 2;\n-- end\n"
	got := split(t, in)
	if len(got) != 4 {
		t.Fatalf("got %d statements: %q", len(got), got)
	}
	if !strings.Contains(got[1].sql, "RETURN 1; END;") || !strings.HasSuffix(got[1].sql, "plpgsql") {
		t.Errorf("function body split wrongly: %q", got[1].sql)
	}
	if !strings.Contains(got[2].sql, `E'it\'s;'`) || !strings.Contains(got[2].sql, "$$a;b$$") {
		t.Errorf("quoting handled wrongly: %q", got[2].sql)
	}
	if !strings.HasSuffix(got[3].sql, "SELECT 2") {
		t.Errorf("nested comment handled wrongly: %q", got[3].sql)
	}
}

func TestSplitStatements_CopyData(t *testing.T) {
	in := "-- dbtote:table public.t\nCOPY public.t (id, v) FROM stdin;\n1\ta;b\n2\t\\N\n\\.\nSELECT 1;\n"
	got := split(t, in)
	want := []stmt{
		{"-- dbtote:table public.t\nCOPY public.t (id, v) FROM stdin", "1\ta;b\n2\t\\N\n"},
		{"SELECT 1", ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestSplitStatements_UnreadCopyDataIsSkipped(t *testing.T) {
	var sqls []string
	in := "COPY t FROM stdin;\nrow;1\n\\.\nSELECT 2;\n"
	err := splitStatements(strings.NewReader(in), func(s string, d io.Reader) error {
		sqls = append(sqls, s)
		return nil // never reads d
	})
	if err != nil || len(sqls) != 2 || sqls[1] != "SELECT 2" {
		t.Errorf("got %q, %v", sqls, err)
	}
}
