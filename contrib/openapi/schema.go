package openapi

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	timeType       = reflect.TypeFor[time.Time]()
	rawMessageType = reflect.TypeFor[json.RawMessage]()
	marshalerType  = reflect.TypeFor[json.Marshaler]()
)

// schemaOf reflects t into a schema. Named struct types land in components
// and are returned as a $ref; everything else is inlined.
func (g *Generator) schemaOf(t reflect.Type) (*Schema, error) {
	t = derefType(t)

	if s, ok := g.override[t]; ok {
		return cloneSchema(s), nil
	}
	if t == timeType {
		return g.transformSchema(t, &Schema{Type: "string", Format: "date-time"})
	}
	if t == rawMessageType {
		return g.transformSchema(t, &Schema{}) // pass-through JSON: anything goes
	}

	switch t.Kind() {
	case reflect.String:
		return g.transformSchema(t, &Schema{Type: "string"})
	case reflect.Bool:
		return g.transformSchema(t, &Schema{Type: "boolean"})
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return g.transformSchema(t, &Schema{Type: "integer"})
	case reflect.Float32, reflect.Float64:
		return g.transformSchema(t, &Schema{Type: "number"})
	case reflect.Slice:
		// encoding/json serializes byte slices as base64 strings, not arrays
		if t.Elem().Kind() == reflect.Uint8 {
			return g.transformSchema(t, &Schema{Type: "string", ContentEncoding: "base64"})
		}
		items, err := g.schemaOf(t.Elem())
		if err != nil {
			return nil, err
		}
		return g.transformSchema(t, &Schema{Type: "array", Items: items})
	case reflect.Array:
		items, err := g.schemaOf(t.Elem())
		if err != nil {
			return nil, err
		}
		return g.transformSchema(t, &Schema{Type: "array", Items: items})
	case reflect.Map:
		value, err := g.schemaOf(t.Elem())
		if err != nil {
			return nil, err
		}
		return g.transformSchema(t, &Schema{Type: "object", AdditionalProperties: value})
	case reflect.Struct:
		// a struct that marshals itself (carbon.DateTime, ...) is a string
		// on the wire unless overridden via WithSchema.
		if t.Implements(marshalerType) || reflect.PointerTo(t).Implements(marshalerType) {
			return g.transformSchema(t, &Schema{Type: "string"})
		}
		return g.structRef(t)
	default:
		return g.transformSchema(t, &Schema{}) // interfaces, funcs: anything goes
	}
}

// structRef registers t under components once and returns a reference;
// anonymous structs are inlined instead. Distinct types that flatten to the
// same component name (a.User vs b.User) get numeric suffixes instead of
// silently overwriting each other.
func (g *Generator) structRef(t reflect.Type) (*Schema, error) {
	if t.Name() == "" {
		return g.structSchema(t)
	}

	name, ok := g.named[t]
	if !ok {
		base := componentName(t)
		name = base
		for i := 2; ; i++ {
			if _, taken := g.owner[name]; !taken {
				break
			}
			name = base + strconv.Itoa(i)
		}
		g.named[t] = name
		g.owner[name] = t
		g.doc.Components.Schemas[name] = &Schema{} // placeholder breaks cycles
		schema, err := g.structSchema(t)
		if err != nil {
			return nil, err
		}
		g.doc.Components.Schemas[name] = schema
	}

	return &Schema{Ref: "#/components/schemas/" + name}, nil
}

// structSchema builds the object schema for t's json-visible fields, with
// validate-tag constraints applied.
func (g *Generator) structSchema(t reflect.Type) (*Schema, error) {
	s := &Schema{Type: "object", Properties: map[string]*Schema{}}
	rules, err := g.rulesFor(t)
	if err != nil {
		return nil, err
	}

	for _, bf := range jsonFields(t, nil, map[reflect.Type]bool{}) {
		if bf.name == "" {
			continue
		}
		if _, taken := s.Properties[bf.name]; taken {
			continue // shallower field wins, like encoding/json
		}
		prop, err := g.schemaOf(bf.Type)
		if err != nil {
			return nil, err
		}
		if fr, ok := rules[indexKey(bf.index)]; ok {
			if applyRules(prop, fr.Rules) {
				s.Required = append(s.Required, bf.name)
			}
			applyElementRules(prop, fr.Element)
		}
		s.Properties[bf.name] = prop
		if err := applyFieldDocumentation(prop, bf.StructField); err != nil {
			return nil, err
		}
	}

	return g.transformSchema(t, s)
}

// bodyField is one json-visible field, with its full index path from the root
// type so validate rules resolve across embedded promotions.
type bodyField struct {
	reflect.StructField
	name  string
	index []int
}

