# validator

[![Go Version](https://img.shields.io/github/go-mod/go-version/libtnb/validator)](https://go.dev/) [![License](https://img.shields.io/github/license/libtnb/validator)](./LICENSE) [![Build Status](https://img.shields.io/github/actions/workflow/status/libtnb/validator/test.yml?branch=main)](https://github.com/libtnb/validator/actions) [![Go Report Card](https://goreportcard.com/badge/github.com/libtnb/validator)](https://goreportcard.com/report/github.com/libtnb/validator) [![Go Reference](https://pkg.go.dev/badge/github.com/libtnb/validator.svg)](https://pkg.go.dev/github.com/libtnb/validator)

Validation for structs, maps, JSON documents, form values and single values
with a boolean rule expression DSL, typed field access, atomic binding into
structs, filters and localized messages. The root module depends only on the
standard library and requires Go 1.27.

```go
type User struct {
	Email string   `validate:"required && email"`
	Age   int      `validate:"required && gte:18"`
	Tags  []string `validate:"dive && alpha"`
}

vd := validator.MustStruct(User{Email: "a@b.com", Age: 20, Tags: []string{"go"}})
if err := vd.Validate(ctx); err != nil {
	if errs, ok := validator.AsErrors(err); ok {
		fmt.Println(errs.All()) // field -> rule -> message
	} else {
		log.Printf("validation could not complete: %v", err) // *RuleError, cancellation
	}
}
```

## 🚀 Getting Started

```bash
go get github.com/libtnb/validator
```

```go
package main

import (
	"context"
	"fmt"

	"github.com/libtnb/validator"
)

type Signup struct {
	Email    string `validate:"required && email"`
	Password string `validate:"required && min:8"`
	Confirm  string `validate:"required && same:Password"`
}

func main() {
	vd, err := validator.Struct(Signup{Email: "a@b.com", Password: "supersecret", Confirm: "different"})
	if err != nil {
		panic(err) // not a struct, or a tag that does not compile
	}
	if err := vd.Validate(context.Background()); err != nil {
		fmt.Println(err) // Confirm: The Confirm and Password must match.
	}
}
```

## ✨ Features

### Inputs

Every constructor returns a `*Validation`; input errors (`ErrInvalidInput`)
and rule-configuration errors (`*RulesError` wrapping `ErrInvalidRules`) are
returned immediately, and nothing is evaluated until `Validate`. The `Must*`
forms panic instead, for static, known-valid configuration.

| Constructor | Input | Notes |
| --- | --- | --- |
| `Struct(data)` | Struct value or pointer | Rules come from `validate` tags. A nil pointer validates as the zero value; nested structs use dotted names; embedded structs promote their fields; struct elements of slices, arrays and maps are validated against their own tags as `field[i].sub` / `field[key].sub`; `validate:"-"` excludes a subtree from validation but keeps it bindable. |
| `Valid(ctx, data)` | Struct value or pointer | Verdict only: stops at the first failing field, never applies filters, allocates nothing for built-in rules. |
| `Map(data, rules)` | Any Go map | Non-string keys are rendered with `conv.ToString`; dotted rule names reach into nested maps. |
| `JSON(data, rules)` | One JSON object (`[]byte` or `string`) | Integers keep their precision (`int64`/`uint64`); duplicate names, invalid UTF-8, trailing data and non-object roots are rejected. |
| `Values(data, rules)` | `url.Values` | A key with one value maps to that string; a repeated key (`tags=a&tags=b`) maps to a `[]string`, so it validates with `dive` and binds into slice fields. |
| `Value(value, rule)` | One value | Validated under the field name `value`. |

The package-level functions use a shared `Validator` with the built-in rules
(`Default()`). Construct your own with `New(options...)` when rules, filters,
messages or other options differ; a `Validator` is immutable and safe to share,
and it caches compiled expressions, struct plans and rules-map plans.

```go
vd := validator.MustMap(
	map[string]any{"name": "alice", "role": "root"},
	map[string]string{"name": "required && alpha", "role": "required && in:admin,user"},
)
_ = vd.Validate(ctx)
fmt.Println(vd.Errors().OneFor("role")) // The selected role is invalid.
```

### Expression DSL

```text
required && (email || regex:"^[a-z]+@example\\.com$")
```

- Operators: `!` binds tightest, then `&&`, then `||`; parentheses group.
  `&`/`|` must be doubled, so a `|` inside a regex is never read as OR.
- Arguments follow `:` and are comma-separated (`between:3,20`). Double quotes
  and backslashes protect commas, operators and parentheses. `regex` and
  `not_regex` take one raw argument (commas literal).
- `dive` splits a collection field's expression into rules for the collection
  and rules for each element: `required && min:1 && dive && alpha`. It must be
  joined by `&&` on both sides, a trailing `dive` is an error, and a second
  `dive` inside the element rules is not supported. Element failures are
  reported as `field[i]` (slices, arrays) or `field[key]` (maps).
- Struct elements need no `dive`: every element of a `[]T`, `[N]T`,
  `map[K]T` or pointer-element collection of a struct `T` is validated
  against `T`'s own tags, and failures are reported as `field[i].sub` or
  `field[key].sub`. A nil pointer element validates as the zero value, the
  collection's own rules (and any `dive` rules) still apply, and
  `validate:"-"` on the collection skips its elements too.
- `sometimes` on the top-level `&&` chain skips the field when it is absent
  (missing key, nil pointer), which suits PATCH inputs. It is rejected under
  `||`, `!` or `dive`.

Most rules pass empty values (`IsEmpty` semantics: nil, `""`, `0`, `false`,
empty collections, nil pointers, zero `time.Time`), so presence is the job of
`required`, `filled` and `notblank`. `required` checks presence only;
`WithStrictRequired()` makes `required` and the `required_*` family reject
zero values too.

### Built-in rules

`Rules()` returns the catalog (91 rules) and `Filters()` the 10 filters.

**Presence**

| Rule | Passes when |
| --- | --- |
| `required` | The value is present (non-nil); with `WithStrictRequired` also non-zero. |
| `filled` | Present and not empty, regardless of options. |
| `notblank` | The string form has a non-whitespace character. |
| `sometimes` | Always; marks the field as skippable when absent. |

**Strings**

| Rule | Passes when |
| --- | --- |
| `alpha`, `alphanum`, `ascii` | Every rune is a letter / letter or digit / ASCII. |
| `lowercase`, `uppercase` | The string equals its lower/upper-cased form. |
| `contains:s`, `excludes:s` | The string contains / does not contain `s`. |
| `startswith:s`, `endswith:s` | The string has prefix / suffix `s`. |

**Numbers and sizes**

Numbers compare by value, strings and `[]byte` by rune count, other
collections by length. A `numeric` or `number` assertion in the same
expression switches string comparison to numeric value, so
`numeric && gte:18` bounds the number a form field holds. Integers compare
exactly (no float rounding above 2^53).

| Rule | Passes when |
| --- | --- |
| `min:n`, `max:n` | Size or value is `>= n` / `<= n`. |
| `between:lo,hi` | Size or value is within `[lo, hi]`. |
| `gt:n`, `gte:n`, `lt:n`, `lte:n` | Strict / inclusive comparisons. |
| `len:n`, `size:n` | Size or value equals `n`. |
| `digits:n` | The string form is exactly `n` ASCII digits. |
| `numeric` | A number, or a decimal string (sign, digits, optional fraction). |
| `number` | An integer, an integral float, or an integer string. |
| `boolean` | A bool, `0`/`1`, or a token accepted by `conv.ParseBool` (`true`, `yes`, `on`, ...). |

**Formats**

Format rules apply to the string form of the value and are backed by the
`is` package, which is usable on its own.

| Rule | Passes when |
| --- | --- |
| `email` | RFC 5322 style address with a dotted domain (syntax only). |
| `url`, `uri` | Absolute URL with scheme and host / absolute URI with a scheme. |
| `uuid`, `ulid`, `jwt`, `semver` | The respective textual form (no signature or version checks). |
| `ip`, `ipv4`, `ipv6`, `cidr`, `cidrv4`, `cidrv6`, `mac`, `hostname`, `fqdn`, `port`, `e164` | Network identifiers; `port` is an integer in 1..65535. |
| `json`, `base64`, `hexcolor`, `latitude`, `longitude`, `timezone` | Well-formed JSON / padded base64 / `#rgb[a]`, `#rrggbb[aa]` / decimal coordinates / IANA zone name. |
| `luhn`, `credit_card` | Luhn checksum / 12-19 digits passing Luhn, separators ignored. |
| `date`, `datetime[:layout]` | A `time.Time` or a string parsing with `conv.DefaultTimeLayouts`; `datetime` may fix one Go layout. |
| `regex:pattern`, `not_regex:pattern` | Go regexp match / non-match; an invalid pattern is a configuration error at construction. |

**Comparison**

Values compare by canonical string first, then numerically, so `ne:5.0`
matches the float `5` and `eq:0.10` matches `float32(0.1)`.

| Rule | Passes when |
| --- | --- |
| `in:a,b,...`, `not_in:a,b,...` | The value is / is not one of the arguments. |
| `in_ci:a,b,...` | Case-insensitive membership. |
| `eq:v`, `ne:v` | Equal / not equal to `v`. |
| `eq_ignore_case:v`, `ne_ignore_case:v` | Case-insensitive string equality / inequality. |

**Cross-field**

Arguments name sibling fields. A bare name resolves among the field's
siblings first (the same nested struct or map object), then from the root;
dotted names are absolute; dive elements use their container's siblings.
Inside a struct collection element the element is the root: names resolve
among its own fields, never the enclosing struct's.
Missing sibling arguments are rejected at construction because they would
make the conditional rules pass vacuously.

| Rule | Passes when |
| --- | --- |
| `required_if:F,v1,v2...`, `required_unless:F,v1...` | Present when `F` equals (does not equal) one of the values. |
| `required_with:F1,F2...`, `required_without:F1...` | Present when any listed field is present (absent). |
| `required_with_all:F1...`, `required_without_all:F1...` | Present when all listed fields are present (all absent). |
| `excluded_if:F,v...`, `excluded_unless:F,v...`, `excluded_with:F...`, `excluded_without:F...` | Empty under the mirrored conditions. |
| `same:F`, `eqfield:F` | The string form equals `F`'s. |
| `different:F`, `nefield:F` | The string form differs from `F`'s. |
| `gtfield:F`, `gtefield:F`, `ltfield:F`, `ltefield:F` | Numeric or `time.Time` comparison against `F`. |
| `confirmed` | Equals the `<name>_confirmation` sibling. |

**Time**

| Rule | Passes when |
| --- | --- |
| `after:D`, `after_or_equal:D`, `before:D`, `before_or_equal:D` | Chronological comparison. `D` that parses as a date is always the literal bound (so input keys cannot shadow a hard-coded cutoff); otherwise it names a sibling field. |

**Files**

The value is a `multipart.FileHeader` or `*multipart.FileHeader`.

| Rule | Passes when |
| --- | --- |
| `ext:jpg,png` | The file name (or a plain string value) has one of the extensions, case-insensitively. |
| `mimetypes:image/*,application/pdf` | The sniffed content type (first 512 bytes, never the client header) matches; `type/*` matches a family. |
| `filemin:512kb`, `filemax:10mb` | Size bounds; suffixes `b`, `kb`, `mb`, `gb`, `tb` are 1024-based. |

**Collections**

| Rule | Passes when |
| --- | --- |
| `unique` | A slice or array has no duplicate elements (a map no duplicate values); `1` and `"1"` stay distinct. |

### Filters

Filters transform a value before its rules run and before `ValidateAs` binds
it. Chains are `|`-separated with optional `:` arguments; they run only on
present, non-nil values, never on a field with `dive` rules, and a failing
filter is reported as a field failure rather than silently using the raw
value.

| Filter | Effect |
| --- | --- |
| `trim`, `ltrim`, `rtrim` | Trim whitespace, or the cutset given as argument (`trim:xy`). |
| `lower`, `upper`, `title` | Case folding; `title` also collapses whitespace runs. |
| `int`, `float`, `bool`, `string` | Convert through the `conv` package; overflow and unparsable input fail. |

```go
vd := validator.MustMap(
	map[string]any{"Email": "  Alice@Example.com "},
	map[string]string{"Email": "required && email"},
)
_ = vd.AddFilters("Email", "trim|lower")

var form struct{ Email string }
_ = vd.ValidateAs(ctx, &form) // form.Email == "alice@example.com"
```

### Binding

`ValidateAs(ctx, &dst)` validates and then writes the filtered input into
`dst`; `Bind(&dst)` writes the raw input without validating. Both are atomic:
on any conversion failure the destination is unchanged and a `*BindError`
(wrapping `ErrBindConversion`) names the field. Strings convert to numbers,
booleans and `time.Time`, `[]any` to typed slices, nested objects to structs;
integer overflow and unparsable strings are errors, never zero values.
Untagged fields bind too. `T` must be a non-pointer struct type
(`ErrBindTarget` otherwise).

### Results and errors

`Validate` returns `nil` on success, `*Errors` when fields failed, and
`*RuleError` (wrapping `ErrRuleEvaluation`) when a rule could not complete;
the two may be joined. `Err()` and `Fails()` read the same result later.

```go
if errs, ok := validator.AsErrors(err); ok {
	errs.One()            // first message
	errs.OneFor("Email")  // first message for a field
	errs.Messages("Email") // rule -> message
	errs.All()            // field -> rule -> message
	errs.Items()          // []FieldError with resolved messages
	errs.Has("Email")
}
```

### Messages, translations and attributes

Templates use `{field}` for the display name, `{0}`, `{1}`, ... for
arguments and `{N+}` for the arguments from `N` on, comma-joined.

- `WithMessages(map)`: keys are `"field.rule"` or `"rule"`; the specific key wins.
- `WithTranslation(map)`: same keys, lower precedence. The `translations`
  package ships `Es`, `Ja`, `Ko`, `Ru`, `Vi`, `ZhHans` and `ZhHant`.
- `WithAttributes(map)`: display names substituted for `{field}`.
- `WithTranslator(fn)`: dynamic lookup by rule after the maps miss.
- `WithTransformFunc(fn)`: post-processes every resolved message.
- `Validation.AddMessages(map)`: overrides for one validation, applied on read.

```go
v := validator.MustNew(
	validator.WithTranslation(translations.ZhHans()),
	validator.WithAttributes(map[string]string{"Email": "邮箱"}),
)
```

### Custom rules and filters

```go
v, err := validator.New(
	validator.WithRuleFunc("even", func(f *validator.Field) bool {
		n, ok := f.Value[int]()
		return ok && n%2 == 0
	}, "The {field} must be even."),
	validator.WithStringRule("slug", func(s string, args ...string) bool {
		return !strings.ContainsAny(s, " /")
	}, "The {field} must be a slug."),
)
```

- `WithRules(...)` registers `Rule` implementations: `Signature()`,
  `Passes(*Field) bool`, `Message()`. `Passes` must be deterministic and safe
  for concurrent use, and must not retain the pooled `*Field`.
- `WithFallibleRules(...)` registers `FallibleRule` implementations whose
  `Validate(*Field) (bool, error)` can fail. `false, nil` is a field failure;
  a non-nil error becomes a `*RuleError` and is never recorded as a field
  failure. Use `f.Context()` to bound I/O.
- `WithFilters(...)` registers `Filter` implementations.
- A rule may also implement `CheckArgs(args []string) error` to reject bad
  arguments at construction, and `IsRawArg() bool` to receive one raw argument.
- `Field` gives `Reflect()`, `Value[T]()`, `Attrs()`, `Name()`, `Root[T]()`,
  `Context()`, `SiblingValue(name)` and `Sibling[T](name)`.

Signatures must be identifiers (letters, digits, underscores; not starting
with a digit) and `dive` is reserved; a duplicate signature is
`ErrDuplicateRule` or `ErrDuplicateFilter` at `New`.

### Introspection

`Check[T]()` compiles every tag reachable from `T` and reports each invalid
one as a `*RulesError`, so a typo fails at start-up rather than on the first
request. `Describe[T]()` returns the flattened rules per field
(`FieldRules{Name, Index, Rules, Element, Exact}`) for schema generators;
`CheckType` and `DescribeType` take a `reflect.Type`.

```go
if err := validator.Check[Signup](); err != nil {
	log.Fatal(err)
}
```

### Options

| Option | Effect |
| --- | --- |
| `WithTagName(name)` | Struct tag to read (default `validate`). |
| `WithTagNameFunc(fn)` | Derive field names, e.g. from `json` tags. |
| `WithStrictRequired()` | `required` also rejects zero values. |
| `WithPrivateFieldValidation()` | Include unexported fields. |
| `WithoutBuiltinRules()` | Start from an empty registry. |
| `WithParallel(minFields)` | Evaluate fields concurrently (up to `GOMAXPROCS` goroutines) once a validation has at least `minFields` rule-bearing fields; rules and filters must then be safe for concurrent use. |

### Contrib modules

Separate Go modules under `contrib/`, versioned against a published root release:

- `github.com/libtnb/validator/contrib/openapi` generates OpenAPI 3.1
  documents from request/response types and `validate` tags, with field descriptions,
  typed examples, operation IDs, authentication schemes, and schema transforms.
  See the [OpenAPI module guide](contrib/openapi/README.md).

  ```go
  g := openapi.MustNew("users", "1.0.0")
  err := g.Add[CreateUser](
  	http.MethodPost,
  	"/users",
  	openapi.WithResponse[User](http.StatusCreated),
  	openapi.WithResponse[Problem](http.StatusBadRequest),
  )
  spec, _ := g.JSON()
  ```

- `github.com/libtnb/validator/contrib/gormrules` adds database-backed
  `exists` and `not_exists` rules over a `*gorm.DB`:
  `gormrules.New(db)` returns a `Validator` that understands
  `not_exists:users,email`.

API details and runnable examples are on
[pkg.go.dev](https://pkg.go.dev/github.com/libtnb/validator); a demo program
lives in [`_examples`](./_examples) (`go run ./_examples`).

## 🤝 Contributing

Please read the [contributing guide](CONTRIBUTING.md) before submitting a PR.

## 📄 License

This project is licensed under the MIT License - see the [LICENSE](LICENSE) file for details.
