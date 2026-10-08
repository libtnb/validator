package validator

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
)

// Validator compiles rule expressions and produces Validations. It is
// immutable after New and safe for concurrent use, so share one per
// configuration (rules, filters, messages, options) rather than constructing
// one per request. Compiled expressions, struct plans and rules-map plans are
// cached inside it: the first validation of a type or rule set pays the
// compilation cost, later ones do not.
type Validator struct {
	registry  *registry
	exprCache memoCache[*compiled]
	diveCache memoCache[diveSplit]
	typeCache sync.Map
	// rules-map plan caches (see cache.go): L1 by map pointer, L2 by content, Value by expression.
	rulesPlans     sync.Map
	rulesPlanCount atomic.Int64
	contentPlans   memoCache[*mapPlan]
	varPlans       memoCache[*mapPlan]
	builtin        bool

	tagName       string
	tagNameFunc   TagNameFunc
	transformFunc TransformFunc

	attributes             map[string]string
	messages               map[string]string
	translation            map[string]string
	translatorFn           TranslatorFunc
	strictRequired         bool
	privateFieldValidation bool
	parallel               int
}

// New constructs a Validator from options, applied in order. The built-in
// rules and filters are registered first unless WithoutBuiltinRules is
// given, so a custom rule named like a built-in one fails with
// ErrDuplicateRule.
//
// Returns ErrInvalidOption for a nil option or an invalid option argument,
// ErrInvalidSignature for a malformed rule or filter name, and
// ErrDuplicateRule or ErrDuplicateFilter for a signature registered twice.
func New(options ...Option) (*Validator, error) {
	cfg := config{builtin: true, tagName: "validate"}
	for i, option := range options {
		if option == nil {
			return nil, fmt.Errorf("%w: option %d is nil", ErrInvalidOption, i)
		}
		if err := option(&cfg); err != nil {
			return nil, err
		}
	}

	v := &Validator{
		registry:               newRegistry(),
		builtin:                cfg.builtin,
		tagName:                cfg.tagName,
		tagNameFunc:            cfg.tagNameFunc,
		transformFunc:          cfg.transformFunc,
		attributes:             cfg.attributes,
		messages:               cfg.messages,
		translation:            cfg.translation,
		translatorFn:           cfg.translatorFn,
		strictRequired:         cfg.strictRequired,
		privateFieldValidation: cfg.privateFieldValidation,
		parallel:               cfg.parallel,
	}
	if v.builtin {
		if err := v.registerBuiltins(); err != nil {
			return nil, err
		}
	}
	for _, rule := range cfg.rules {
		if err := v.registry.addRule(rule); err != nil {
			return nil, err
		}
	}
	for _, rule := range cfg.fallibleRules {
		if err := v.registry.addFallibleRule(rule); err != nil {
			return nil, err
		}
	}
	for _, filter := range cfg.filters {
		if err := v.registry.addFilter(filter); err != nil {
			return nil, err
		}
	}
	return v, nil
}

// MustNew is New for static configuration: it panics with the error New
// would return.
func MustNew(options ...Option) *Validator {
	v, err := New(options...)
	if err != nil {
		panic(err)
	}
	return v
}

// registerBuiltins installs the package catalog, swapping the required
// family for its strict variant under WithStrictRequired.
func (v *Validator) registerBuiltins() error {
	for _, r := range Rules() {
		if v.strictRequired {
			if sf, ok := r.(strictForm); ok {
				r = sf.withStrict()
			}
		}
		if err := v.registry.addRule(r); err != nil {
			return err
		}
	}
	for _, f := range Filters() {
		if err := v.registry.addFilter(f); err != nil {
			return err
		}
	}
	return nil
}

// Check compiles every rule expression reachable from struct type T, nested
// and embedded fields and struct collection elements included, and reports
// each invalid tag as a *RulesError joined into one error; an element field
// is named "field[].sub". Call it at start-up so a typo in a tag fails there
// rather than on the first request. T must be a non-pointer struct type; any
// other type is an error.
func (v *Validator) Check[T any]() error {
	t, err := validationStructType[T]("Check")
	if err != nil {
		return err
	}
	return v.CheckType(t)
}

// CheckType is Check for a reflect.Type, for schema generators and other
// callers that discover types at runtime. Pointer types are dereferenced; a
// nil or non-struct type is an error.
func (v *Validator) CheckType(t reflect.Type) error {
	if t == nil {
		return errors.New("validator: CheckType requires a struct type")
	}
	t = derefType(t)
	if t.Kind() != reflect.Struct {
		return errors.New("validator: CheckType requires a struct type")
	}
	return v.getStructPlan(t).deepErr()
}

