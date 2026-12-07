package mysql

import (
	"bufio"
	"io"
	"strings"
)

// splitStatements reads a SQL script and calls fn once per statement. It
// understands quoted strings and identifiers, comments, and the mysql
// client's DELIMITER command, so dumps containing triggers and routines
// split correctly. Statements that are only comments or whitespace are
// skipped; conditional comments (/*!... */) count as statements.
func splitStatements(r io.Reader, fn func(stmt string) error) error {
	br := bufio.NewReaderSize(r, 1<<20)
	var (
		buf        strings.Builder
		hasContent bool
		delim      = ";"
		quote      byte // active quote character, 0 when outside a string/identifier
		inBlock    bool // inside /* ... */
		blockCond  bool // that block is a /*! conditional comment
	)
	emit := func() error {
		stmt := strings.TrimSpace(buf.String())
		buf.Reset()
		had := hasContent
		hasContent = false
		if !had || stmt == "" {
			return nil
		}
		return fn(stmt)
	}
	for {
		line, readErr := br.ReadString('\n')
		if line != "" {
			if quote == 0 && !inBlock && !hasContent {
				if t := strings.TrimSpace(line); len(t) > 10 && strings.EqualFold(t[:10], "delimiter ") {
					delim = strings.TrimSpace(t[10:])
					goto next
				}
			}
			for i := 0; i < len(line); i++ {
				c := line[i]
				switch {
				case inBlock:
					buf.WriteByte(c)
					if c == '*' && i+1 < len(line) && line[i+1] == '/' {
						buf.WriteByte('/')
						i++
						inBlock = false
						if blockCond {
							hasContent = true
						}
					}
				case quote != 0:
					buf.WriteByte(c)
					if c == '\\' && quote != '`' && i+1 < len(line) {
						buf.WriteByte(line[i+1])
						i++
					} else if c == quote {
						quote = 0
					}
				case c == '\'' || c == '"' || c == '`':
					quote = c
					hasContent = true
					buf.WriteByte(c)
				case c == '/' && i+1 < len(line) && line[i+1] == '*':
					inBlock = true
					blockCond = i+2 < len(line) && line[i+2] == '!'
					buf.WriteString("/*")
					i++
				case c == '#' || (c == '-' && strings.HasPrefix(line[i:], "--") && (i+2 >= len(line) || line[i+2] == ' ' || line[i+2] == '\t' || line[i+2] == '\n' || line[i+2] == '\r')):
					buf.WriteString(line[i:]) // rest of the line is a comment
					i = len(line)
				case strings.HasPrefix(line[i:], delim):
					if err := emit(); err != nil {
						return err
					}
					i += len(delim) - 1
				default:
					if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
						hasContent = true
					}
					buf.WriteByte(c)
				}
			}
		}
	next:
		if readErr != nil {
			if readErr != io.EOF {
				return readErr
			}
			return emit()
		}
	}
}
