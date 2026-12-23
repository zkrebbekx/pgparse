package pgparse

import (
	"fmt"
	"strings"
)

// Lexer is a single-pass, byte-oriented scanner over a SQL string. It performs
// no regular-expression matching and produces tokens whose Val fields alias the
// source (no per-token heap allocation).
type Lexer struct {
	src string
	pos int // current byte offset
}

// NewLexer returns a Lexer positioned at the start of src.
func NewLexer(src string) *Lexer { return &Lexer{src: src} }

// MaxInputBytes is the largest input Parse and Tokenize accept. Larger inputs
// return a *SyntaxError instead of allocating unbounded memory — a guard for
// callers parsing untrusted SQL. Raise or lower it at startup if you handle
// legitimately larger (or want to cap smaller) statements; it is read without
// synchronisation, so set it before concurrent use.
var MaxInputBytes = 16 << 20 //nolint:gochecknoglobals // Public API: a limit the caller sets at startup. 16 MiB.

// Tokenize scans the entire input into a token slice terminated by TokenEOF.
// The slice is pre-sized from the input length to minimise reallocation.
func (l *Lexer) Tokenize() ([]Token, error) {
	if len(l.src) > MaxInputBytes {
		return nil, &SyntaxError{Pos: 0, Msg: fmt.Sprintf("input of %d bytes exceeds MaxInputBytes (%d)", len(l.src), MaxInputBytes)}
	}
	return l.tokenizeInto(make([]Token, 0, len(l.src)/4+8))
}

// Next returns the next token, skipping whitespace and comments.
func (l *Lexer) Next() Token {
	l.skipTrivia()
	start := l.pos
	if start >= len(l.src) {
		return Token{Type: TokenEOF, Pos: start}
	}
	c := l.src[start]
	class := charClass[c]
	if class&classStart != 0 {
		if next := l.byteAt(start + 1); next == '\'' || next == '&' {
			return l.scanPrefixed(start, c)
		}
		return l.scanIdent(start)
	}
	if class&classDigit != 0 {
		return l.scanNumber(start)
	}
	if class&classOp != 0 {
		return l.scanOperator(start)
	}
	switch c {
	case '\'':
		return l.scanString(start)
	case '"':
		return l.scanQuotedIdent(start)
	case '$':
		return l.scanDollar(start)
	case '.':
		if isDigit(l.byteAt(start + 1)) {
			return l.scanNumber(start)
		}
	}
	return l.scanPunct(start, c)
}

// scanPrefixed reads a token that starts with the letter c before a quote or an
// ampersand: a string literal or quoted identifier with a prefix, or else a word.
func (l *Lexer) scanPrefixed(start int, c byte) Token {
	switch l.byteAt(start + 1) {
	case '\'':
		if isStringPrefix(c) {
			// Prefixed string literal: E'...' (escape), B'...' (bit), X'...' (hex),
			// N'...' (national).
			return l.scanPrefixedString(start, c)
		}
	case '&':
		if q := l.byteAt(start + 2); (c == 'U' || c == 'u') && (q == '\'' || q == '"') {
			return l.scanUnicode(start)
		}
	}
	return l.scanIdent(start)
}

// byteAt returns the source byte at i, or 0 past the end.
func (l *Lexer) byteAt(i int) byte {
	if i < len(l.src) {
		return l.src[i]
	}
	return 0
}

// tokenizeInto scans the entire input, appending tokens to dst (which the
// caller has pre-sliced to length 0). It returns the grown slice. The internal
// parse path passes a pooled buffer here to avoid a per-parse backing-array
// allocation; the buffer must already have passed the MaxInputBytes check.
func (l *Lexer) tokenizeInto(dst []Token) ([]Token, error) {
	if len(l.src) > MaxInputBytes {
		return nil, &SyntaxError{Pos: 0, Msg: fmt.Sprintf("input of %d bytes exceeds MaxInputBytes (%d)", len(l.src), MaxInputBytes)}
	}
	toks := dst
	for {
		t := l.Next()
		if t.Type == TokenError {
			return toks, newSyntaxError(l.src, t.Pos, t.Val)
		}
		toks = append(toks, t)
		if t.Type == TokenEOF {
			return toks, nil
		}
	}
}

