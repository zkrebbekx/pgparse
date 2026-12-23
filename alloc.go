package pgparse

// slabMax is the largest number of nodes in one slab chunk. A caller that keeps
// one node keeps the chunk that holds it, so the limit bounds that cost.
const slabMax = 32

// slab hands out pointers to T from chunks, so that a parse makes one
// allocation for many small nodes. A chunk belongs to one parse result: the
// parser drops its slabs when the parse ends and never reuses them.
type slab[T any] struct {
	free []T
}

// take returns a pointer to a zero T. When the chunk is empty, it allocates one
// of want nodes, limited to the range 1 to slabMax.
func (s *slab[T]) take(want int) *T {
	if len(s.free) == 0 {
		s.free = make([]T, min(max(want, 1), slabMax))
	}
	v := &s.free[0]
	s.free = s.free[1:]
	return v
}

// takeN returns a slice of n zero values with no spare capacity, so an append
// by the caller cannot write over a neighbour in the chunk.
func (s *slab[T]) takeN(n, want int) []T {
	if len(s.free) < n {
		if n >= slabMax {
			return make([]T, n)
		}
		s.free = make([]T, max(n, min(want, slabMax)))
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

// share estimates how many more nodes of one kind this input needs, given that
// about one token in every per tokens makes such a node.
func (p *parser) share(per int) int { return (len(p.toks)-p.pos)/per + 1 }

func (p *parser) newColumnRef(parts []string) *ColumnRef {
	c := p.slabs.cols.take(p.share(8))
	c.Parts = p.cloneNames(parts)
	return c
}

func (p *parser) newLiteral(kind LiteralKind, val string) *Literal {
	l := p.slabs.lits.take(p.share(12))
	l.Kind, l.Val = kind, val
	return l
}

func (p *parser) newBinary(op string, left, right Expr) *BinaryExpr {
	b := p.slabs.bins.take(p.share(12))
	b.Op, b.Left, b.Right = op, left, right
	return b
}

// cloneNames copies parts, which can be on the stack, for storage in the AST.
func (p *parser) cloneNames(parts []string) []string {
	out := p.slabs.names.takeN(len(parts), p.share(6))
	copy(out, parts)
	return out
}

// popExprs moves the expressions from base up off the scratch stack.
func (p *parser) popExprs(base int) []Expr {
	out := p.slabs.exprs.takeN(len(p.scratch.exprs)-base, p.share(10))
	copy(out, p.scratch.exprs[base:])
	unwind(&p.scratch.exprs, base)
	return out
}
