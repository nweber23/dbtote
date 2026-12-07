package mysql

import (
	"reflect"
	"strings"
	"testing"
)

func split(t *testing.T, in string) []string {
	t.Helper()
	var got []string
	if err := splitStatements(strings.NewReader(in), func(s string) error { got = append(got, s); return nil }); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSplitStatements_QuotesAndComments(t *testing.T) {
	got := split(t, "-- header\n/*!40101 SET NAMES utf8 */;\nINSERT INTO t VALUES ('a;b', 'it''s', \"x;y\", 'c\\';d');\n-- trailing\nSELECT `we;ird`; /* c; */ SELECT 2;\n-- end\n")
	want := []string{
		"-- header\n/*!40101 SET NAMES utf8 */",
		"INSERT INTO t VALUES ('a;b', 'it''s', \"x;y\", 'c\\';d')",
		"-- trailing\nSELECT `we;ird`",
		"/* c; */ SELECT 2",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestSplitStatements_Delimiter(t *testing.T) {
	got := split(t, "DELIMITER ;;\nCREATE TRIGGER t BEFORE INSERT ON x FOR EACH ROW BEGIN SET @a=1; SET @b=2; END ;;\nDELIMITER ;\nSELECT 1;\n")
	want := []string{
		"CREATE TRIGGER t BEFORE INSERT ON x FOR EACH ROW BEGIN SET @a=1; SET @b=2; END",
		"SELECT 1",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestSplitStatements_MultilineStringAndNoTrailingSemicolon(t *testing.T) {
	got := split(t, "INSERT INTO t VALUES ('line1\nline2; still');\nSELECT 3")
	if len(got) != 2 || !strings.Contains(got[0], "line2; still") || got[1] != "SELECT 3" {
		t.Errorf("got %q", got)
	}
}