func (l *Lexer) errTok(pos int, msg string) Token {
	return Token{Type: TokenError, Val: msg, Pos: pos}
}

// skipTrivia moves past whitespace and comments.
func (l *Lexer) skipTrivia() {
	for {
		src, pos := l.src, l.pos
		for pos < len(src) && charClass[src[pos]]&classSpace != 0 {
			pos++
		}
		l.pos = pos
		if pos+1 >= len(src) {
			return
		}
		switch {
		case src[pos] == '-' && src[pos+1] == '-':
			n := strings.IndexByte(src[pos:], '\n')
			if n < 0 {
				n = len(src) - pos
			}
			l.pos = pos + n
		case src[pos] == '/' && src[pos+1] == '*':
			l.skipBlockComment()
		default:
			return
		}
	}
}

// skipBlockComment consumes a /* ... */ comment, honouring Postgres nesting.
func (l *Lexer) skipBlockComment() {
	depth := 0
	for l.pos < len(l.src) {
		if l.src[l.pos] == '/' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '*' {
			depth++
			l.pos += 2
			continue
		}
		if l.src[l.pos] == '*' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '/' {
			depth--
			l.pos += 2
			if depth == 0 {
				return
			}
			continue
		}
		l.pos++
	}
}

// scanString reads a '...' literal, treating ” as an embedded quote.
func (l *Lexer) scanString(start int) Token {
	l.pos++ // opening quote
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		if c == '\'' {
			if l.pos+1 < len(l.src) && l.src[l.pos+1] == '\'' {
				l.pos += 2
				continue
			}
			l.pos++
			if l.continuesString() {
				continue
			}
			return Token{Type: TokenString, Val: l.src[start:l.pos], Pos: start}
		}
		l.pos++
	}
	return l.errTok(start, "unterminated string literal")
}

// continuesString reports whether the string literal that ends here continues on
// another line: only whitespace with a newline separates it from the next
// quote. It then moves past that quote.
func (l *Lexer) continuesString() bool {
	src, end := l.src, l.pos
	if end >= len(src) || (charClass[src[end]]&classSpace == 0 && src[end] != '-') {
		return false
	}
	for end < len(src) {
		switch {
		case charClass[src[end]]&classSpace != 0:
			end++
			continue
		case src[end] == '-' && end+1 < len(src) && src[end+1] == '-':
			n := strings.IndexByte(src[end:], '\n')
			if n < 0 {
				return false
			}
			end += n
			continue
		}
		break
	}
	if end >= len(src) || src[end] != '\'' || !strings.ContainsAny(src[l.pos:end], "\r\n") {
		return false
	}
	l.pos = end + 1
	return true
}

// scanUnicode reads U&'...' or U&"..." with its optional UESCAPE 'c', as one
// token.
func (l *Lexer) scanUnicode(start int) Token {
	l.pos = start + 2
	var t Token
	if l.src[l.pos] == '\'' {
		t = l.scanString(l.pos)
	} else {
		t = l.scanQuotedIdent(l.pos)
	}
	if t.Type == TokenError {
		return t
	}
	end := l.pos
	l.skipTrivia()
	const word = "uescape"
	if i := l.pos; i+len(word) <= len(l.src) && wordEqual(l.src[i:i+len(word)], word) {
		l.pos += len(word)
		l.skipTrivia()
		if i = l.pos; l.byteAt(i) != '\'' || l.byteAt(i+2) != '\'' || !validUescape(l.src[i+1]) {
			return l.errTok(i, "invalid Unicode escape character")
		}
		end = l.pos + 3
	}
	l.pos = end
	t.Val, t.Pos = l.src[start:end], start
	if _, ok := decodeUnicode(splitUnicode(t.Val)); !ok {
		return l.errTok(start, "invalid Unicode escape")
	}
	return t
}

