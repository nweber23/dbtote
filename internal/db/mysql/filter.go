package mysql

import (
	"bufio"
	"bytes"
	"io"
	"regexp"
)

var (
	tableMarker = regexp.MustCompile("^-- Table structure for table `([^`]+)`")
	dumpTrailer = []byte("/*!40103 SET TIME_ZONE=@OLD_TIME_ZONE */;")
)

// filterTables streams a mysqldump through, keeping the header, the trailer
// and only the sections of the named tables. mysqldump emits one
// "-- Table structure for table `x`" section per table, covering its
// CREATE TABLE and INSERT statements, so cutting on those markers is exact.
func filterTables(in io.Reader, tables []string) *io.PipeReader {
	want := make(map[string]bool, len(tables))
	for _, t := range tables {
		want[t] = true
	}
	pr, pw := io.Pipe()
	go func() {
		br := bufio.NewReaderSize(in, 1<<20)
		keep := true // header lines before the first table section
		for {
			line, err := br.ReadBytes('\n')
			if len(line) > 0 {
				if m := tableMarker.FindSubmatch(line); m != nil {
					keep = want[string(m[1])]
				} else if bytes.HasPrefix(line, dumpTrailer) {
					keep = true
				}
				if keep {
					if _, werr := pw.Write(line); werr != nil {
						return
					}
				}
			}
			if err != nil {
				if err == io.EOF {
					err = nil
				}
				pw.CloseWithError(err)
				return
			}
		}
	}()
	return pr
}
