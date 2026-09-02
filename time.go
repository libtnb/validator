package validator

import (
	"reflect"
	"strings"
	"time"

	"github.com/libtnb/validator/conv"
)

func init() {
	registerRules(
		&afterRule{},
		&afterOrEqualRule{},
		&beforeRule{},
		&beforeOrEqualRule{},
	)
}

var (
	_ Rule = (*afterRule)(nil)
	_ Rule = (*afterOrEqualRule)(nil)
	_ Rule = (*beforeRule)(nil)
	_ Rule = (*beforeOrEqualRule)(nil)
)

type afterRule struct{}

func (r *afterRule) Signature() string { return "after" }

func (r *afterRule) Passes(f *Field) bool {
	return timeCompare(f, func(c int) bool { return c > 0 })
}

func (r *afterRule) Message() string { return "The {field} must be a date after {0}." }

type afterOrEqualRule struct{}

func (r *afterOrEqualRule) Signature() string { return "after_or_equal" }

func (r *afterOrEqualRule) Passes(f *Field) bool {
	return timeCompare(f, func(c int) bool { return c >= 0 })
}

func (r *afterOrEqualRule) Message() string {
	return "The {field} must be a date after or equal to {0}."
}

type beforeRule struct{}

func (r *beforeRule) Signature() string { return "before" }

func (r *beforeRule) Passes(f *Field) bool {
	return timeCompare(f, func(c int) bool { return c < 0 })
}

func (r *beforeRule) Message() string { return "The {field} must be a date before {0}." }

type beforeOrEqualRule struct{}

func (r *beforeOrEqualRule) Signature() string { return "before_or_equal" }

func (r *beforeOrEqualRule) Passes(f *Field) bool {
	return timeCompare(f, func(c int) bool { return c <= 0 })
}

func (r *beforeOrEqualRule) Message() string {
	return "The {field} must be a date before or equal to {0}."
}

// timeCompare three-way compares the field's time against the bound named by
// the argument (see timeBound). Empty self passes (omitempty); an unparseable
// side fails closed.
func timeCompare(f *Field, ok func(c int) bool) bool {
	rv := f.Reflect()
	if isEmptyV(rv) {
		return true
	}
	attrs := f.Attrs()
	if len(attrs) == 0 {
		return false
	}
	self, valid := timeValue(rv)
	if !valid {
		return false
	}
	other, valid := timeBound(f, attrs[0])
	if !valid {
		return false
	}
	return ok(self.Compare(other))
}

// timeBound resolves the rule argument. An arg that parses as a date is
// ALWAYS the literal bound — map/JSON keys are user-controlled, so a sibling
// lookup first would let an attacker shadow a hard-coded cutoff
// ("2026-01-01": ...) — otherwise it names a sibling field whose value must
// itself be a time.
func timeBound(f *Field, arg string) (time.Time, bool) {
	if lit, ok := parseTimeLiteral(arg); ok {
		return lit, true
	}
	ov, found := crossSibling(f, arg)
	if !found {
		return time.Time{}, false
	}
	return timeValue(ov)
}

// timeValue extracts a time: time.Time as-is, strings/[]byte/integers via
// conv.ToTime. Empty values (blank string, zero time.Time) fail: an empty
// reference cannot anchor a chronological assertion — conv.ToTime("") returns
// the zero time with no error, which would otherwise compare against year 1.
func timeValue(rv reflect.Value) (time.Time, bool) {
	if isEmptyV(rv) {
		return time.Time{}, false
	}
	if rv.Type() == timeType {
		return rv.Interface().(time.Time), true
	}
	if !rv.CanInterface() {
		return time.Time{}, false
	}
	t, err := conv.ToTime(rv.Interface())
	if err != nil || t.IsZero() {
		return time.Time{}, false
	}
	return t, true
}

// parseTimeLiteral rejects blank input for the same reason as timeValue.
func parseTimeLiteral(s string) (time.Time, bool) {
	if strings.TrimSpace(s) == "" {
		return time.Time{}, false
	}
	t, err := conv.ToTime(s)
	if err != nil || t.IsZero() {
		return time.Time{}, false
	}
	return t, true
}
