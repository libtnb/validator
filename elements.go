package validator

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/libtnb/validator/conv"
)

// This file validates the struct elements of slice, array and map fields.
// A struct plan records every such field whose element type carries rules;
// each element then runs its own type's plan in a child Validation, so
// cross-field names resolve among the element's fields and failures are
// reported under "field[i].sub" or "field[key].sub". Element types that can
// contain themselves track the collections and pointers on the current path,
// so cyclic data terminates.

// elemField is a slice, array or map field whose struct elements are
// validated against their own type's plan.
type elemField struct {
	name   string
	index  []int
	typ    reflect.Type // element struct type, pointers stripped
	cyclic bool         // typ can hold collections of itself
}

// visitKey identifies a collection or element pointer on the element path.
type visitKey struct {
	ptr uintptr
	n   int
	typ reflect.Type
}

// elementStruct returns the element type of a slice, array or map type with
// pointers stripped, or nil when the elements are not structs.
func elementStruct(t reflect.Type) reflect.Type {
	switch t.Kind() {
	case reflect.Slice, reflect.Array, reflect.Map:
	default:
		return nil
	}
	et := derefType(t.Elem())
	if et.Kind() != reflect.Struct || et == timeType {
		return nil
	}
	return et
}

// buildElemFields lists the plan's collection fields whose element types
// declare rules, name-sorted. Reachability is a type walk rather than a plan
// lookup, so a type that holds collections of itself does not recurse into
// its own unfinished plan.
func (v *Validator) buildElemFields(sp *structPlan) []elemField {
	var elems []elemField
	for _, fp := range sp.entries {
		if fp.elem == nil || !v.scanType(fp.elem, map[reflect.Type]bool{}, func(rules string, _ reflect.Type) bool {
			return strings.TrimSpace(rules) != ""
		}) {
			continue
		}
		cyclic := v.scanType(fp.elem, map[reflect.Type]bool{}, func(_ string, elem reflect.Type) bool {
			return elem == fp.elem
		})
		elems = append(elems, elemField{name: fp.name, index: fp.index, typ: fp.elem, cyclic: cyclic})
	}
	sort.Slice(elems, func(i, j int) bool { return elems[i].name < elems[j].name })
	return elems
}

// scanType walks the fields validation reaches from struct type t (visible
// fields, nested and embedded structs, and struct collection elements) and
// reports whether match accepts one; match receives the field's tag and its
// collection element type, nil when the field is not a struct collection.
func (v *Validator) scanType(t reflect.Type, seen map[reflect.Type]bool, match func(rules string, elem reflect.Type) bool) bool {
	if seen[t] {
		return false
	}
	seen[t] = true
	defer delete(seen, t)

	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		ft := derefType(sf.Type)
		isStruct := ft.Kind() == reflect.Struct && ft != timeType
		embedded := sf.Anonymous && isStruct
		if sf.PkgPath != "" && !embedded && !v.privateFieldValidation {
			continue
		}
		rules := sf.Tag.Get(v.tagName)
		if rules == "-" {
			continue
		}
		if embedded && sf.PkgPath != "" && !v.privateFieldValidation {
			rules = "" // an unexported embedded field promotes its fields, not its own tag
		}
		next := ft
		var elem reflect.Type
		if !isStruct {
			elem = elementStruct(ft)
			next = elem
		}
		if match(rules, elem) {
			return true
		}
		if next != nil && v.scanType(next, seen, match) {
			return true
		}
	}
	return false
}

// planErrors joins the invalid tags of sp and of every element type it
// reaches, element fields named "field[].sub".
func (v *Validator) planErrors(sp *structPlan) error {
	var errs []error
	v.collectPlanErrors(sp, "", map[reflect.Type]bool{}, &errs)
	return errors.Join(errs...)
}

func (v *Validator) collectPlanErrors(sp *structPlan, prefix string, seen map[reflect.Type]bool, errs *[]error) {
	if seen[sp.typ] {
		return
	}
	seen[sp.typ] = true
	defer delete(seen, sp.typ)

	for _, cf := range sp.execPlan {
		if cf.buildErr != nil {
			*errs = append(*errs, &RulesError{Field: prefix + cf.name, Err: cf.buildErr})
		}
	}
	for _, ef := range sp.elems {
		v.collectPlanErrors(v.getStructPlan(ef.typ), prefix+ef.name+"[].", seen, errs)
	}
}

// elemFields returns the element fields of a struct input, nil otherwise.
func (vd *Validation) elemFields() []elemField {
	if sp := vd.structPlan(); sp != nil {
		return sp.elems
	}
	return nil
}

