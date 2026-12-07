package backupjob

import (
	"fmt"
	"time"
)

// ResolveChain picks the backups to restore, oldest first, to reach the
// state at `until` (zero means the latest): the newest full backup at or
// before it, then the newest differential after that full (it already
// covers everything between), then every incremental after the last of
// those. Records must be ordered by timestamp ascending.
func ResolveChain(records []BackupRecord, until time.Time) ([]BackupRecord, error) {
	within := func(r BackupRecord) bool { return until.IsZero() || !r.Timestamp.After(until) }

	full := -1
	for i, r := range records {
		if r.Type == "full" && within(r) {
			full = i
		}
	}
	if full < 0 {
		return nil, fmt.Errorf("backupjob: no full backup at or before %s", until.Format(time.RFC3339))
	}
	chain := []BackupRecord{records[full]}

	diff := -1
	for i := full + 1; i < len(records); i++ {
		if records[i].Type == "differential" && within(records[i]) {
			diff = i
		}
	}
	start := full
	if diff >= 0 {
		chain = append(chain, records[diff])
		start = diff
	}
	for _, r := range records[start+1:] {
		if r.Type == "incremental" && within(r) {
			chain = append(chain, r)
		}
	}
	return chain, nil
}

// LatestFor returns the newest backup the next incremental or differential
// should build on: for a differential the last full, for an incremental the
// last backup of any kind. Records must be ordered by timestamp ascending.
func LatestFor(records []BackupRecord, backupType string) (BackupRecord, error) {
	for i := len(records) - 1; i >= 0; i-- {
		r := records[i]
		if backupType == "differential" && r.Type != "full" {
			continue
		}
		if r.BasisPointer == "" {
			return BackupRecord{}, fmt.Errorf("backupjob: latest backup %s has no incremental basis (the engine or dump mode may not record one); take a new full backup first", r.Filename)
		}
		return r, nil
	}
	return BackupRecord{}, fmt.Errorf("backupjob: no earlier full backup to base a %s backup on", backupType)
}
