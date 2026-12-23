package pgparse

import (
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// stringLiteral builds the expression for a string token.
func (p *parser) stringLiteral(raw string) Expr {
	l := p.newLiteral(LitString, "")
	switch raw[0] {
	case 'e', 'E':
		l.Form, l.Val = StringEscape, unquoteEscape(raw[1:])
	case 'b', 'B':
		l.Form, l.Val = StringBit, unquoteString(raw)
	case 'x', 'X':
		l.Form, l.Val = StringHex, unquoteString(raw)
	case 'n', 'N':
		l.Val = unquoteString(raw[1:])
		return &CastExpr{Expr: l, Type: typeNChar, Prefix: true}
	default:
		l.Val = unquoteString(raw)
	}
	return l
}

// unquoteString strips the surrounding quotes from a SQL string literal and
// collapses doubled quotes. Dollar-quoted bodies are returned verbatim. It joins
// a literal that continues on another line, and decodes a U& literal.
func unquoteString(raw string) string {
	if len(raw) >= 3 && (raw[0] == 'U' || raw[0] == 'u') && raw[1] == '&' {
		body, esc := splitUnicode(raw)
		s, _ := decodeUnicode(body, esc) // The lexer rejects an invalid escape.
		return s
	}
	// Strip a string-literal prefix (E'...', B'...', X'...').
	if len(raw) >= 2 && isStringPrefix(raw[0]) && raw[1] == '\'' {
		raw = raw[1:]
	}
	if len(raw) >= 2 && raw[0] == '\'' {
		body := raw[1 : len(raw)-1]
		if strings.IndexByte(body, '\'') < 0 {
			return body
		}
		return joinQuoted(body, 0)
	}
	if len(raw) >= 2 && raw[0] == '$' {
		// $tag$ body $tag$ — strip both tags
		if i := strings.IndexByte(raw[1:], '$'); i >= 0 {
			tag := raw[:i+2]
			return raw[len(tag) : len(raw)-len(tag)]
		}
	}
	return raw
}

// unquoteEscape strips the quotes of '...' in an escape string. The backslash
// escapes stay as they are.
func unquoteEscape(raw string) string {
	body := raw[1 : len(raw)-1]
	if strings.IndexByte(body, '\'') < 0 {
		return body
	}
	return joinQuoted(body, '\\')
}

// joinQuoted collapses each doubled quote in body, and removes the gap between
// the parts of a literal that continues on another line. The byte esc, when it is
// not 0, protects the character after it.
func joinQuoted(body string, esc byte) string {
	var b strings.Builder
	b.Grow(len(body))
	for i := 0; i < len(body); i++ {
		c := body[i]
		if esc != 0 && c == esc && i+1 < len(body) {
			b.WriteString(body[i : i+2])
			i++
			continue
		}
		if c != '\'' {
			b.WriteByte(c)
			continue
		}
		if i+1 < len(body) && body[i+1] == '\'' {
			b.WriteByte('\'')
			i++
			continue
		}
		// One quote ends this part. The next part starts at the next quote that
		// is not in a comment.
		l := Lexer{src: body, pos: i + 1}
		l.skipTrivia()
		i = l.pos
	}
	return b.String()
}

// splitUnicode splits a U& literal or identifier into the text between its
// quotes, with no doubled quotes, and its escape character.
func splitUnicode(raw string) (body string, esc byte) {
	l := Lexer{src: raw, pos: 2}
	quote := raw[2:3]
	if quote == "'" {
		l.scanString(l.pos)
	} else {
		l.scanQuotedIdent(l.pos)
	}
	body, esc = raw[3:l.pos-1], '\\'
	if l.pos < len(raw) {
		esc = raw[len(raw)-2] // UESCAPE 'c'
	}
	if quote == "'" {
		return joinQuoted(body, 0), esc
	}
	return strings.ReplaceAll(body, `""`, `"`), esc
}

// decodeUnicode replaces the escapes \XXXX and \+XXXXXX in body, where esc is
// the escape character. ok is false when an escape is not valid.
func decodeUnicode(body string, esc byte) (s string, ok bool) {
	var b strings.Builder
	for {
		i := strings.IndexByte(body, esc)
		if i < 0 {
			b.WriteString(body)
			return b.String(), true
		}
		b.WriteString(body[:i])
		body = body[i+1:]
		if body != "" && body[0] == esc {
			b.WriteByte(esc)
			body = body[1:]
			continue
		}
		r, n := unicodeEscape(body)
		body = body[n:]
		if utf16.IsSurrogate(r) && body != "" && body[0] == esc {
			// The second half of a surrogate pair follows at once.
			low, size := unicodeEscape(body[1:])
			r = utf16.DecodeRune(r, low)
			body = body[1+size:]
			if r == utf8.RuneError {
				return "", false
			}
		}
		if n == 0 || r == 0 || !utf8.ValidRune(r) {
			return "", false
		}
		b.WriteRune(r)
	}
}

// unicodeEscape reads XXXX or +XXXXXX at the start of s. It returns the code
// point and its length in bytes, or a length of 0 when s starts with neither.
func unicodeEscape(s string) (r rune, n int) {
	start, end := 0, 4
	if s != "" && s[0] == '+' {
		start, end = 1, 7
	}
	if len(s) < end {
		return 0, 0
	}
	for i := start; i < end; i++ {
		if !isHexDigit(s[i]) {
			return 0, 0
		}
	}
	v, err := strconv.ParseUint(s[start:end], 16, 32)
	if err != nil || v > utf8.MaxRune {
		return 0, 0
	}
	return rune(v), end
}

func isHexDigit(c byte) bool {
	return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// writeString renders a string literal in the form that l has.
func (d *deparser) writeString(l *Literal) {
	switch l.Form {
	case StringPlain:
	case StringEscape:
		d.ws("E'")
		for i := 0; i < len(l.Val); i++ {
			c := l.Val[i]
			d.b = append(d.b, c)
			switch {
			case c == '\\' && i+1 < len(l.Val):
				i++
				d.b = append(d.b, l.Val[i])
			case c == '\'':
				d.b = append(d.b, c)
			}
		}
		d.char('\'')
		return
	case StringBit:
		d.char('B')
	case StringHex:
		d.char('X')
	}
	d.char('\'')
	d.ws(strings.ReplaceAll(l.Val, "'", "''"))
	d.char('\'')
}

// decodeEscapes returns the value of the body of an E'...' literal. ok is false
// for an escape that PostgreSQL rejects.
func decodeEscapes(body string) (s string, ok bool) {
	if strings.IndexByte(body, '\\') < 0 {
		return body, true
	}
	var b strings.Builder
	b.Grow(len(body))
	for i := 0; i < len(body); i++ {
		if body[i] != '\\' {
			b.WriteByte(body[i])
			continue
		}
		i++
		if i == len(body) {
			return "", false
		}
		n, valid := decodeEscape(&b, body[i:])
		if !valid {
			return "", false
		}
		i += n - 1
	}
	return b.String(), utf8.ValidString(b.String())
}

// decodeEscape writes the value of the escape at the start of s, which is the
// text after the backslash. It returns the length of the escape.
func decodeEscape(b *strings.Builder, s string) (n int, ok bool) {
	switch s[0] {
	case 'b':
		b.WriteByte('\b')
	case 'f':
		b.WriteByte('\f')
	case 'n':
		b.WriteByte('\n')
	case 'r':
		b.WriteByte('\r')
	case 't':
		b.WriteByte('\t')
	case 'v':
		b.WriteByte('\v')
	case 'x':
		n = escapeDigits(s[1:], 2, isHexDigit)
		if n == 0 {
			b.WriteByte('x')
			return 1, true
		}
		return n + 1, writeByteEscape(b, s[1:n+1], 16)
	case '0', '1', '2', '3', '4', '5', '6', '7':
		n = escapeDigits(s, 3, func(c byte) bool { return c >= '0' && c <= '7' })
		return n, writeByteEscape(b, s[:n], 8)
	case 'u', 'U':
		return decodeUnicodeEscape(b, s)
	default:
		b.WriteByte(s[0])
	}
	return 1, true
}

// escapeDigits returns how many of the first limit bytes of s are digits.
func escapeDigits(s string, limit int, digit func(byte) bool) int {
	n := 0
	for n < min(limit, len(s)) && digit(s[n]) {
		n++
	}
	return n
}

// writeByteEscape writes the byte with the given digits. A zero byte is not
// valid. PostgreSQL drops the high bits of an octal escape.
func writeByteEscape(b *strings.Builder, digits string, base int) bool {
	v, err := strconv.ParseUint(digits, base, 16)
	c := byte(v & 0xFF)
	b.WriteByte(c)
	return err == nil && c != 0
}

// decodeUnicodeEscape writes the character of uXXXX or UXXXXXXXX. A surrogate
// pair needs two escapes.
func decodeUnicodeEscape(b *strings.Builder, s string) (n int, ok bool) {
	r, n := codePoint(s)
	if utf16.IsSurrogate(r) && n < len(s) && s[n] == '\\' {
		low, size := codePoint(s[n+1:])
		r = utf16.DecodeRune(r, low)
		n += 1 + size
		if r == utf8.RuneError {
			return n, false
		}
	}
	if r == 0 || !utf8.ValidRune(r) {
		return n, false
	}
	b.WriteRune(r)
	return n, true
}

// codePoint reads uXXXX or UXXXXXXXX at the start of s, and returns the code
// point and its length in bytes. The code point is 0 when s starts with neither.
func codePoint(s string) (r rune, n int) {
	size := 0
	switch {
	case strings.HasPrefix(s, "u"):
		size = 4
	case strings.HasPrefix(s, "U"):
		size = 8
	}
	if size == 0 || escapeDigits(s[1:], size, isHexDigit) != size {
		return 0, 0
	}
	v, err := strconv.ParseUint(s[1:1+size], 16, 32)
	if err != nil || v > utf8.MaxRune {
		return 0, 0
	}
	return rune(v), 1 + size
}