// validUescape reports whether c can be the escape character of a U& literal.
func validUescape(c byte) bool {
	return !isHexDigit(c) && c != '+' && c != '\'' && c != '"' && charClass[c]&classSpace == 0
}

// scanPrefixedString reads E'...'/B'...'/X'...'/N'...'. For escape strings (E/e) a
// backslash escapes the next character, including a quote.
func (l *Lexer) scanPrefixedString(start int, prefix byte) Token {
	escape := prefix == 'e' || prefix == 'E'
	l.pos = start + 1 // at opening quote
	l.pos++           // consume opening quote
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		if escape && c == '\\' && l.pos+1 < len(l.src) {
			l.pos += 2
			continue
		}
		if c == '\'' {
			if l.pos+1 < len(l.src) && l.src[l.pos+1] == '\'' {
				l.pos += 2
				continue
			}
			l.pos++
			if l.continuesString() {
				continue
			}
			return Token{Type: TokenString, Val: l.src[start:l.pos], Pos: start}
		}
		l.pos++
	}
	return l.errTok(start, "unterminated string literal")
}

// scanQuotedIdent reads a "..." delimited identifier ("" is an embedded quote).
func (l *Lexer) scanQuotedIdent(start int) Token {
	l.pos++
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		if c == '"' {
			if l.pos+1 < len(l.src) && l.src[l.pos+1] == '"' {
				l.pos += 2
				continue
			}
			l.pos++
			return Token{Type: TokenIdent, Val: l.src[start:l.pos], Pos: start}
		}
		l.pos++
	}
	return l.errTok(start, "unterminated quoted identifier")
}

// scanDollar handles both positional parameters ($1) and dollar-quoted strings
// ($tag$ body $tag$).
func (l *Lexer) scanDollar(start int) Token {
	p := l.pos + 1
	if p < len(l.src) && isDigit(l.src[p]) {
		for p < len(l.src) && isDigit(l.src[p]) {
			p++
		}
		l.pos = p
		return Token{Type: TokenParam, Val: l.src[start:p], Pos: start}
	}
	// dollar-quoted: read optional tag up to the closing '$'. A tag is a run of
	// identifier characters excluding '$' itself.
	tagEnd := p
	for tagEnd < len(l.src) && isDollarTagChar(l.src[tagEnd]) {
		tagEnd++
	}
	if tagEnd >= len(l.src) || l.src[tagEnd] != '$' {
		return l.errTok(start, "invalid dollar quote")
	}
	tag := l.src[start : tagEnd+1] // includes both $
	bodyStart := tagEnd + 1
	idx := strings.Index(l.src[bodyStart:], tag)
	if idx < 0 {
		return l.errTok(start, "unterminated dollar-quoted string")
	}
	l.pos = bodyStart + idx + len(tag)
	return Token{Type: TokenString, Val: l.src[start:l.pos], Pos: start}
}

// scanNumber reads an integer, decimal, or scientific-notation literal, or an
// integer in base 2, 8 or 16 (0b101, 0o17, 0x1F). An underscore can separate two
// digits.
func (l *Lexer) scanNumber(start int) Token {
	if l.src[start] == '0' && isBasePrefix(l.byteAt(start+1)) {
		end := start + 2
		for isHexDigit(l.byteAt(end)) || (l.byteAt(end) == '_' && isHexDigit(l.byteAt(end+1))) {
			end++
		}
		if end > start+2 {
			l.pos = end
			return Token{Type: TokenNumber, Val: l.src[start:end], Pos: start}
		}
	}
	l.skipDigits()
	if l.byteAt(l.pos) == '.' {
		l.pos++
		l.skipDigits()
	}
	if c := l.byteAt(l.pos); c == 'e' || c == 'E' {
		l.pos++
		if c = l.byteAt(l.pos); c == '+' || c == '-' {
			l.pos++
		}
		l.skipDigits()
	}
	return Token{Type: TokenNumber, Val: l.src[start:l.pos], Pos: start}
}