// jsonFields flattens t the way encoding/json serializes it: anonymous
// embedded structs promote their fields into the parent object (the wire
// format is flat), while an embedded field carrying an explicit json name
// stays a nested property. Unexported embedded types still promote their
// exported fields, exactly like encoding/json. Name clashes resolve
// shallowest-first via the caller's Properties check.
func jsonFields(t reflect.Type, prefix []int, seen map[reflect.Type]bool) []bodyField {
	if seen[t] {
		return nil
	}
	seen[t] = true
	defer delete(seen, t)

	var out []bodyField
	for i := range t.NumField() {
		f := t.Field(i)
		idx := append(append([]int{}, prefix...), i)

		if f.Anonymous {
			ft := derefType(f.Type)
			tagName, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if ft.Kind() == reflect.Struct && tagName == "" && f.Tag.Get("json") != "-" {
				out = append(out, jsonFields(ft, idx, seen)...)
				continue
			}
		}
		if !f.IsExported() {
			continue
		}
		// name is "" for body-hidden fields (json:"-", uri-only); they stay in
		// the list so request() can still route them as parameters.
		out = append(out, bodyField{StructField: f, name: jsonName(f), index: idx})
	}
	return out
}

// jsonName returns the wire name of a field, or "" when it is hidden.
func jsonName(field reflect.StructField) string {
	tag := field.Tag.Get("json")
	if tag == "-" {
		return ""
	}
	if name, _, _ := strings.Cut(tag, ","); name != "" {
		return name
	}
	if tag == "" && field.Tag.Get("uri") != "" && field.Tag.Get("form") == "" {
		return "" // uri-only fields are path parameters, not body properties
	}
	return field.Name
}

// componentName derives a readable component name from a type, flattening
// generic instantiations of any depth: Envelope[Page[biz.User]] -> EnvelopePageUser.
func componentName(t reflect.Type) string {
	segments := strings.FieldsFunc(t.Name(), func(r rune) bool {
		return r == '[' || r == ']' || r == ',' || r == '*' || r == ' '
	})
	var b strings.Builder
	for _, segment := range segments {
		if j := strings.LastIndexByte(segment, '.'); j >= 0 {
			segment = segment[j+1:]
		}
		for _, r := range segment {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.' {
				b.WriteRune(r)
			}
		}
	}
	if b.Len() == 0 {
		return "Schema"
	}
	return b.String()
}

// derefType follows pointers with a bound so a recursive named pointer type
// (type P *P) cannot hang generation; mirrors the main module's deref bound.
// A type still a pointer after the bound falls to the open-schema default.
func derefType(t reflect.Type) reflect.Type {
	for range 32 {
		if t.Kind() != reflect.Pointer {
			return t
		}
		t = t.Elem()
	}
	return t
}

func cloneSchema(schema *Schema) *Schema {
	return cloneSchemaWith(schema, make(map[*Schema]*Schema))
}

func cloneSchemaWith(schema *Schema, seen map[*Schema]*Schema) *Schema {
	if schema == nil {
		return nil
	}
	if clone, ok := seen[schema]; ok {
		return clone
	}
	clone := *schema
	seen[schema] = &clone
	clone.Required = slices.Clone(schema.Required)
	clone.Enum = slices.Clone(schema.Enum)
	clone.Example = slices.Clone(schema.Example)
	clone.Default = slices.Clone(schema.Default)
	clone.Const = slices.Clone(schema.Const)
	clone.Minimum = clonePointer(schema.Minimum)
	clone.Maximum = clonePointer(schema.Maximum)
	clone.ExclusiveMinimum = clonePointer(schema.ExclusiveMinimum)
	clone.ExclusiveMaximum = clonePointer(schema.ExclusiveMaximum)
	clone.MinLength = clonePointer(schema.MinLength)
	clone.MaxLength = clonePointer(schema.MaxLength)
	clone.MinItems = clonePointer(schema.MinItems)
	clone.MaxItems = clonePointer(schema.MaxItems)
	clone.Not = cloneSchemaWith(schema.Not, seen)
	clone.AllOf = cloneSchemas(schema.AllOf, seen)
	clone.AnyOf = cloneSchemas(schema.AnyOf, seen)
	clone.OneOf = cloneSchemas(schema.OneOf, seen)
	clone.Items = cloneSchemaWith(schema.Items, seen)
	clone.AdditionalProperties = cloneSchemaWith(schema.AdditionalProperties, seen)
	if schema.Properties != nil {
		clone.Properties = maps.Clone(schema.Properties)
		for name, property := range clone.Properties {
			clone.Properties[name] = cloneSchemaWith(property, seen)
		}
	}
	return &clone
}

func clonePointer[T any](value *T) *T {
	if value == nil {
		return nil
	}
	return new(*value)
}

func cloneSchemas(schemas []*Schema, seen map[*Schema]*Schema) []*Schema {
	if schemas == nil {
		return nil
	}
	clone := make([]*Schema, len(schemas))
	for i, schema := range schemas {
		clone[i] = cloneSchemaWith(schema, seen)
	}
	return clone
}
