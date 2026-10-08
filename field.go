package validator

import (
	"context"
	"reflect"
)

// Field is the value and request context handed to a Rule, FallibleRule or
// rule function. Fields are pooled: one is valid only during the call that
// receives it, so never retain a *Field or the slice returned by Attrs. A
// Field is not safe for concurrent use.
type Field struct {
	name  string
	scope string
	rv    reflect.Value
	val   reflect.Value
	attrs []string
	ctx   context.Context
	vd    *Validation

	// siblings is used by direct rule tests and zero-allocation internal callers.
	// Engine-created Fields resolve siblings through vd instead.
	siblings map[string]*Field
	data     any
}

// Reflect returns the current value with pointers and interfaces unwrapped
// and filters applied. An absent, nil or explicitly null value is an invalid
// reflect.Value, so check IsValid before calling methods on it. Under
// WithPrivateFieldValidation a value read from an unexported field may not
// be interfaceable.
func (f *Field) Reflect() reflect.Value {
	if f.rv.IsValid() {
		return f.rv
	}
	return f.val
}

// Value returns the current value as T. ok is false when the value is absent
// or has another dynamic type; no conversion is attempted, so an int field
// does not satisfy Value[int64].
func (f *Field) Value[T any]() (T, bool) { return reflectAs[T](f.Reflect()) }

// Attrs returns the rule's arguments as written in the expression, unquoted
// and split on commas; raw-argument rules such as regex receive exactly one.
// The slice is shared and read-only and is valid only during the call.
func (f *Field) Attrs() []string { return f.attrs }

// Name returns the validation name a failure is reported under: the Go or
// tag-derived name, dotted for nested struct fields, "field[i]" or
// "field[key]" for a dive element, and "value" for Value inputs. Inside a
// struct collection element it is relative to the element; failures are
// reported with the "field[i]." prefix added.
func (f *Field) Name() string { return f.name }

// Root returns the whole input as T: the struct value (never its pointer) for
// Struct inputs (the element itself inside a struct collection element),
// map[string]any for Map, JSON and Values inputs, and the value as given for
// Value inputs. ok is false when T does not match.
func (f *Field) Root[T any]() (T, bool) {
	value := f.data
	if f.vd != nil {
		value = f.vd.rawData()
	}
	typed, ok := value.(T)
	return typed, ok
}

// Context returns the context passed to Validate, ValidateAs or Valid, so a
// FallibleRule can bound its I/O. Outside a validation run it is
// context.Background.
func (f *Field) Context() context.Context {
	if f.ctx == nil {
		return context.Background()
	}
	return f.ctx
}

// SiblingValue resolves another field's current value for cross-field rules.
// A bare name is looked up among the current field's siblings first (the
// same nested struct or map object; for a dive element, the container's
// siblings), then from the root, which inside a struct collection element
// is the element; a dotted name is absolute. The relative
// step never resolves to the field itself. ok is false when the name is
// unknown; Value inputs have no siblings.
func (f *Field) SiblingValue(name string) (reflect.Value, bool) {
	if sibling, ok := f.siblings[name]; ok && sibling != nil {
		return sibling.Reflect(), true
	}
	if f.vd == nil {
		return reflect.Value{}, false
	}
	return f.vd.resolveScoped(f.scope, name)
}

// Sibling resolves another field like SiblingValue and returns it as T; ok
// is false when the name is unknown or the value has another dynamic type.
func (f *Field) Sibling[T any](name string) (T, bool) {
	v, ok := f.SiblingValue(name)
	if !ok {
		var zero T
		return zero, false
	}
	return reflectAs[T](v)
}

// scopeName is the field's stable identity for cross-field lookups: the dive
// container name (whose Name() is a bracketed error key), else the field name.
func (f *Field) scopeName() string { return f.scope }

func reflectAs[T any](value reflect.Value) (T, bool) {
	var zero T
	if !value.IsValid() || !value.CanInterface() {
		return zero, false
	}
	typed, ok := value.Interface().(T)
	return typed, ok
}
