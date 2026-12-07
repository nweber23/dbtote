package azure

import "testing"

func TestKey(t *testing.T) {
	if got := (&Backend{prefix: "backups/"}).key("a.sql.gz"); got != "backups/a.sql.gz" {
		t.Errorf("got %q", got)
	}
	if got := (&Backend{}).key("a.sql.gz"); got != "a.sql.gz" {
		t.Errorf("got %q", got)
	}
}

func TestNew_RequiresContainer(t *testing.T) {
	if _, err := New("acct", "", ""); err == nil {
		t.Error("expected error for missing container")
	}
}

func TestNew_RequiresAccountWithoutConnectionString(t *testing.T) {
	t.Setenv("AZURE_STORAGE_CONNECTION_STRING", "")
	if _, err := New("", "c", ""); err == nil {
		t.Error("expected error for missing account")
	}
}
