package pgparse

// slabMax is the largest number of nodes in one slab chunk. A caller that keeps
// one node keeps the chunk that holds it, so the limit bounds that cost.
const slabMax = 32

// slab hands out pointers to T from chunks, so that a parse makes one
// allocation for many small nodes. A chunk belongs to one parse result: the
// parser drops its slabs when the parse ends and never reuses them.
type slab[T any] struct {
	free []T
	left int // the number of values that the rest of the input probably needs
}

// grow makes a new chunk of at least n values.
func (s *slab[T]) grow(n int) {
	n = max(n, min(s.left, slabMax))
	s.free = make([]T, n)
	s.left -= n
}

// take returns a pointer to a zero T.
func (s *slab[T]) take() *T {
	if len(s.free) == 0 {
		s.grow(1)
	}
	v := &s.free[0]
	s.free = s.free[1:]
	return v
}

// takeN returns a slice of n zero values with no spare capacity, so an append
// by the caller cannot write over a neighbour in the chunk.
func (s *slab[T]) takeN(n int) []T {
	if len(s.free) < n {
		if n >= slabMax {
			return make([]T, n)
		}
		s.grow(n)
	}
	v := s.free[:n:n]
	s.free = s.free[n:]
	return v
}

// slabs holds the slabs for the node types that make up most of an AST.
type slabs struct {
	cols   slab[ColumnRef]
	lits   slab[Literal]
	bins   slab[BinaryExpr]
	names  slab[string]
	exprs  slab[Expr]
	tables slab[TableName]
	froms  slab[TableExpr]
}

// tokenCounts holds the number of tokens that decide how many nodes an input
// needs. The lexer counts them as it reads.
type tokenCounts struct {
	words      int                // identifiers
	dots       int                // .
	calls      int                // ( directly after a word: a call, or a type modifier
	commas     int                // ,
	fromCommas int                // commas in FROM lists
	literals   int                // numbers and strings
	operators  int                // operators, but not the words AND and OR
	keywords   [kwDrop + 1]uint32 // each keyword
	last       keyword            // the last keyword, other than AS
}

func (c *tokenCounts) keyword(kw keyword) {
	c.keywords[kw]++
	if kw != kwAs {
		c.last = kw
	}
}

func (c *tokenCounts) comma() {
	c.commas++
	if c.last == kwFrom {
		c.fromCommas++
	}
}

// of returns the number of tokens that are one of the keywords.
func (c *tokenCounts) of(keywords ...keyword) int {
	n := 0
	for _, kw := range keywords {
		n += int(c.keywords[kw])
	}
	return n
}

// expect sets the number of nodes that an input with the token counts c
// probably needs. A wrong estimate costs memory or an allocation, not more.
func (s *slabs) expect(c *tokenCounts) {
	s.lits.left = c.literals + c.of(kwNull, kwTrue, kwFalse)
	// Each binary operator makes one node, except the AND in BETWEEN.
	s.bins.left = c.operators + c.of(kwAnd, kwOr) - c.of(kwBetween)
	s.tables.left = c.fromCommas + c.of(kwFrom, kwJoin, kwInto, kwUpdate)
	s.froms.left = c.fromCommas + c.of(kwFrom)
	// The other names are columns, functions and aliases without AS.
	s.names.left = c.words - c.of(kwAs) - s.tables.left
	s.cols.left = s.names.left - c.dots
	// Each comma or call puts an expression in a list. The commas of a SELECT list
	// do not, and parseSelectList subtracts them.
	s.exprs.left = c.commas - c.fromCommas + c.calls
}

// scratch holds the stacks that lists are gathered on before they are copied to
// a slice of the exact size. Nested lists share a stack: each one owns the part
// above the length it saw at its start.
type scratch struct {
	exprs  []Expr
	items  []SelectItem
	tables []TableExpr
	orders []OrderItem
	names  []string
}

// reset drops every reference that a failed parse left on the stacks.
func (s *scratch) reset() {
	unwind(&s.exprs, 0)
	unwind(&s.items, 0)
	unwind(&s.tables, 0)
	unwind(&s.orders, 0)
	unwind(&s.names, 0)
}

// unwind clears the stack from base up and shortens it to base.
func unwind[T any](stack *[]T, base int) {
	clear((*stack)[base:])
	*stack = (*stack)[:base]
}

// pop moves the values from base up into a new slice of the exact size.
func pop[T any](stack *[]T, base int) []T {
	out := make([]T, len(*stack)-base)
	copy(out, (*stack)[base:])
	unwind(stack, base)
	return out
}

func (p *parser) newColumnRef(parts []string) *ColumnRef {
	c := p.slabs.cols.take()
	c.Parts = p.cloneNames(parts)
	return c
}

func (p *parser) newLiteral(kind LiteralKind, val string) *Literal {
	l := p.slabs.lits.take()
	l.Kind, l.Val = kind, val
	return l
}

func (p *parser) newBinary(op string, left, right Expr) *BinaryExpr {
	b := p.slabs.bins.take()
	b.Op, b.Left, b.Right = op, left, right
	return b
}

// cloneNames copies parts, which can be on the stack, for storage in the AST.
func (p *parser) cloneNames(parts []string) []string {
	out := p.slabs.names.takeN(len(parts))
	copy(out, parts)
	return out
}

// popTo is pop with the new slice from the slab s.
func popTo[T any](s *slab[T], stack *[]T, base int) []T {
	out := s.takeN(len(*stack) - base)
	copy(out, (*stack)[base:])
	unwind(stack, base)
	return out
}

// popExprs moves the expressions from base up off the scratch stack.
func (p *parser) popExprs(base int) []Expr {
	return popTo(&p.slabs.exprs, &p.scratch.exprs, base)
}
