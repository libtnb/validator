package dsl

type tokenType int

const (
	tEOF tokenType = iota
	tAnd
	tOr
	tNot
	tLParen
	tRParen
	tLeaf
)

// token is one lexed unit; name and args are set for tLeaf only, pos is the
// byte offset in the source.
type token struct {
	typ  tokenType
	name string
	args []string
	pos  int
}