// isBasePrefix reports whether c after a zero selects base 2, 8 or 16.
func isBasePrefix(c byte) bool {
	switch c {
	case 'x', 'X', 'o', 'O', 'b', 'B':
		return true
	}
	return false
}

// skipDigits moves past decimal digits, and past an underscore between two of
// them.
func (l *Lexer) skipDigits() {
	src, pos := l.src, l.pos
	for pos < len(src) && (isDigit(src[pos]) ||
		(src[pos] == '_' && pos > 0 && isDigit(src[pos-1]) && pos+1 < len(src) && isDigit(src[pos+1]))) {
		pos++
	}
	l.pos = pos
}

// maxKeywordLen is the length of the longest keyword, "partition",
// "returning", "recursive" and "intersect".
const maxKeywordLen = 9

// scanIdent reads an unquoted identifier and resolves it against the keyword
// table. Keywords match in any letter case.
func (l *Lexer) scanIdent(start int) Token {
	src, end := l.src, start
	var seen byte // every class bit in the word
	for end < len(src) {
		c := charClass[src[end]]
		if c&classWord == 0 {
			break
		}
		seen |= c
		end++
	}
	l.pos = end
	raw := src[start:end]
	plain := seen&classUpper == 0
	t := Token{Type: TokenIdent, Val: raw, Pos: start, plain: plain}
	if len(raw) > maxKeywordLen {
		return t
	}
	if plain {
		t.kw = lookupKeyword(raw)
	} else {
		var buf [maxKeywordLen]byte
		t.kw = lookupKeyword(string(lowerInto(buf[:0], raw)))
	}
	if t.kw != kwNone {
		t.Type = TokenKeyword
	}
	return t
}

// lowerInto appends s to dst with ASCII letters in lower case.
func lowerInto(dst []byte, s string) []byte {
	for i := range len(s) {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		dst = append(dst, c)
	}
	return dst
}

// scanPunct reads a punctuation token: a character that is not a letter, a
// digit, a quote or an operator character.
func (l *Lexer) scanPunct(start int, c byte) Token {
	var typ TokenType
	n := 1
	switch c {
	case ',':
		typ = TokenComma
	case ';':
		typ = TokenSemicolon
	case '(':
		typ = TokenLParen
	case ')':
		typ = TokenRParen
	case '[':
		typ = TokenLBracket
	case ']':
		typ = TokenRBracket
	case '.':
		typ = TokenDot
	case ':':
		typ = TokenColon
		switch l.byteAt(start + 1) {
		case ':':
			typ, n = TokenCast, 2
		case '=':
			typ, n = TokenAssign, 2
		}
	default:
		return l.errTok(start, "unexpected character "+string(c))
	}
	l.pos = start + n
	return Token{Type: typ, Val: l.src[start:l.pos], Pos: start}
}

// scanOperator reads an operator. It follows PostgreSQL: a maximal run of
// operator characters forms one operator. Runs that exactly match an arithmetic
// or comparison operator get a dedicated token type (so the parser can assign
// fixed precedence); every other run — JSON/array, bitwise, regex, and geometric
// operators (-> ->> #> @> <@ ?| << >> ~* !~ <<| &< <-> ...) — becomes a TokenOp
// carrying the operator text.
func (l *Lexer) scanOperator(start int) Token {
	end := start + 1
	for end < len(l.src) && isOpChar(l.src[end]) {
		end++
	}
	run := operatorRun(l.src[start:end])
	l.pos = start + len(run)
	return Token{Type: operatorType(run), Val: run, Pos: start}
}