// evalElemField appends the failures of every element of ef's collection to
// items and bases. A nil collection is skipped and a nil pointer element
// validates as the zero value. Reflection panics become execution errors.
func (vd *Validation) evalElemField(
	ctx context.Context,
	ef elemField,
	items []FieldError,
	bases []string,
) (outItems []FieldError, outBases []string, err error) {
	outItems, outBases = items, bases
	defer func() {
		if recovered := recover(); recovered != nil {
			err = &RuleError{Field: ef.name, Err: fmt.Errorf("%w: %s", ErrRulePanic, conv.ToString(recovered))}
		}
	}()
	val := vd.ss.byIndex(ef.index)
	if !val.IsValid() {
		return outItems, outBases, nil
	}
	stack, ok := vd.enter(ef, val)
	if !ok {
		return outItems, outBases, nil
	}
	plan := vd.validator.getStructPlan(ef.typ)

	var child *Validation
	switch val.Kind() {
	case reflect.Slice, reflect.Array:
		for i := 0; i < val.Len() && err == nil; i++ {
			var ok bool
			if child, ok = vd.child(child, ef, plan, val.Index(i), stack); !ok {
				continue
			}
			child.runPlan(ctx, plan.execPlan)
			if child.Fails() {
				outItems, outBases, err = child.adopt(ef.name+"["+strconv.Itoa(i)+"]", outItems, outBases)
			}
		}
	case reflect.Map:
		type failure struct {
			mapKeyOrder
			child *Validation
		}
		var failed []failure
		for it := val.MapRange(); it.Next(); {
			var ok bool
			if child, ok = vd.child(child, ef, plan, it.Value(), stack); !ok {
				continue
			}
			child.runPlan(ctx, plan.execPlan)
			if !child.Fails() {
				continue
			}
			failed = append(failed, failure{mapKeyOrder: mapKeyOrderOf(it.Key(), it.Value()), child: child})
			stop := child.runtimeErr != nil
			child = nil // kept until labelled
			if stop {
				break
			}
		}
		labels := mapFailureLabels(failed)
		for i, f := range failed {
			var childErr error
			outItems, outBases, childErr = f.child.adopt(ef.name+"["+labels[i]+"]", outItems, outBases)
			err = errors.Join(err, childErr)
			f.child.release()
		}
	}
	if child != nil {
		child.release()
	}
	return outItems, outBases, err
}

// elemFieldPasses is evalElemField's verdict-only form for Valid: it stops at
// the first failing element and builds no error keys.
func (vd *Validation) elemFieldPasses(ctx context.Context, ef elemField) (bool, error) {
	val := vd.ss.byIndex(ef.index)
	if !val.IsValid() {
		return true, nil
	}
	stack, ok := vd.enter(ef, val)
	if !ok {
		return true, nil
	}
	plan := vd.validator.getStructPlan(ef.typ)

	var child *Validation
	passed, err := true, error(nil)
	switch val.Kind() {
	case reflect.Slice, reflect.Array:
		for i := 0; passed && err == nil && i < val.Len(); i++ {
			if child, ok = vd.child(child, ef, plan, val.Index(i), stack); ok {
				passed, err = child.validFast(ctx)
			}
		}
	case reflect.Map:
		for it := val.MapRange(); passed && err == nil && it.Next(); {
			if child, ok = vd.child(child, ef, plan, it.Value(), stack); ok {
				passed, err = child.validFast(ctx)
			}
		}
	}
	if child != nil {
		child.release()
	}
	return passed && err == nil, err
}

// enter returns the element path extended with val's collection; ok is false
// when that collection is already being validated further up the path.
func (vd *Validation) enter(ef elemField, val reflect.Value) ([]visitKey, bool) {
	if !ef.cyclic {
		return vd.stack, true
	}
	switch val.Kind() {
	case reflect.Slice, reflect.Map:
		key := visitKey{ptr: val.Pointer(), n: val.Len(), typ: val.Type()}
		if slices.Contains(vd.stack, key) {
			return nil, false
		}
		return append(vd.stack[:len(vd.stack):len(vd.stack)], key), true
	}
	return vd.stack, true
}

// child points a Validation at one element, reusing c when it is non-nil and
// taking one from the pool otherwise; ok is false, with c returned untouched,
// for an element pointer already being validated further up the path.
func (vd *Validation) child(c *Validation, ef elemField, plan *structPlan, ev reflect.Value, stack []visitKey) (*Validation, bool) {
	if ef.cyclic && ev.Kind() == reflect.Pointer && !ev.IsNil() {
		key := visitKey{ptr: ev.Pointer(), typ: ev.Type()}
		if slices.Contains(stack, key) {
			return c, false
		}
		stack = append(stack[:len(stack):len(stack)], key)
	}
	sv := unwrapValue(ev)
	switch {
	case !sv.IsValid():
		sv = reflect.New(ef.typ).Elem()
	case vd.validator.privateFieldValidation && !sv.CanAddr():
		// unsafe reads of unexported composite fields need addressability
		addr := reflect.New(sv.Type()).Elem()
		addr.Set(sv)
		sv = addr
	}
	if c == nil {
		c = validationPool.Get().(*Validation)
	} else {
		c.reset()
	}
	c.validator = vd.validator
	c.errors.v = vd.validator
	c.attachStruct(sv, plan)
	c.attachPlan(plan.rules, plan.execPlan)
	c.stack = stack
	return c, true
}

// adopt appends a finished child's failures under prefix and returns its
// execution error with field names prefixed the same way.
func (vd *Validation) adopt(prefix string, items []FieldError, bases []string) ([]FieldError, []string, error) {
	for i, fe := range vd.errors.items {
		fe.Field = prefix + "." + fe.Field
		items = append(items, fe)
		bases = append(bases, prefix+"."+vd.errors.bases[i])
	}
	return items, bases, prefixFieldErrors(vd.runtimeErr, prefix)
}

func (vd *Validation) release() {
	vd.reset()
	validationPool.Put(vd)
}

// prefixFieldErrors renames the fields of the RuleError and RulesError values
// in err, through joins, as children of prefix; other errors pass unchanged.
func prefixFieldErrors(err error, prefix string) error {
	if err == nil {
		return nil
	}
	join := func(field string) string {
		if field == "" {
			return prefix
		}
		return prefix + "." + field
	}
	switch e := err.(type) {
	case *RuleError:
		renamed := *e
		renamed.Field = join(renamed.Field)
		return &renamed
	case *RulesError:
		renamed := *e
		renamed.Field = join(renamed.Field)
		return &renamed
	case interface{ Unwrap() []error }:
		errs := e.Unwrap()
		renamed := make([]error, len(errs))
		for i, inner := range errs {
			renamed[i] = prefixFieldErrors(inner, prefix)
		}
		return errors.Join(renamed...)
	}
	return err
}
