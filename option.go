package validator

import (
	"fmt"
	"maps"
	"reflect"
)

// TagNameFunc derives a field's validation name from its struct field, for
// example from a json tag so error keys match the wire format; returning ""
// keeps the Go field name. The name is used in error keys, messages,
// attributes and cross-field references.
type TagNameFunc func(field reflect.StructField) string

// TransformFunc post-processes every resolved message, for example to
// capitalize or wrap it. A panic inside it is recovered and the untransformed
// message is used.
type TransformFunc func(message string) string

// TranslatorFunc looks up a template by rule signature at message resolution
// time, after the WithMessages and WithTranslation maps miss; returning false
// falls through to the rule's own Message. It must be safe for concurrent use.
type TranslatorFunc func(rule string) (string, bool)

type config struct {
	builtin                bool
	tagName                string
	tagNameFunc            TagNameFunc
	transformFunc          TransformFunc
	attributes             map[string]string
	messages               map[string]string
	translation            map[string]string
	translatorFn           TranslatorFunc
	strictRequired         bool
	privateFieldValidation bool
	parallel               int
	rules                  []Rule
	fallibleRules          []FallibleRule
	filters                []Filter
}

// Option configures a Validator during New. Options run in the order given
// and the first error aborts construction; the resulting Validator is
// immutable.
type Option func(*config) error

// WithTagName selects the struct tag that holds rule expressions; the default
// is "validate". An empty name is ErrInvalidOption.
func WithTagName(name string) Option {
	return func(config *config) error {
		if name == "" {
			return fmt.Errorf("%w: tag name is empty", ErrInvalidOption)
		}
		config.tagName = name
		return nil
	}
}

// WithTagNameFunc installs a TagNameFunc, typically to name fields after
// their json tag so error keys match the request body. A nil fn is
// ErrInvalidOption.
func WithTagNameFunc(fn TagNameFunc) Option {
	return func(config *config) error {
		if fn == nil {
			return fmt.Errorf("%w: tag name function is nil", ErrInvalidOption)
		}
		config.tagNameFunc = fn
		return nil
	}
}

// WithTransformFunc installs a TransformFunc applied to every resolved
// message. A nil fn is ErrInvalidOption.
func WithTransformFunc(fn TransformFunc) Option {
	return func(config *config) error {
		if fn == nil {
			return fmt.Errorf("%w: transform function is nil", ErrInvalidOption)
		}
		config.transformFunc = fn
		return nil
	}
}

// WithStrictRequired makes required and the required_* family reject zero
// values (0, "", false, empty collections, nil, zero time.Time) as well as
// absent ones. Without it required only checks presence, so a submitted
// empty string passes; use filled or notblank when that must fail.
func WithStrictRequired() Option {
	return func(config *config) error {
		config.strictRequired = true
		return nil
	}
}

// WithPrivateFieldValidation includes unexported struct fields in plans, so
// their tags are validated and they resolve as siblings and bind targets.
// Their values are read through unsafe access to an addressable copy of the
// input.
func WithPrivateFieldValidation() Option {
	return func(config *config) error {
		config.privateFieldValidation = true
		return nil
	}
}

// WithoutBuiltinRules starts from an empty registry, so only the rules and
// filters added by other options exist and an expression naming a built-in
// fails to compile. Rules and Filters expose the catalog for re-registering
// a subset.
func WithoutBuiltinRules() Option {
	return func(config *config) error {
		config.builtin = false
		return nil
	}
}

// WithAttributes maps validation names to the display names substituted for
// {field} in messages. Later options merge over earlier ones. A nil map is
// ErrInvalidOption.
func WithAttributes(attributes map[string]string) Option {
	return func(config *config) error {
		if attributes == nil {
			return fmt.Errorf("%w: attributes are nil", ErrInvalidOption)
		}
		config.attributes = mergeStrMap(config.attributes, attributes)
		return nil
	}
}

// WithParallel evaluates fields concurrently, on up to GOMAXPROCS
// goroutines, once a validation has at least minFields rule-bearing fields.
// Rules and filters must then be safe for concurrent use. Evaluation is
// sequential when the option is omitted; minFields <= 0 is ErrInvalidOption.
func WithParallel(minFields int) Option {
	return func(config *config) error {
		if minFields <= 0 {
			return fmt.Errorf("%w: parallel threshold must be positive", ErrInvalidOption)
		}
		config.parallel = minFields
		return nil
	}
}

// WithMessages overrides failure templates, keyed by "field.rule" or "rule";
// the more specific key wins. Templates use {field}, {0}, {1}, ... and {N+}
// (the arguments from N on, comma-joined). Later options merge over earlier
// ones. A nil map is ErrInvalidOption.
func WithMessages(messages map[string]string) Option {
	return func(config *config) error {
		if messages == nil {
			return fmt.Errorf("%w: messages are nil", ErrInvalidOption)
		}
		config.messages = mergeStrMap(config.messages, messages)
		return nil
	}
}

