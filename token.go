package pgparse

// TokenType enumerates the lexical categories the scanner produces.
type TokenType uint8

// The token types.
const (
	// TokenEOF ends the token stream.
	TokenEOF TokenType = iota
	// TokenError is a lexical error. Its Val is the message.
	TokenError

	// TokenIdent through TokenKeyword are literals, identifiers and keywords.
	TokenIdent  // foo, "Foo", schema.table
	TokenString // 'abc'
	TokenNumber // 42, 3.14, 1e10
	TokenParam  // $1
	TokenKeyword

	// TokenComma through TokenStar are punctuation.
	TokenComma     // ,
	TokenSemicolon // ;
	TokenLParen    // (
	TokenRParen    // )
	TokenLBracket  // [
	TokenRBracket  // ]
	TokenDot       // .
	TokenStar      // *

	// TokenPlus through TokenOp are operators.
	TokenPlus    // +
	TokenMinus   // -
	TokenSlash   // /
	TokenPercent // %
	TokenCaret   // ^
	TokenEq      // =
	TokenNeq     // <> or !=
	TokenLt      // <
	TokenLte     // <=
	TokenGt      // >
	TokenGte     // >=
	TokenConcat  // ||
	TokenCast    // ::
	TokenColon   // :
	TokenOp      // general operator: -> ->> #> @> <@ & | # << >> ~ ~* !~ ? ?| ?& @@
	TokenAssign  // := before the value of a named argument
)

// Token is a single lexical unit. Val aliases the source string (no copy), so a
// Token costs no heap allocation beyond the slice header.
type Token struct {
	Val  string // exact source text of the token
	Pos  int    // byte offset into the source
	Type TokenType
}

// token is the form of a Token that the parser uses. It holds offsets in place
// of the text, so a token buffer has no pointers: the garbage collector does not
// scan it, and a store to it needs no write barrier.
type token struct {
	pos, end int // the byte range in the source
	Type     TokenType
	kw       keyword // non-zero when Type == TokenKeyword
	plain    bool    // a word with no quotes and no upper-case letters
	quoted   bool    // an identifier in double quotes
}

// keyword is an interned SQL keyword id. Zero means "not a keyword".
type keyword uint8

const (
	kwNone keyword = iota
	kwSelect
	kwFrom
	kwWhere
	kwGroup
	kwBy
	kwHaving
	kwOrder
	kwLimit
	kwOffset
	kwAs
	kwAnd
	kwOr
	kwNot
	kwNull
	kwTrue
	kwFalse
	kwIs
	kwIn
	kwLike
	kwILike
	kwBetween
	kwCase
	kwWhen
	kwThen
	kwElse
	kwEnd
	kwCast
	kwDistinct
	kwAll
	kwJoin
	kwInner
	kwLeft
	kwRight
	kwFull
	kwCross
	kwOuter
	kwOn
	kwUsing
	kwUnion
	kwIntersect
	kwExcept
	kwWith
	kwRecursive
	kwInsert
	kwInto
	kwValues
	kwUpdate
	kwSet
	kwDelete
	kwReturning
	kwConflict
	kwDo
	kwNothing
	kwAsc
	kwDesc
	kwNulls
	kwFirst
	kwLast
	kwOver
	kwPartition
	kwExists
	kwAny
	kwSome
	kwArray
	kwInterval
	kwDefault
	kwCreate
	kwAlter
	kwDrop
)

// lookupKeyword returns the keyword id for a lowercase identifier, or kwNone.
// The switch compiles to a search over constant strings and allocates nothing.
func lookupKeyword[T string | []byte](lower T) keyword { //nolint:funlen // A flat table with one case for each keyword.
	switch string(lower) {
	case "select":
		return kwSelect
	case "from":
		return kwFrom
	case "where":
		return kwWhere
	case "group":
		return kwGroup
	case "by":
		return kwBy
	case "having":
		return kwHaving
	case "order":
		return kwOrder
	case "limit":
		return kwLimit
	case "offset":
		return kwOffset
	case "as":
		return kwAs
	case "and":
		return kwAnd
	case "or":
		return kwOr
	case "not":
		return kwNot
	case "null":
		return kwNull
	case "true":
		return kwTrue
	case "false":
		return kwFalse
	case "is":
		return kwIs
	case "in":
		return kwIn
	case "like":
		return kwLike
	case "ilike":
		return kwILike
	case "between":
		return kwBetween
	case "case":
		return kwCase
	case "when":
		return kwWhen
	case "then":
		return kwThen
	case "else":
		return kwElse
	case wordEnd:
		return kwEnd
	case "cast":
		return kwCast
	case "distinct":
		return kwDistinct
	case "all":
		return kwAll
	case "join":
		return kwJoin
	case "inner":
		return kwInner
	case "left":
		return kwLeft
	case "right":
		return kwRight
	case "full":
		return kwFull
	case "cross":
		return kwCross
	case "outer":
		return kwOuter
	case "on":
		return kwOn
	case "using":
		return kwUsing
	case "union":
		return kwUnion
	case "intersect":
		return kwIntersect
	case "except":
		return kwExcept
	case "with":
		return kwWith
	case "recursive":
		return kwRecursive
	case "insert":
		return kwInsert
	case "into":
		return kwInto
	case "values":
		return kwValues
	case "update":
		return kwUpdate
	case wordSet:
		return kwSet
	case "delete":
		return kwDelete
	case "returning":
		return kwReturning
	case "conflict":
		return kwConflict
	case "do":
		return kwDo
	case "nothing":
		return kwNothing
	case "asc":
		return kwAsc
	case "desc":
		return kwDesc
	case "nulls":
		return kwNulls
	case "first":
		return kwFirst
	case "last":
		return kwLast
	case "over":
		return kwOver
	case "partition":
		return kwPartition
	case "exists":
		return kwExists
	case "any":
		return kwAny
	case "some":
		return kwSome
	case "array":
		return kwArray
	case typeInterval:
		return kwInterval
	case "default":
		return kwDefault
	case "create":
		return kwCreate
	case "alter":
		return kwAlter
	case "drop":
		return kwDrop
	}
	return kwNone
}
