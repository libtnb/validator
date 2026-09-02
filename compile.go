package validator

import (
	"strconv"

	"github.com/libtnb/validator/internal/dsl"
)

// This file compiles a parsed expression into closures. Each AST node becomes
// a compiledNode with two entry points: fast answers pass/fail and stops at
// the first decisive operand; diag walks the whole && spine and appends one
// FieldError per failing leaf, while || reserves a parent error and rolls it
// back when a branch passes. Leaves resolve their rule once, at compile time;
// built-ins that implement leafCompiler pre-bind their arguments so
// evaluation skips bindArgs and interface dispatch. The "sometimes" marker is
// validated here and recorded on the compiled program for the engine.

// errSometimesInDive rejects "sometimes" in a dive element segment, where it is a silent no-op.
const errSometimesInDive = `validator: "sometimes" applies to the field itself, not dive elements`

type resolver func(signature string) (rule Rule, fallible FallibleRule, ok bool)

type compiled struct {
	Fast func(f *Field) (bool, error)
	Diag func(f *Field, dst []FieldError) (bool, []FieldError, error)
	// sometimes: a "sometimes" marker on the AND spine; the engine skips the
	// whole field when its value is absent.
	sometimes bool
}

type compiledNode struct {
	fast func(*Field) (bool, error)
	diag func(*Field, []FieldError) (bool, []FieldError, error)
}

// argChecker lets a rule validate its static args at compile time (e.g. a bad regex pattern).
type argChecker interface {
	CheckArgs(args []string) error
}

// leafCompiler is an optional hook letting a built-in rule return a pass function
// that skips per-eval bindArgs and interface dispatch.
type leafCompiler interface {
	compilePasses(args []string) func(*Field) bool
}

// compile turns an AST into a compiled program; unknown rules yield a *dsl.ParseError.
func compile(node dsl.Node, resolve resolver) (*compiled, error) {
	// "sometimes" is an always-true marker: under || it swallows the whole
	// branch and under ! it is always false — both are config errors, fail fast.
	if countLeaf(node, "sometimes") != countSpineLeaf(node, "sometimes") {
		return nil, &dsl.ParseError{Msg: `"sometimes" must be joined at the top level by && (not under || or !)`}
	}
	cn, err := compileNode(node, resolve, hasNumericAssertion(node))
	if err != nil {
		return nil, err
	}
	return &compiled{Fast: cn.fast, Diag: cn.diag, sometimes: hasSpineLeaf(node, "sometimes")}, nil
}

func compileNode(node dsl.Node, resolve resolver, numericHint bool) (compiledNode, error) {
	switch nd := node.(type) {
	case dsl.Leaf:
		return compileLeaf(nd, resolve, numericHint)

	case dsl.Not:
		child, err := compileNode(nd.X, resolve, numericHint)
		if err != nil {
			return compiledNode{}, err
		}
		return compiledNode{
			fast: func(f *Field) (bool, error) {
				passed, err := child.fast(f)
				return !passed, err
			},
			diag: func(f *Field, dst []FieldError) (bool, []FieldError, error) {
				passed, err := child.fast(f)
				if err != nil {
					return false, dst, err
				}
				if !passed {
					return true, dst, nil
				}
				return false, appendGrown(dst, FieldError{
					Field:   f.Name(),
					Rule:    "!",
					Message: "The {field} is invalid.",
				}), nil
			},
		}, nil

	case dsl.And:
		ops := flattenAnd(nd)
		children := make([]compiledNode, len(ops))
		for i, op := range ops {
			c, err := compileNode(op, resolve, numericHint)
			if err != nil {
				return compiledNode{}, err
			}
			children[i] = c
		}
		return compiledNode{
			fast: func(f *Field) (bool, error) {
				for i := range children {
					passed, err := children[i].fast(f)
					if err != nil || !passed {
						return false, err
					}
				}
				return true, nil
			},
			diag: func(f *Field, dst []FieldError) (bool, []FieldError, error) {
				ok := true
				for i := range children {
					var okI bool
					var err error
					okI, dst, err = children[i].diag(f, dst)
					if err != nil {
						return false, dst, err
					}
					ok = ok && okI
				}
				return ok, dst, nil
			},
		}, nil

	case dsl.Or:
		ops := flattenOr(nd)
		children := make([]compiledNode, len(ops))
		for i, op := range ops {
			c, err := compileNode(op, resolve, numericHint)
			if err != nil {
				return compiledNode{}, err
			}
			children[i] = c
		}
		return compiledNode{
			fast: func(f *Field) (bool, error) {
				for i := range children {
					passed, err := children[i].fast(f)
					if err != nil {
						return false, err
					}
					if passed {
						return true, nil
					}
				}
				return false, nil
			},
			diag: func(f *Field, dst []FieldError) (bool, []FieldError, error) {
				// Reserve parent message; roll back to discard it if any branch passes.
				start := len(dst)
				dst = appendGrown(dst, FieldError{
					Field:   f.Name(),
					Rule:    "||",
					Message: "The {field} does not satisfy any of the required conditions.",
				})
				for i := range children {
					ok, d, err := children[i].diag(f, dst)
					if err != nil {
						return false, d, err
					}
					if ok {
						return true, dst[:start], nil
					}
					dst = d
				}
				return false, dst, nil
			},
		}, nil

	default:
		return compiledNode{}, &dsl.ParseError{Msg: "unknown ast node"}
	}
}

