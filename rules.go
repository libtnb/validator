package validator

import "slices"

var (
	builtinRules   []Rule
	builtinFilters []Filter
)

// Rules returns a copy of the built-in rules in registration order, for
// documentation, introspection, or re-registering a subset on a Validator
// built with WithoutBuiltinRules. The slice is never nil and modifying it
// does not affect the package.
func Rules() []Rule { return slices.Clone(builtinRules) }

// Filters returns a copy of the built-in filters (trim, ltrim, rtrim, lower,
// upper, title, int, float, bool, string). The slice is never nil and
// modifying it does not affect the package.
func Filters() []Filter { return slices.Clone(builtinFilters) }

func registerRules(rs ...Rule)     { builtinRules = append(builtinRules, rs...) }
func registerFilters(fs ...Filter) { builtinFilters = append(builtinFilters, fs...) }
