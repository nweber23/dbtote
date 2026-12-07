package backupjob

import (
	"testing"
	"time"
)

func rec(name, typ string, hour int, basis string) BackupRecord {
	return BackupRecord{Filename: name, Type: typ, Timestamp: time.Date(2026, 1, 1, hour, 0, 0, 0, time.UTC), BasisPointer: basis}
}

func names(rs []BackupRecord) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Filename)
	}
	return out
}

func TestResolveChain(t *testing.T) {
	records := []BackupRecord{
		rec("f1", "full", 1, "a"), rec("i1", "incremental", 2, "b"),
		rec("f2", "full", 3, "c"), rec("i2", "incremental", 4, "d"), rec("d1", "differential", 5, "e"), rec("i3", "incremental", 6, "f"), rec("i4", "incremental", 7, "g"),
	}
	cases := []struct {
		hour int
		want []string
	}{
		{0, []string{"f2", "d1", "i3", "i4"}}, // latest: the differential supersedes i2
		{7, []string{"f2", "d1", "i3", "i4"}},
		{6, []string{"f2", "d1", "i3"}},
		{4, []string{"f2", "i2"}},
		{2, []string{"f1", "i1"}},
		{1, []string{"f1"}},
	}
	for _, c := range cases {
		var until time.Time
		if c.hour > 0 {
			until = time.Date(2026, 1, 1, c.hour, 0, 0, 0, time.UTC)
		}
		got, err := ResolveChain(records, until)
		if err != nil {
			t.Fatalf("hour %d: %v", c.hour, err)
		}
		if g := names(got); len(g) != len(c.want) || func() bool {
			for i := range g {
				if g[i] != c.want[i] {
					return true
				}
			}
			return false
		}() {
			t.Errorf("hour %d: got %v, want %v", c.hour, g, c.want)
		}
	}
}

func TestResolveChain_NoFullBeforePointInTime(t *testing.T) {
	records := []BackupRecord{rec("f1", "full", 5, "a")}
	if _, err := ResolveChain(records, time.Date(2026, 1, 1, 2, 0, 0, 0, time.UTC)); err == nil {
		t.Error("expected an error when no full backup precedes the requested time")
	}
}

func TestLatestFor(t *testing.T) {
	records := []BackupRecord{rec("f1", "full", 1, "a"), rec("i1", "incremental", 2, "b")}
	if r, err := LatestFor(records, "incremental"); err != nil || r.Filename != "i1" {
		t.Errorf("incremental: %v, %v", r.Filename, err)
	}
	if r, err := LatestFor(records, "differential"); err != nil || r.Filename != "f1" {
		t.Errorf("differential: %v, %v", r.Filename, err)
	}
	if _, err := LatestFor([]BackupRecord{rec("f", "full", 1, "")}, "incremental"); err == nil {
		t.Error("expected an error when the latest backup has no basis")
	}
	if _, err := LatestFor(nil, "incremental"); err == nil {
		t.Error("expected an error with no backups")
	}
}