func compileLeaf(leaf dsl.Leaf, resolve resolver, numericHint bool) (compiledNode, error) {
	rule, fallible, ok := resolve(leaf.Name)
	unresolved := !ok || (rule == nil && fallible == nil)
	if unresolved {
		return compiledNode{}, &dsl.ParseError{Pos: leaf.Pos, Msg: "unknown rule " + strconv.Quote(leaf.Name)}
	}
	name := leaf.Name
	args := leaf.Args

	var checked any = rule
	if fallible != nil {
		checked = fallible
	}
	if c, ok := checked.(argChecker); ok {
		if err := c.CheckArgs(args); err != nil {
			return compiledNode{}, &dsl.ParseError{
				Pos: leaf.Pos,
				Msg: "rule " + strconv.Quote(name) + ": " + err.Error(),
			}
		}
	}

	// a numeric/number assertion in the expression flips size rules to
	// numeric-string comparison, compiled in once (zero eval-time cost)
	if numericHint && rule != nil {
		if nf, ok := rule.(numericHintForm); ok {
			rule = nf.withNumericHint()
		}
	}

	if fallible != nil {
		validate := func(f *Field) (bool, error) {
			valid, err := fallible.Validate(bindArgs(f, args))
			if err != nil {
				return false, &RuleError{Field: f.Name(), Rule: name, Err: err}
			}
			return valid, nil
		}
		return compiledNode{
			fast: validate,
			diag: func(f *Field, dst []FieldError) (bool, []FieldError, error) {
				valid, err := validate(f)
				if err != nil {
					return false, dst, err
				}
				if valid {
					return true, dst, nil
				}
				return false, appendGrown(dst, FieldError{
					Field: f.Name(), Rule: name, Message: fallible.Message(), Params: args,
				}), nil
			},
		}, nil
	}

	if lc, ok := rule.(leafCompiler); ok {
		if passes := lc.compilePasses(args); passes != nil {
			return compiledNode{
				fast: func(f *Field) (bool, error) { return passes(f), nil },
				diag: func(f *Field, dst []FieldError) (bool, []FieldError, error) {
					if passes(f) {
						return true, dst, nil
					}
					return false, appendGrown(dst, FieldError{
						Field:   f.Name(),
						Rule:    name,
						Message: rule.Message(),
						Params:  args,
					}), nil
				},
			}, nil
		}
	}

	return compiledNode{
		fast: func(f *Field) (bool, error) {
			return rule.Passes(bindArgs(f, args)), nil
		},
		diag: func(f *Field, dst []FieldError) (bool, []FieldError, error) {
			ff := bindArgs(f, args)
			if rule.Passes(ff) {
				return true, dst, nil
			}
			return false, appendGrown(dst, FieldError{
				Field:   f.Name(),
				Rule:    name,
				Message: rule.Message(),
				Params:  args,
			}), nil
		},
	}, nil
}

// hasNumericAssertion reports a numeric/number leaf on the top-level AND spine
// (not under || or !); such a marker flips size rules from rune length to numeric value.
func hasNumericAssertion(node dsl.Node) bool {
	switch nd := node.(type) {
	case dsl.Leaf:
		return nd.Name == "numeric" || nd.Name == "number"
	case dsl.And:
		return hasNumericAssertion(nd.L) || hasNumericAssertion(nd.R)
	}
	return false
}

// hasSpineLeaf reports a leaf named name on the top-level AND spine (not under || or !).
func hasSpineLeaf(node dsl.Node, name string) bool {
	switch nd := node.(type) {
	case dsl.Leaf:
		return nd.Name == name
	case dsl.And:
		return hasSpineLeaf(nd.L, name) || hasSpineLeaf(nd.R, name)
	}
	return false
}

// countSpineLeaf counts name leaves on the AND spine; countLeaf counts them anywhere.
func countSpineLeaf(node dsl.Node, name string) int {
	switch nd := node.(type) {
	case dsl.Leaf:
		if nd.Name == name {
			return 1
		}
	case dsl.And:
		return countSpineLeaf(nd.L, name) + countSpineLeaf(nd.R, name)
	}
	return 0
}

func countLeaf(node dsl.Node, name string) int {
	switch nd := node.(type) {
	case dsl.Leaf:
		if nd.Name == name {
			return 1
		}
	case dsl.And:
		return countLeaf(nd.L, name) + countLeaf(nd.R, name)
	case dsl.Or:
		return countLeaf(nd.L, name) + countLeaf(nd.R, name)
	case dsl.Not:
		return countLeaf(nd.X, name)
	}
	return 0
}

func flattenOr(n dsl.Or) []dsl.Node {
	var out []dsl.Node
	var walk func(dsl.Node)
	walk = func(nd dsl.Node) {
		if o, ok := nd.(dsl.Or); ok {
			walk(o.L)
			walk(o.R)
			return
		}
		out = append(out, nd)
	}
	walk(n.L)
	walk(n.R)
	return out
}

func flattenAnd(n dsl.And) []dsl.Node {
	var out []dsl.Node
	var walk func(dsl.Node)
	walk = func(nd dsl.Node) {
		if a, ok := nd.(dsl.And); ok {
			walk(a.L)
			walk(a.R)
			return
		}
		out = append(out, nd)
	}
	walk(n.L)
	walk(n.R)
	return out
}

// bindArgs sets the leaf's arguments on the pooled Field in place, so a rule
// call costs no wrapper allocation.
func bindArgs(f *Field, args []string) *Field {
	f.attrs = args
	return f
}