// operatorRun cuts a run of operator characters to one operator, as PostgreSQL
// does. A comment ends an operator. An operator of more than one character ends
// in + or - only when it also has one of the characters ~ ! @ # % ^ & | ` ?, so
// that a=-1 is a = -1.
func operatorRun(run string) string {
	if len(run) == 1 {
		return run
	}
	for i := 1; i+1 < len(run); i++ {
		if (run[i] == '-' && run[i+1] == '-') || (run[i] == '/' && run[i+1] == '*') {
			run = run[:i]
			break
		}
	}
	if strings.ContainsAny(run, "~!@#%^&|`?") {
		return run
	}
	for len(run) > 1 && (run[len(run)-1] == '+' || run[len(run)-1] == '-') {
		run = run[:len(run)-1]
	}
	return run
}

// operatorType returns the token type of a run of operator characters: a
// dedicated type for an arithmetic, comparison or concatenation operator, and
// TokenOp for any other operator.
func operatorType(run string) TokenType {
	switch run {
	case "+":
		return TokenPlus
	case "-":
		return TokenMinus
	case "*":
		return TokenStar
	case "/":
		return TokenSlash
	case "%":
		return TokenPercent
	case "^":
		return TokenCaret
	case "=":
		return TokenEq
	case "<":
		return TokenLt
	case ">":
		return TokenGt
	case "<=":
		return TokenLte
	case ">=":
		return TokenGte
	case "<>", "!=":
		return TokenNeq
	case "||":
		return TokenConcat
	}
	return TokenOp
}

// The character classes, as bits of a charClass entry.
const (
	classSpace = 1 << iota // whitespace
	classStart             // starts an identifier
	classWord              // continues an identifier
	classUpper             // an ASCII upper-case letter
	classDigit             // a decimal digit
	classOp                // a PostgreSQL operator character
)

// charClass maps each byte to its classes: 16 rows of 16 bytes. A constant
// string needs no initialisation and no bounds check for a byte index. Every
// entry also has the unused bit 0x40, which makes it a printable character:
//
//	@ no class             A space       D '$'
//	F letter, _ or >= 0x80 N upper case  T digit   ` operator
//
// TestCharClass checks each entry.
const charClass = "" +
	"@@@@@@@@@AAAAA@@" +
	"@@@@@@@@@@@@@@@@" +
	"A`@`D``@@@``@`@`" +
	"TTTTTTTTTT@@````" +
	"`NNNNNNNNNNNNNNN" +
	"NNNNNNNNNNN@@@`F" +
	"`FFFFFFFFFFFFFFF" +
	"FFFFFFFFFFF@`@`@" +
	"FFFFFFFFFFFFFFFF" +
	"FFFFFFFFFFFFFFFF" +
	"FFFFFFFFFFFFFFFF" +
	"FFFFFFFFFFFFFFFF" +
	"FFFFFFFFFFFFFFFF" +
	"FFFFFFFFFFFFFFFF" +
	"FFFFFFFFFFFFFFFF" +
	"FFFFFFFFFFFFFFFF"

func isOpChar(c byte) bool { return charClass[c]&classOp != 0 }

func isDigit(c byte) bool { return charClass[c]&classDigit != 0 }

func isIdentStart(c byte) bool { return charClass[c]&classStart != 0 }

// isDollarTagChar reports whether c may appear in a dollar-quote tag (no '$').
func isDollarTagChar(c byte) bool { return isIdentStart(c) || isDigit(c) }

// isStringPrefix reports whether c introduces a prefixed string literal when
// immediately followed by a quote: E/e (escape), B/b (bit), X/x (hex), N/n
// (national).
func isStringPrefix(c byte) bool {
	switch c {
	case 'e', 'E', 'b', 'B', 'x', 'X', 'n', 'N':
		return true
	}
	return false
}

func hasUpper(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			return true
		}
	}
	return false
}
