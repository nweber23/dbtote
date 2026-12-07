package mysql

import (
	"archive/tar"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/nweber23/dbtote/internal/driver"
)

// Incremental backups copy the binary log files written since the previous
// backup into a tar, with a manifest naming them in order and the position
// in the first file to start from. They need dump: native (so the full
// backup records the binlog position it is consistent with), a server with
// binary logging on, the REPLICATION SLAVE privilege, and MySQL's own
// mysqlbinlog client. Restoring them additionally needs the mysql client.
// The MariaDB client shipped as "mysql-client" on Debian cannot read MySQL 8
// binary logs.

const manifestName = "manifest.json"

var binlogFileName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

type manifest struct {
	Files    []string `json:"files"`
	StartPos int64    `json:"start_pos"` // position in Files[0] to replay from
}

// parseBasis splits a "file:position" basis pointer.
func parseBasis(s string) (string, int64, error) {
	i := strings.LastIndex(s, ":")
	if i <= 0 {
		return "", 0, fmt.Errorf("mysql: malformed binlog basis %q", s)
	}
	pos, err := strconv.ParseInt(s[i+1:], 10, 64)
	if err != nil {
		return "", 0, fmt.Errorf("mysql: malformed binlog basis %q", s)
	}
	return s[:i], pos, nil
}

// binlogPosition returns the current binary log file and position, or ok=false
// when binary logging is off.
func binlogPosition(ctx context.Context, conn *sql.Conn) (string, bool) {
	for _, stmt := range []string{"SHOW BINARY LOG STATUS", "SHOW MASTER STATUS"} { // the first replaced the second in 8.4
		rows, err := queryStrings(ctx, conn, stmt)
		if err == nil && len(rows) > 0 && len(rows[0]) >= 2 {
			return rows[0][0] + ":" + rows[0][1], true
		}
	}
	return "", false
}

func (e *Engine) mysqlbinlogBase() []string {
	return []string{"--protocol=TCP", "--host=" + e.cfg.Host, fmt.Sprintf("--port=%d", e.cfg.Port), "--user=" + e.cfg.User}
}

func (e *Engine) incrementalBackup(ctx context.Context, opts driver.BackupOptions) (driver.BackupResult, error) {
	if !e.native() {
		return driver.BackupResult{}, fmt.Errorf("mysql: incremental backups need the target option dump: native")
	}
	if e.db == nil {
		return driver.BackupResult{}, fmt.Errorf("mysql: incremental backup called before Connect")
	}
	sinceFile, sincePos, err := parseBasis(opts.Since)
	if err != nil {
		return driver.BackupResult{}, err
	}
	conn, err := e.db.Conn(ctx)
	if err != nil {
		return driver.BackupResult{}, fmt.Errorf("mysql: incremental backup: %w", err)
	}
	defer conn.Close()

	// Rotate so every file we copy is closed and complete; the new file is the next basis.
	if _, err := conn.ExecContext(ctx, "FLUSH BINARY LOGS"); err != nil {
		return driver.BackupResult{}, fmt.Errorf("mysql: incremental backup: flush binary logs (is binary logging on, and is the RELOAD privilege granted?): %w", err)
	}
	logs, err := queryStrings(ctx, conn, "SHOW BINARY LOGS")
	if err != nil {
		return driver.BackupResult{}, fmt.Errorf("mysql: incremental backup: %w", err)
	}
	if len(logs) < 2 {
		return driver.BackupResult{}, fmt.Errorf("mysql: incremental backup: no closed binary logs after rotation")
	}
	current := logs[len(logs)-1][0]
	var files []string
	found := false
	for _, l := range logs[:len(logs)-1] {
		if l[0] == sinceFile {
			found = true
		}
		if found {
			files = append(files, l[0])
		}
	}
	if !found {
		return driver.BackupResult{}, fmt.Errorf("mysql: incremental backup: binary log %s is gone (purged or expired); take a new full backup", sinceFile)
	}

	tmp, err := os.MkdirTemp("", "dbtote-binlog-")
	if err != nil {
		return driver.BackupResult{}, fmt.Errorf("mysql: incremental backup: %w", err)
	}
	defer os.RemoveAll(tmp)
	for _, f := range files {
		args := append(e.mysqlbinlogBase(), "--read-from-remote-server", "--raw", "--result-file=./", f)
		cmd := exec.CommandContext(ctx, "mysqlbinlog", args...)
		cmd.Dir = tmp
		cmd.Env = append(os.Environ(), "MYSQL_PWD="+e.cfg.Password)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return driver.BackupResult{}, fmt.Errorf("mysqlbinlog: %w: %s", err, stderr.String())
		}
	}

	counting := &countingWriter{w: opts.Output}
	tw := tar.NewWriter(counting)
	mf, _ := json.Marshal(manifest{Files: files, StartPos: sincePos})
	if err := writeTarFile(tw, manifestName, bytes.NewReader(mf), int64(len(mf))); err != nil {
		return driver.BackupResult{}, err
	}
	for _, f := range files {
		fh, err := os.Open(filepath.Join(tmp, f))
		if err != nil {
			return driver.BackupResult{}, fmt.Errorf("mysql: incremental backup: %w", err)
		}
		st, _ := fh.Stat()
		err = writeTarFile(tw, f, fh, st.Size())
		fh.Close()
		if err != nil {
			return driver.BackupResult{}, err
		}
	}
	if err := tw.Close(); err != nil {
		return driver.BackupResult{}, fmt.Errorf("mysql: incremental backup: %w", err)
	}
	return driver.BackupResult{BytesWritten: counting.n, Basis: current + ":4"}, nil
}

