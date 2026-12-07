package postgres

import (
	"bufio"
	"io"
	"regexp"
	"strings"
)

var copyFromStdin = regexp.MustCompile(`(?is)^(?:\s*--[^\n]*\n)*\s*COPY\s.*\sFROM\s+stdin\s*$`)

// copyData reads the raw rows following a "COPY ... FROM stdin;" statement,
// up to (and consuming) the terminating "\." line.
type copyData struct {
	br   *bufio.Reader
	buf  []byte
	done bool
}

func (c *copyData) Read(p []byte) (int, error) {
	for len(c.buf) == 0 {
		if c.done {
			return 0, io.EOF
		}
		line, err := c.br.ReadBytes('\n')
		if string(line) == "\\.\n" || string(line) == "\\.\r\n" || string(line) == "\\." {
			c.done = true
			continue
		}
		c.buf = line
		if err != nil {
			c.done = true
			if len(line) == 0 {
				return 0, io.EOF
			}
		}
	}
	n := copy(p, c.buf)
	c.buf = c.buf[n:]
	return n, nil
}

// drain discards whatever the handler left unread, so splitting can resume
// after the COPY block.
func (c *copyData) drain() { _, _ = io.Copy(io.Discard, c) }

// splitStatements reads a pg_dump-style SQL script and calls fn once per
// statement. Quoted strings and identifiers, dollar-quoted bodies and
// (nested) comments are honoured. For a "COPY ... FROM stdin" statement,
// data is non-nil and yields the rows that follow it; fn must read it all
// (or ignore it, in which case it is skipped). Comment-only chunks are
// skipped, but comments before a statement stay in its text.
func splitStatements(r io.Reader, fn func(stmt string, data io.Reader) error) error {
	br := bufio.NewReaderSize(r, 1<<20)
	var (
		buf        strings.Builder
		hasContent bool
		quote      byte   // ' or " when inside one
		escape     bool   // inside an E'...' string, where backslash escapes
		dollar     string // active dollar-quote tag, e.g. "$fn$"
		block      int    // block-comment nesting depth
	)
	for {
		line, readErr := br.ReadString('\n')
		for i := 0; i < len(line); i++ {
			c := line[i]
			switch {
			case block > 0:
				buf.WriteByte(c)
				if c == '/' && i+1 < len(line) && line[i+1] == '*' {
					buf.WriteByte('*')
					i++
					block++
				} else if c == '*' && i+1 < len(line) && line[i+1] == '/' {
					buf.WriteByte('/')
					i++
					block--
				}
			case dollar != "":
				if strings.HasPrefix(line[i:], dollar) {
					buf.WriteString(dollar)
					i += len(dollar) - 1
					dollar = ""
				} else {
					buf.WriteByte(c)
				}
			case quote != 0:
				buf.WriteByte(c)
				if c == '\\' && escape && i+1 < len(line) {
					buf.WriteByte(line[i+1])
					i++
				} else if c == quote {
					quote = 0
					escape = false
				}
			case c == '\'' || c == '"':
				escape = c == '\'' && buf.Len() > 0 && (buf.String()[buf.Len()-1] == 'E' || buf.String()[buf.Len()-1] == 'e')
				quote = c
				hasContent = true
				buf.WriteByte(c)
			case c == '$':
				if tag := dollarTag(line[i:]); tag != "" {
					dollar = tag
					hasContent = true
					buf.WriteString(tag)
					i += len(tag) - 1
				} else {
					hasContent = true
					buf.WriteByte(c)
				}
			case c == '/' && i+1 < len(line) && line[i+1] == '*':
				block = 1
				buf.WriteString("/*")
				i++
			case c == '-' && i+1 < len(line) && line[i+1] == '-':
				buf.WriteString(line[i:])
				i = len(line)
			case c == ';':
				stmt := strings.TrimSpace(buf.String())
				had := hasContent
				buf.Reset()
				hasContent = false
				if !had {
					continue
				}
				var data io.Reader
				var cd *copyData
				if copyFromStdin.MatchString(stmt) {
					cd = &copyData{br: br}
					data = cd
					// the rest of this line belongs to the statement terminator only
					i = len(line)
				}
				if err := fn(stmt, data); err != nil {
					return err
				}
				if cd != nil {
					cd.drain()
				}
			default:
				if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
					hasContent = true
				}
				buf.WriteByte(c)
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				return readErr
			}
			if stmt := strings.TrimSpace(buf.String()); hasContent && stmt != "" {
				return fn(stmt, nil)
			}
			return nil
		}
	}
}

// dollarTag returns the dollar-quote opener ($$ or $tag$) at the start of s.
func dollarTag(s string) string {
	for i := 1; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '$':
			return s[:i+1]
		case c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (i > 1 && c >= '0' && c <= '9'):
		default:
			return ""
		}
	}
	return ""
}