// Struct prepares a Validation whose rules come from data's struct tags. data
// is a struct or a pointer to one; a nil pointer validates as the zero value,
// so required fields still fail. Fields are named by their Go name (or by
// WithTagNameFunc), nested structs use dotted names, embedded structs promote
// their fields, and a "-" tag excludes a field and its nested fields from
// validation while keeping them bindable. The struct elements of slice, array
// and map fields are validated against their own type's tags and reported as
// "field[i].sub" or "field[key].sub"; a nil pointer element validates as the
// zero value, and cross-field rules inside an element resolve among that
// element's fields. The type's plan is built once and
// cached. Nothing is evaluated until Validate.
//
// Returns ErrInvalidInput when data is not a struct, and *RulesError values
// (wrapping ErrInvalidRules) for tags that do not compile.
func (v *Validator) Struct(data any) (*Validation, error) {
	vd := newValidation(v, nil)
	v.attachSource(vd, data)
	sp := vd.structPlan()
	if sp == nil {
		return nil, fmt.Errorf("%w: Struct requires a struct value", ErrInvalidInput)
	}
	if err := sp.deepErr(); err != nil {
		return nil, err
	}
	vd.attachPlan(sp.rules, sp.execPlan)
	return vd, nil
}

// MustStruct is Struct with panic-on-error semantics, for inputs whose type
// and tags are known to be valid.
func (v *Validator) MustStruct(data any) *Validation {
	validation, err := v.Struct(data)
	if err != nil {
		panic(err)
	}
	return validation
}

// Valid reports whether data passes its struct-tag rules without building an
// error collection: it stops at the first failing field and, for built-in
// rules, allocates nothing, so prefer it when only the verdict matters. It
// never applies filters. The error is non-nil only when validation could not
// complete (ErrNilContext, ErrInvalidInput, *RulesError, *RuleError or the
// context's cancellation cause); false with a nil error is a plain failure.
func (v *Validator) Valid(ctx context.Context, data any) (bool, error) {
	if ctx == nil {
		return false, ErrNilContext
	}
	vd := validationPool.Get().(*Validation)
	vd.validator = v
	v.attachSource(vd, data)
	sp := vd.structPlan()
	if sp == nil {
		vd.reset()
		validationPool.Put(vd)
		return false, fmt.Errorf("%w: Valid requires a struct value", ErrInvalidInput)
	}
	if err := sp.deepErr(); err != nil {
		vd.reset()
		validationPool.Put(vd)
		return false, err
	}
	vd.attachPlan(sp.rules, sp.execPlan)
	ok, err := vd.validFast(ctx)
	vd.reset()
	validationPool.Put(vd)
	return ok, err
}

// Map prepares a Validation over any map type with explicit field
// expressions (field name -> expression). Non-string keys are rendered with
// conv.ToString, and when two keys render the same the survivor is chosen
// deterministically. Dotted expression names reach into nested maps. The
// rules map is compiled once and cached by content; it is neither retained
// nor modified, so it may be a package-level literal.
//
// Returns *RulesError values (wrapping ErrInvalidRules) for expressions that
// do not compile.
func (v *Validator) Map[M ~map[K]V, K comparable, V any](
	data M,
	rules map[string]string,
) (*Validation, error) {
	converted, ok := asStringMap(data)
	if !ok {
		return nil, fmt.Errorf("%w: Map requires a map value", ErrInvalidInput)
	}
	vd := newValidation(v, mapSource{m: converted})
	if err := applyRules(vd, rules); err != nil {
		return nil, err
	}
	return vd, nil
}

// MustMap is Map with panic-on-error semantics.
func (v *Validator) MustMap[M ~map[K]V, K comparable, V any](data M, rules map[string]string) *Validation {
	validation, err := v.Map(data, rules)
	if err != nil {
		panic(err)
	}
	return validation
}

// JSON decodes one JSON object and prepares a Validation with explicit field
// expressions, as Map does. Numbers are decoded as int64, uint64 or float64
// rather than float64 alone, so large integers keep their precision. The
// document must be a single object: duplicate names, invalid UTF-8, trailing
// data and non-object roots are rejected.
//
// Returns ErrInvalidInput for malformed or non-object input and *RulesError
// values (wrapping ErrInvalidRules) for expressions that do not compile.
func (v *Validator) JSON[Bytes ~[]byte | ~string](
	data Bytes,
	rules map[string]string,
) (*Validation, error) {
	input := []byte(data)
	validSyntax := jsontext.Value(input).IsValid()
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.UseNumber()
	var raw any
	err := dec.Decode(&raw)
	var trailing bool
	if err == nil {
		// Reject trailing data, including a stray close delimiter.
		var extra json.RawMessage
		trailing = dec.Decode(&extra) != io.EOF
	}
	raw = normalizeJSONNumbers(raw)
	m, isObject := raw.(map[string]any)
	if m == nil {
		m = map[string]any{}
	}
	switch {
	case !validSyntax || err != nil:
		return nil, fmt.Errorf("%w: invalid JSON", ErrInvalidInput)
	case trailing:
		return nil, fmt.Errorf("%w: trailing JSON data", ErrInvalidInput)
	case !isObject:
		return nil, fmt.Errorf("%w: JSON value is not an object", ErrInvalidInput)
	}
	vd := newValidation(v, mapSource{m: m})
	if err := applyRules(vd, rules); err != nil {
		return nil, err
	}
	return vd, nil
}

