package validator

import (
	"reflect"
	"strings"

	"github.com/libtnb/validator/internal/dsl"
)

// RuleInfo is one rule invocation from an expression: min:3 becomes Name
// "min" with Args ["3"]. Args are unquoted; a rule written without arguments
// has nil Args.
type RuleInfo struct {
	// Name is the rule signature as written in the expression.
	Name string
	// Args are the unquoted arguments, nil when none were given.
	Args []string
}

// FieldRules lists the rules declared on one struct field, flattened from
// the top-level AND chain of its expression. Element holds the rules that
// apply to container elements (after dive). Rules under || or ! cannot be
// flattened losslessly: those subtrees are omitted and Exact reports false,
// so a consumer knows the list is a lower bound.
type FieldRules struct {
	// Name is the field's validation name, dotted for nested fields.
	Name string
	// Index locates the field for reflect.Type.FieldByIndex.
	Index []int
	// Rules apply to the field value itself.
	Rules []RuleInfo
	// Element rules apply to slice/array/map elements (dive).
	Element []RuleInfo
	// Exact is false when || or ! branches were omitted.
	Exact bool
}

// Describe reports the rules declared on struct type T for consumers that
// translate them into another representation, such as an OpenAPI generator
// mapping min:3 to minLength. Every field with a non-empty tag yields one
// FieldRules, in plan order; struct-valued and embedded fields with tags are
// included because their rules are enforced too. Unknown rule names are
// reported as written rather than rejected, so pair it with Check to catch
// typos. T must be a non-pointer struct type.
//
// Returns an error when T is not a struct type or an expression does not
// parse; the message carries the position.
func (v *Validator) Describe[T any]() ([]FieldRules, error) {
	t, err := validationStructType[T]("Describe")
	if err != nil {
		return nil, &dsl.ParseError{Msg: err.Error()}
	}
	return v.DescribeType(t)
}

// DescribeType is Describe for a reflect.Type, for schema generators that
// discover nested types dynamically. Pointer types are dereferenced; a nil or
// non-struct type is an error.
func (v *Validator) DescribeType(t reflect.Type) ([]FieldRules, error) {
	if t == nil {
		return nil, &dsl.ParseError{Msg: "validator: DescribeType requires a struct type"}
	}
	t = derefType(t)
	if t.Kind() != reflect.Struct {
		return nil, &dsl.ParseError{Msg: "validator: DescribeType requires a struct type"}
	}

	sp := v.getStructPlan(t)
	out := make([]FieldRules, 0, len(sp.entries))
	for _, fp := range sp.entries {
		// non-leaf entries (struct-valued fields, embedded structs) carry rules
		// too — `Profile *Profile validate:"required"` is enforced at runtime,
		// so filtering on leaf would hide it from consumers.
		if fp.dead || strings.TrimSpace(fp.rules) == "" {
			continue
		}

		fr := FieldRules{Name: fp.name, Index: fp.index, Exact: true}

		container, element, hasDive, err := dsl.SplitDive(fp.rules, v.isRawArg)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(container) != "" {
			node, err := dsl.Parse(container, v.isRawArg)
			if err != nil {
				return nil, err
			}
			fr.Exact = flattenRules(node, &fr.Rules) && fr.Exact
		}
		if hasDive && strings.TrimSpace(element) != "" {
			node, err := dsl.Parse(element, v.isRawArg)
			if err != nil {
				return nil, err
			}
			fr.Exact = flattenRules(node, &fr.Element) && fr.Exact
		}

		out = append(out, fr)
	}

	return out, nil
}

// Describe reports the rules declared on struct type T using the Default
// Validator; see Validator.Describe.
func Describe[T any]() ([]FieldRules, error) {
	return Default().Describe[T]()
}

// flattenRules collects the leaves of a top-level AND chain; it reports false
// when an || or ! subtree had to be skipped.
func flattenRules(n dsl.Node, rules *[]RuleInfo) bool {
	switch x := n.(type) {
	case dsl.Leaf:
		*rules = append(*rules, RuleInfo{Name: x.Name, Args: x.Args})
		return true
	case dsl.And:
		left := flattenRules(x.L, rules)
		return flattenRules(x.R, rules) && left
	default: // Or, Not: not expressible as a flat rule list
		return false
	}
}