// WithTranslation sets localized templates with the same keys and
// placeholders as WithMessages but lower precedence, so a WithMessages entry
// still wins. The translations package provides ready-made maps. A nil map
// is ErrInvalidOption.
func WithTranslation(messages map[string]string) Option {
	return func(config *config) error {
		if messages == nil {
			return fmt.Errorf("%w: translation is nil", ErrInvalidOption)
		}
		config.translation = mergeStrMap(config.translation, messages)
		return nil
	}
}

// WithTranslator installs a TranslatorFunc consulted after the message and
// translation maps, for catalogs that cannot be materialized as a map. A nil
// fn is ErrInvalidOption.
func WithTranslator(fn TranslatorFunc) Option {
	return func(config *config) error {
		if fn == nil {
			return fmt.Errorf("%w: translator is nil", ErrInvalidOption)
		}
		config.translatorFn = fn
		return nil
	}
}

// WithRules registers custom Rule implementations. A nil rule is
// ErrInvalidOption, a malformed signature is ErrInvalidSignature, and a
// signature already registered (built-in or custom) is ErrDuplicateRule at
// New.
func WithRules(rules ...Rule) Option {
	return func(config *config) error {
		for i, rule := range rules {
			if nilLike(rule) {
				return fmt.Errorf("%w: rule %d is nil", ErrInvalidOption, i)
			}
			if err := validateSignature("rule", rule.Signature()); err != nil {
				return err
			}
		}
		config.rules = append(config.rules, rules...)
		return nil
	}
}

// WithFallibleRules registers FallibleRule implementations, whose errors
// surface as *RuleError instead of field failures. The same nil, signature
// and duplicate checks as WithRules apply.
func WithFallibleRules(rules ...FallibleRule) Option {
	return func(config *config) error {
		for i, rule := range rules {
			if nilLike(rule) {
				return fmt.Errorf("%w: fallible rule %d is nil", ErrInvalidOption, i)
			}
			if err := validateSignature("rule", rule.Signature()); err != nil {
				return err
			}
		}
		config.fallibleRules = append(config.fallibleRules, rules...)
		return nil
	}
}

// WithFilters registers custom Filter implementations. A nil filter is
// ErrInvalidOption, a malformed signature is ErrInvalidSignature, and a
// signature already registered is ErrDuplicateFilter at New.
func WithFilters(filters ...Filter) Option {
	return func(config *config) error {
		for i, filter := range filters {
			if nilLike(filter) {
				return fmt.Errorf("%w: filter %d is nil", ErrInvalidOption, i)
			}
			if err := validateSignature("filter", filter.Signature()); err != nil {
				return err
			}
		}
		config.filters = append(config.filters, filters...)
		return nil
	}
}

// funcRule adapts a plain function to Rule for WithRuleFunc.
type funcRule struct {
	sig string
	msg string
	fn  func(*Field) bool
}

func (r funcRule) Signature() string    { return r.sig }
func (r funcRule) Passes(f *Field) bool { return r.fn(f) }
func (r funcRule) Message() string      { return r.msg }

// WithRuleFunc registers a Rule built from a function, for checks that need
// no state. fn is bound by the Rule contract: deterministic, safe for
// concurrent use, and not retaining the Field. message is the failure
// template. A nil fn is ErrInvalidOption; signature is checked like
// WithRules.
func WithRuleFunc(signature string, fn func(*Field) bool, message string) Option {
	return func(config *config) error {
		if fn == nil {
			return fmt.Errorf("%w: rule function is nil", ErrInvalidOption)
		}
		return WithRules(funcRule{sig: signature, fn: fn, msg: message})(config)
	}
}

// WithStringRule registers a Rule over the string form of the value: empty
// values pass (IsEmpty semantics) and other values are rendered with
// conv.ToString before fn sees them together with the rule's arguments. A
// nil fn is ErrInvalidOption; signature is checked like WithRules.
func WithStringRule(signature string, fn func(string, ...string) bool, message string) Option {
	return func(config *config) error {
		if fn == nil {
			return fmt.Errorf("%w: string rule function is nil", ErrInvalidOption)
		}
		return WithRuleFunc(signature, func(field *Field) bool {
			rv := field.Reflect()
			return isEmptyV(rv) || fn(valString(rv), field.Attrs()...)
		}, message)(config)
	}
}

func mergeStrMap(dst, src map[string]string) map[string]string {
	out := make(map[string]string, len(dst)+len(src))
	maps.Copy(out, dst)
	maps.Copy(out, src)
	return out
}

// nilLike reports a nil interface or an interface holding a typed nil, which
// would panic on the first method call.
func nilLike(value any) bool {
	if value == nil {
		return true
	}
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}
