// Package pgparse is a pure-Go PostgreSQL SQL parser. It has no cgo dependency
// and no WebAssembly runtime, so it imposes no per-process memory overhead at
// startup and links cleanly into any Go program.
//
// It parses the PostgreSQL 18 query and DML grammar into a typed tree: SELECT,
// INSERT, UPDATE and DELETE with the full expression grammar, and the core DDL.
// It recognises the other statements, such as MERGE, COPY and GRANT, as a
// [RawStmt] with the text. The result is an idiomatic, allocation-light Go AST
// rather than a protobuf node tree.
//
// Basic usage:
//
//	res, err := pgparse.Parse("SELECT id, name FROM users WHERE id = $1")
//	if err != nil {
//	        log.Fatal(err)
//	}
//	sel := res.Stmts[0].(*pgparse.SelectStmt)
package pgparse

import (
	"fmt"
	"sync"
)

// parserPool recycles parsers with their token and scratch buffers. Both are
// pure scratch: the AST holds strings and nodes, never a Token or a part of a
// buffer, so nothing in the pool is reachable from a returned result.
//
// A pool is shared by design: one per call would never reuse a buffer.
var parserPool = sync.Pool{New: func() any { //nolint:gochecknoglobals // See above.
	return new(parser)
}}

// maxPooledTokens is the largest token buffer that goes back to the pool, so
// that one very large input does not hold its buffer in memory.
const maxPooledTokens = 1 << 14

// ParseResult holds the statements produced from one input string.
type ParseResult struct {
	Stmts []Stmt
}

// Parse lexes and parses a SQL string containing one or more semicolon-
// separated statements. It returns a *SyntaxError on the first failure.
//
// Parse is safe on untrusted input: any internal panic is recovered and
// returned as an error; a depth limit bounds the AST it builds — rejecting both
// deeply nested and long left-associative-chain input (a+a+…+a, t JOIN t JOIN …,
// SELECT…UNION…) that would otherwise produce a tree too deep to traverse — so
// that recursive consumers of the result (Deparse, Walk) cannot overflow the
// stack; and MaxInputBytes and MaxNodes bound input size and node count. A stack
// overflow is a fatal error that recover cannot catch, which is why the depth
// bound is enforced during parsing rather than relied on afterwards. Parse holds
// no shared state and is safe to call concurrently from multiple goroutines.
func Parse(sql string) (res *ParseResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			res, err = nil, &SyntaxError{Msg: fmt.Sprintf("internal parser panic: %v", r)}
		}
	}()
	return parseInternal(sql)
}

// parseInternal does the real work without the panic guard, so the fuzz target
// can surface any panic as a test failure rather than masking it.
func parseInternal(sql string) (*ParseResult, error) {
	p, ok := parserPool.Get().(*parser)
	if !ok {
		p = new(parser)
	}
	defer func() {
		if cap(p.toks) <= maxPooledTokens {
			p.reset()
			parserPool.Put(p)
		}
	}()
	return p.parse(sql)
}

// parse parses sql with a parser that is new or was reset.
func (p *parser) parse(sql string) (*ParseResult, error) {
	p.src = sql
	if p.toks == nil {
		p.toks = make([]token, 0, min(len(sql), MaxInputBytes)/4+8)
	}
	lex := NewLexer(sql)
	var err error
	p.toks, err = lex.tokenizeInto(p.toks[:0])
	if err != nil {
		return nil, err
	}
	p.slabs.expect(&lex.counts)
	return p.parseStatements()
}

// ParseOne parses a SQL string that must contain exactly one statement and
// returns that statement directly.
func ParseOne(sql string) (Stmt, error) {
	res, err := Parse(sql)
	if err != nil {
		return nil, err
	}
	if len(res.Stmts) != 1 {
		return nil, &SyntaxError{Msg: "expected exactly one statement"}
	}
	return res.Stmts[0], nil
}

// Tokenize exposes the lexer for callers that only need a token stream (for
// example, syntax highlighting). The returned slice ends with a TokenEOF.
func Tokenize(sql string) ([]Token, error) {
	return NewLexer(sql).Tokenize()
}
