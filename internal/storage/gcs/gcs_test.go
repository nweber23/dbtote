package gcs

import (
	"context"
	"testing"
)

func TestKey(t *testing.T) {
	if got := (&Backend{prefix: "backups/"}).key("a.sql.gz"); got != "backups/a.sql.gz" {
		t.Errorf("got %q", got)
	}
	if got := (&Backend{}).key("a.sql.gz"); got != "a.sql.gz" {
		t.Errorf("got %q", got)
	}
}

func TestNew_RequiresBucket(t *testing.T) {
	if _, err := New(context.Background(), "", ""); err == nil {
		t.Error("expected error for missing bucket")
	}
}