func writeTarFile(tw *tar.Writer, name string, r io.Reader, size int64) error {
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: size, Typeflag: tar.TypeReg}); err != nil {
		return fmt.Errorf("mysql: write tar header: %w", err)
	}
	if _, err := io.Copy(tw, r); err != nil {
		return fmt.Errorf("mysql: write tar body: %w", err)
	}
	return nil
}

// ApplyIncrement replays an incremental backup with mysqlbinlog | mysql.
func (e *Engine) ApplyIncrement(ctx context.Context, opts driver.ApplyOptions) error {
	tmp, err := os.MkdirTemp("", "dbtote-binlog-")
	if err != nil {
		return fmt.Errorf("mysql: apply incremental: %w", err)
	}
	defer os.RemoveAll(tmp)

	var mf manifest
	tr := tar.NewReader(opts.Input)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("mysql: apply incremental: read tar: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg || !binlogFileName.MatchString(hdr.Name) {
			return fmt.Errorf("mysql: apply incremental: unexpected entry %q in backup", hdr.Name)
		}
		if hdr.Name == manifestName {
			if err := json.NewDecoder(tr).Decode(&mf); err != nil {
				return fmt.Errorf("mysql: apply incremental: bad manifest: %w", err)
			}
			continue
		}
		out, err := os.OpenFile(filepath.Join(tmp, hdr.Name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return fmt.Errorf("mysql: apply incremental: %w", err)
		}
		_, err = io.Copy(out, tr)
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return fmt.Errorf("mysql: apply incremental: %w", err)
		}
	}
	if len(mf.Files) == 0 {
		return fmt.Errorf("mysql: apply incremental: backup has no manifest or no binary logs")
	}
	for _, f := range mf.Files {
		if !binlogFileName.MatchString(f) {
			return fmt.Errorf("mysql: apply incremental: bad file name %q in manifest", f)
		}
	}

	binArgs := []string{"--database=" + opts.Database}
	if mf.StartPos > 4 {
		binArgs = append(binArgs, "--start-position="+strconv.FormatInt(mf.StartPos, 10))
	}
	if !opts.Until.IsZero() {
		// mysqlbinlog reads this in its local time zone, which is pinned to UTC below.
		binArgs = append(binArgs, "--stop-datetime="+opts.Until.UTC().Format("2006-01-02 15:04:05"))
	}
	binArgs = append(binArgs, mf.Files...)

	binlog := exec.CommandContext(ctx, "mysqlbinlog", binArgs...)
	binlog.Dir = tmp
	binlog.Env = append(os.Environ(), "TZ=UTC")
	client := exec.CommandContext(ctx, "mysql", "--protocol=TCP", "--host="+e.cfg.Host, fmt.Sprintf("--port=%d", e.cfg.Port), "--user="+e.cfg.User, opts.Database)
	client.Env = append(os.Environ(), "MYSQL_PWD="+e.cfg.Password)
	pr, pw, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("mysql: apply incremental: %w", err)
	}
	binlog.Stdout, client.Stdin = pw, pr
	var binErr, cliErr bytes.Buffer
	binlog.Stderr, client.Stderr = &binErr, &cliErr
	startErr := client.Start()
	if startErr == nil {
		if startErr = binlog.Start(); startErr != nil {
			_ = client.Process.Kill()
			_ = client.Wait()
		}
	}
	pw.Close() // the children hold their own copies; closing ours lets mysql see EOF
	pr.Close()
	if startErr != nil {
		return fmt.Errorf("mysql: apply incremental: %w", startErr)
	}
	binWait := binlog.Wait()
	cliWait := client.Wait()
	if binWait != nil {
		return fmt.Errorf("mysqlbinlog: %w: %s", binWait, binErr.String())
	}
	if cliWait != nil {
		return fmt.Errorf("mysql: %w: %s", cliWait, cliErr.String())
	}
	return nil
}
