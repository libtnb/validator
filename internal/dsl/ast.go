// Package dsl is the rule-expression engine behind the validator: a lexer, a
// parser with precedence ! > && > ||, the AST the compiler consumes, and the
// token-level helpers (dive splitting, top-level leaf removal, top-level ||
// detection) that let the validator edit expressions without re-parsing them
// as text. It is internal: its API tracks the validator's needs only.
package dsl

// Node is a node in a parsed rule expression: a Leaf, Not, And or Or.
type Node interface {
	node()
}

// Leaf is a single rule invocation such as in:a,b,c. Args are already
// unquoted and split (or, for raw-argument rules, verbatim); Pos is the byte
// offset of the name in the source, for error messages.
type Leaf struct {
	Name string
	Args []string
	Pos  int
}

func (Leaf) node() {}

// Not is logical negation: !X.
type Not struct {
	X Node
}

func (Not) node() {}

// And is logical conjunction: L && R. Chains are left-associative.
type And struct {
	L, R Node
}

func (And) node() {}

// Or is logical disjunction: L || R. Chains are left-associative.
type Or struct {
	L, R Node
}

func (Or) node() {}
