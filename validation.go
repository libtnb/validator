package validator

import (
	"context"
	"errors"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

var validationPool = sync.Pool{New: func() any { return &Validation{} }}

// Validation is one input together with its rule configuration and, after
// Validate, its result. Constructors return it with the input's rules
// attached; AddRules, AddFilters and AddMessages may adjust it until Validate
// runs, after which they return ErrValidated. Validate runs once and the
// result is read through Errors, Err and Fails.
//
// A Validation is not safe for concurrent use and is meant to serve one
// request; the Validator behind it is the shareable object.
type Validation struct {
	validator *Validator
	// src is the input data set. Struct and single-value inputs live inline
	// in ss and vs with src pointing at them, so the pooled fast path never
	// allocates; map-backed inputs box a mapSource.
	src source
	ss  structSource
	vs  varSource
	// plan is the precompiled execution plan of the shared rules snapshot; it
	// is authoritative while rulesShared is true.
	plan       []compiledField
	rules      map[string]string
	filters    map[string]string
	filtered   map[string]any
	filterErrs map[string]string // field -> failed-filter diagnostic
	errors     Errors
	runtimeErr error
	names      []string

	rulesShared     bool // rules and plan alias a cached snapshot; copy-on-write before mutation
	filtersPrepared bool
	validated       bool
}

func newValidation(v *Validator, src source) *Validation {
	vd := &Validation{validator: v, src: src}
	vd.errors.v = v
	return vd
}

// Bind writes the raw input into dst without validating. Every field of T
// that the input names is converted (strings to numbers, booleans and times,
// []any to typed slices, nested objects to structs), untagged fields
// included; fields the input does not name keep their value. Binding is
// atomic: on any failure dst is left exactly as it was. T must be a
// non-pointer struct type.
//
// Returns ErrBindTarget for a nil dst or a non-struct T, and *BindError
// (wrapping ErrBindConversion) naming the first field that could not be
// converted.
func (vd *Validation) Bind[T any](dst *T) error {
	if _, err := validationStructType[T]("Bind"); err != nil || dst == nil {
		return ErrBindTarget
	}
	return vd.bindInto(reflect.ValueOf(dst), false)
}

// ValidateAs runs Validate and, on success, binds the filtered input into dst
// like Bind, so trimmed or coerced values are what the caller receives.
// Nothing is written unless validation and every conversion succeed.
//
// Returns ErrBindTarget for a nil dst or a non-struct T (checked before
// validating); ErrNilContext for a nil ctx; *RuleError or the context's
// cancellation cause when validation could not complete; *Errors joined with
// ErrValidationFailed when fields failed, so AsErrors recovers the details;
// and *BindError when a conversion fails. Binding errors are not field
// failures and carry no ErrValidationFailed.
func (vd *Validation) ValidateAs[T any](ctx context.Context, dst *T) error {
	if _, err := validationStructType[T]("ValidateAs"); err != nil || dst == nil {
		return ErrBindTarget
	}
	if err := vd.Validate(ctx); err != nil {
		if vd.runtimeErr != nil {
			return err
		}
		return errors.Join(ErrValidationFailed, err)
	}
	return vd.bindInto(reflect.ValueOf(dst), true)
}

// Validate runs filters and rules and records the result. The first call
// with a non-nil context freezes the Validation: later calls, and Err, return
// the same result, including one caused by a context that was already done.
// Fields are evaluated in name order (concurrently above the WithParallel
// threshold), a "sometimes" field is skipped when absent, and every field
// and every && operand is evaluated so Errors is complete.
//
// Returns ErrNilContext for a nil ctx, the context's cancellation cause when
// ctx was done before or during evaluation, *Errors when fields failed, and
// *RuleError when a rule could not complete; the last two may be joined. A
// nil error means the input passed.
func (vd *Validation) Validate(ctx context.Context) error {
	if ctx == nil {
		return ErrNilContext
	}
	if vd.validated {
		return vd.Err()
	}
	vd.validated = true
	if err := context.Cause(ctx); err != nil {
		vd.runtimeErr = err
		return err
	}

	vd.prepareFilters() // serial: goroutines below only read vd.filtered
	if len(vd.filterErrs) > 0 {
		names := make([]string, 0, len(vd.filterErrs))
		for n := range vd.filterErrs {
			names = append(names, n)
		}
		slices.Sort(names)
		for _, n := range names {
			vd.errors.add(vd.diag(n, vd.filterErrs[n]), n)
		}
	}

	// Fast path: an unmodified rules snapshot runs its precompiled plan.
	if vd.rulesShared {
		vd.runPlan(ctx, vd.plan)
		return vd.Err()
	}

	names := vd.names[:0]
	if cap(names) < len(vd.rules) {
		names = make([]string, 0, len(vd.rules))
	}
	for name, expr := range vd.rules {
		if strings.TrimSpace(expr) != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	vd.names = names

	threshold := vd.validator.parallel
	if threshold > 0 && len(names) >= threshold {
		vd.validateParallel(ctx, names)
		return vd.Err()
	}

	for _, name := range names {
		before := len(vd.errors.items)
		var err error
		vd.errors.items, err = vd.evalField(
			ctx,
			name,
			vd.rules[name],
			vd.errors.items,
		)
		if err != nil {
			vd.runtimeErr = errors.Join(vd.runtimeErr, err)
		}
		for j := before; j < len(vd.errors.items); j++ {
			vd.errors.bases = appendGrown(vd.errors.bases, name)
		}
	}
	return vd.Err()
}

// Errors returns the collection of field failures. It is empty before
// Validate and after a passing run. The pointer stays valid for the life of
// the Validation and its messages reflect AddMessages overrides.
func (vd *Validation) Errors() *Errors { return &vd.errors }

// Err returns the result of Validate as an error: nil when the input passed
// (a literal nil, never a typed nil), *Errors when fields failed, *RuleError
// or the cancellation cause when the run could not complete, and the two
// joined when both apply. Before Validate it is nil.
func (vd *Validation) Err() error {
	var validationErr error
	if len(vd.errors.items) > 0 {
		validationErr = &vd.errors
	}
	return errors.Join(vd.runtimeErr, validationErr)
}

// Fails reports whether Validate recorded field failures or could not
// complete. It is false before Validate.
func (vd *Validation) Fails() bool {
	return vd.runtimeErr != nil || len(vd.errors.items) > 0
}

func (vd *Validation) attachStruct(val reflect.Value, plan *structPlan) {
	vd.ss = structSource{val: val, plan: plan}
	vd.src = &vd.ss
}

// attachVar stores a single value inline (no source boxing, no rules map).
func (vd *Validation) attachVar(value any) {
	vd.vs = varSource{}
	if value != nil {
		vd.vs.val = reflect.ValueOf(value)
	}
	vd.src = &vd.vs
}

// attachPlan shares a cached rules snapshot read-only; AddRules and
// RemoveRules copy-on-write before mutating.
func (vd *Validation) attachPlan(rules map[string]string, plan []compiledField) {
	vd.rules, vd.plan, vd.rulesShared = rules, plan, true
}

// structPlan returns the plan of a struct input, or nil for other inputs.
func (vd *Validation) structPlan() *structPlan {
	if s, ok := vd.src.(*structSource); ok {
		return s.plan
	}
	return nil
}

// reset clears a pooled Validation while keeping its grown slices for reuse.
func (vd *Validation) reset() {
	items := vd.errors.items[:0]
	bases := vd.errors.bases[:0]
	names := vd.names[:0]
	*vd = Validation{}
	vd.errors.items = items
	vd.errors.bases = bases
	vd.names = names
}

func (vd *Validation) ensureMutable() error {
	if vd.validated {
		return ErrValidated
	}
	return nil
}

// validateParallel: bounded workers pull fields off an atomic counter into
// disjoint per-field result slots (append-unsafe shared store), merged sorted.
func (vd *Validation) validateParallel(ctx context.Context, names []string) {
	type result struct {
		fields []FieldError
		err    error
	}
	results := make([]result, len(names))
	var next atomic.Int64
	runWorkers(len(names), func() {
		for {
			i := int(next.Add(1)) - 1
			if i >= len(names) {
				return
			}
			results[i].fields, results[i].err = vd.evalField(
				ctx,
				names[i],
				vd.rules[names[i]],
				nil,
			)
		}
	})
	for i, result := range results {
		vd.runtimeErr = errors.Join(vd.runtimeErr, result.err)
		for _, e := range result.fields {
			vd.errors.add(e, names[i])
		}
	}
}

func (vd *Validation) runPlan(ctx context.Context, plan []compiledField) {
	threshold := vd.validator.parallel
	if threshold > 0 && len(plan) >= threshold {
		vd.runPlanParallel(ctx, plan)
		return
	}
	for _, cf := range plan {
		before := len(vd.errors.items)
		var err error
		vd.errors.items, err = vd.evalCompiledField(ctx, cf, vd.errors.items)
		vd.runtimeErr = errors.Join(vd.runtimeErr, err)
		for j := before; j < len(vd.errors.items); j++ {
			vd.errors.bases = appendGrown(vd.errors.bases, cf.name)
		}
	}
}

func (vd *Validation) runPlanParallel(ctx context.Context, plan []compiledField) {
	type result struct {
		fields []FieldError
		err    error
	}
	results := make([]result, len(plan))
	var next atomic.Int64
	runWorkers(len(plan), func() {
		for {
			i := int(next.Add(1)) - 1
			if i >= len(plan) {
				return
			}
			results[i].fields, results[i].err = vd.evalCompiledField(ctx, plan[i], nil)
		}
	})
	for i, result := range results {
		vd.runtimeErr = errors.Join(vd.runtimeErr, result.err)
		for _, e := range result.fields {
			vd.errors.add(e, plan[i].name)
		}
	}
}

// runWorkers fans work out to min(n, GOMAXPROCS) goroutines, the caller included.
func runWorkers(n int, work func()) {
	workers := min(n, runtime.GOMAXPROCS(0))
	var wg sync.WaitGroup
	wg.Add(workers - 1)
	for w := 1; w < workers; w++ {
		go func() {
			defer wg.Done()
			work()
		}()
	}
	work()
	wg.Wait()
}