// MustJSON is JSON with panic-on-error semantics.
func (v *Validator) MustJSON[Bytes ~[]byte | ~string](data Bytes, rules map[string]string) *Validation {
	validation, err := v.JSON(data, rules)
	if err != nil {
		panic(err)
	}
	return validation
}

// Values prepares a Validation from form or query data with explicit field
// expressions. A key with one value maps to that string and a key with
// several values (tags=a&tags=b) maps to a []string, so repeated parameters
// validate with dive and bind into slice fields. Every value is a string:
// use numeric, number or boolean rules, or filters such as int, to interpret
// them.
//
// Returns *RulesError values (wrapping ErrInvalidRules) for expressions that
// do not compile.
func (v *Validator) Values(data url.Values, rules map[string]string) (*Validation, error) {
	m := make(map[string]any, len(data))
	for k, vs := range data {
		switch len(vs) {
		case 0:
			m[k] = ""
		case 1:
			m[k] = vs[0]
		default:
			m[k] = slices.Clone(vs)
		}
	}
	vd := newValidation(v, mapSource{m: m})
	if err := applyRules(vd, rules); err != nil {
		return nil, err
	}
	return vd, nil
}

// MustValues is Values with panic-on-error semantics.
func (v *Validator) MustValues(data url.Values, rules map[string]string) *Validation {
	validation, err := v.Values(data, rules)
	if err != nil {
		panic(err)
	}
	return validation
}

// Value prepares a Validation for one value under the field name "value",
// for ad-hoc checks such as a path parameter or a configuration setting.
// The expression is compiled once and cached. Cross-field rules find no
// siblings here.
//
// Returns *RulesError (wrapping ErrInvalidRules) when rule does not compile.
func (v *Validator) Value(value any, rule string) (*Validation, error) {
	vd := newValidation(v, nil)
	vd.attachVar(value)
	mp := v.varPlan(rule)
	if err := compiledFieldsError(mp.plan); err != nil {
		return nil, err
	}
	vd.attachPlan(mp.rules, mp.plan)
	return vd, nil
}

// MustValue is Value with panic-on-error semantics.
func (v *Validator) MustValue(value any, rule string) *Validation {
	validation, err := v.Value(value, rule)
	if err != nil {
		panic(err)
	}
	return validation
}

func validationStructType[T any](operation string) (reflect.Type, error) {
	t := reflect.TypeFor[T]()
	if t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("validator: %s requires a non-pointer struct type", operation)
	}
	return t, nil
}

func validateSignature(kind, sig string) error {
	if sig == "" {
		return fmt.Errorf("%w: %s signature is empty", ErrInvalidSignature, kind)
	}
	if sig == "dive" {
		return fmt.Errorf("%w: %q is reserved", ErrInvalidSignature, sig)
	}
	for i := 0; i < len(sig); i++ {
		c := sig[i]
		ident := c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (i > 0 && c >= '0' && c <= '9')
		if !ident {
			return fmt.Errorf(
				"%w: invalid %s signature %s",
				ErrInvalidSignature,
				kind,
				strconv.Quote(sig),
			)
		}
	}
	return nil
}

// applyRules attaches the precompiled plan for a caller rules map; the plan's rules
// snapshot is shared read-only (AddRules/RemoveRules copy-on-write), so the caller's
// map is never touched or retained.
func applyRules(vd *Validation, rules map[string]string) error {
	if len(rules) == 0 {
		return nil
	}
	mp := vd.validator.rulesPlan(rules)
	if err := compiledFieldsError(mp.plan); err != nil {
		return err
	}
	vd.attachPlan(mp.rules, mp.plan)
	return nil
}

func compiledFieldsError(fields []compiledField) error {
	var errs []error
	for _, field := range fields {
		if field.buildErr != nil {
			errs = append(errs, &RulesError{Field: field.name, Err: field.buildErr})
		}
	}
	return errors.Join(errs...)
}

// normalizeJSONNumbers replaces json.Number with int64, uint64 or float64 (in
// that preference) so rules see typed numbers and large integers keep their
// precision; a number that fits none stays a string.
func normalizeJSONNumbers(v any) any {
	switch t := v.(type) {
	case json.Number:
		s := string(t)
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return i
		}
		if u, err := strconv.ParseUint(s, 10, 64); err == nil {
			return u
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f
		}
		return s
	case map[string]any:
		for k, e := range t {
			t[k] = normalizeJSONNumbers(e)
		}
		return t
	case []any:
		for i, e := range t {
			t[i] = normalizeJSONNumbers(e)
		}
		return t
	default:
		return v
	}
}
