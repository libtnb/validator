package openapi_test

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/libtnb/validator/contrib/openapi"
)

func TestFieldDocumentationAcrossInputLocationsAndResponses(t *testing.T) {
	type address struct {
		City string `json:"city" openapi:"description='City name',example='Paris'"`
	}
	type request struct {
		ID        string    `uri:"id" openapi:"description='Product ID',example='P-1'"`
		Page      int       `query:"page" openapi:"description='Page number',example='2',default='1'"`
		Name      string    `json:"name" openapi:"description='Product name',example='Notebook',default=''"`
		Enabled   bool      `json:"enabled" openapi:"description='Whether enabled',example='false',default='false'"`
		Price     float64   `json:"price" openapi:"description='Unit price',example='12.5'"`
		Tags      []string  `json:"tags" openapi:"description='Labels',example=[\"new\"]"`
		Legacy    string    `json:"legacy" openapi:"description='Compatibility identifier',deprecated"`
		Secret    string    `json:"secret" openapi:"description='Write-only secret',writeOnly"`
		Home      address   `json:"home" openapi:"description='Home address'"`
		Office    address   `json:"office" openapi:"description='Office address'"`
		Locations []address `json:"locations" openapi:"description='Other locations'"`
	}
	type result struct {
		ID int `json:"id" openapi:"description='Assigned ID',example='42',readOnly"`
	}
	g := openapi.MustNew("t", "1")
	if err := g.Add[request]("POST", "/products/{id}", openapi.WithResponse[result](201)); err != nil {
		t.Fatal(err)
	}
	doc := g.Document()
	op := doc.Paths["/products/{id}"]["post"]
	if op.Parameters[0].Description != "Product ID" || string(op.Parameters[0].Example) != `"P-1"` || op.Parameters[1].Description != "Page number" || string(op.Parameters[1].Schema.Default) != "1" {
		t.Fatalf("parameter metadata missing: %+v", op.Parameters)
	}
	for _, parameter := range op.Parameters {
		if parameter.Schema.Description != "" || parameter.Schema.Example != nil || parameter.Schema.Deprecated {
			t.Fatal("parameter metadata was duplicated inside its schema")
		}
	}
	fields := op.RequestBody.Content["application/json"].Schema.Properties
	if string(fields["name"].Example) != `"Notebook"` || string(fields["name"].Default) != `""` || string(fields["enabled"].Example) != "false" || string(fields["price"].Example) != "12.5" || string(fields["tags"].Example) != `["new"]` {
		t.Fatal("typed field examples/defaults were lost")
	}
	if !fields["legacy"].Deprecated || !fields["secret"].WriteOnly {
		t.Fatal("field flags missing")
	}
	if fields["home"].Description != "Home address" || fields["office"].Description != "Office address" || fields["home"].Ref != fields["office"].Ref {
		t.Fatal("per-use descriptions were merged into the shared component")
	}
	if doc.Components.Schemas["address"].Description != "" || doc.Components.Schemas["address"].Properties["city"].Description != "City name" || !doc.Components.Schemas["result"].Properties["id"].ReadOnly {
		t.Fatal("nested or response field documentation missing")
	}
	before, err := g.JSON()
	if err != nil {
		t.Fatal(err)
	}
	fields["name"].Default[0] = 'x'
	fields["enabled"].Example[0] = 'x'
	after, err := g.JSON()
	if err != nil || string(before) != string(after) {
		t.Fatal("field example snapshots were aliased")
	}
}

func TestMalformedDocumentationTagsFailTransaction(t *testing.T) {
	type badInteger struct {
		Value int `json:"value" openapi:"example='abc'"`
	}
	type fractionalInteger struct {
		Value int `json:"value" openapi:"example='1.0000000000000000001'"`
	}
	type badBoolean struct {
		Value bool `json:"value" openapi:"default='yes'"`
	}
	type badArray struct {
		Value []string `json:"value" openapi:"example={}"`
	}
	type badJSON struct {
		Value []string `json:"value" openapi:"example=["`
	}
	type badDeprecated struct {
		Value string `json:"value" openapi:"deprecated='sometimes'"`
	}
	type badAccess struct {
		Value string `json:"value" openapi:"readOnly,writeOnly"`
	}
	for _, test := range []struct {
		name string
		add  func(*openapi.Generator) error
	}{
		{"non-numeric integer", addMetadataRequest[badInteger]},
		{"fractional integer", addMetadataRequest[fractionalInteger]},
		{"invalid boolean", addMetadataRequest[badBoolean]},
		{"invalid array", addMetadataRequest[badArray]},
		{"invalid JSON", addMetadataRequest[badJSON]},
		{"bad deprecated", addMetadataRequest[badDeprecated]},
		{"contradictory access", addMetadataRequest[badAccess]},
	} {
		t.Run(test.name, func(t *testing.T) {
			g := openapi.MustNew("t", "1")
			if err := test.add(g); err == nil || errors.Is(err, openapi.ErrInvalidOption) {
				t.Fatalf("malformed tag error = %v", err)
			}
			if len(g.Document().Paths) != 0 || len(g.Document().Components.Schemas) != 0 {
				t.Fatal("malformed tag committed state")
			}
		})
	}
	// Add has generic type arguments, so malformed tag fixtures remain concrete.
	type invalid struct {
		Value int `json:"value" openapi:"example='not-a-number'"`
	}
	type nested struct {
		Invalid invalid `json:"invalid"`
	}
	g := openapi.MustNew("t", "1")
	if err := g.Add[nested]("POST", "/broken", openapi.WithOperationID("reusable"), openapi.WithResponse[any](200)); err == nil || errors.Is(err, openapi.ErrInvalidOption) {
		t.Fatalf("malformed tag error = %v", err)
	}
	if len(g.Document().Paths) != 0 || len(g.Document().Components.Schemas) != 0 {
		t.Fatal("malformed tag committed schemas")
	}
	if err := g.Add[openapi.NoBody]("GET", "/valid", openapi.WithOperationID("reusable"), openapi.WithResponse[any](200)); err != nil {
		t.Fatal(err)
	}
}

func addMetadataRequest[T any](g *openapi.Generator) error {
	return g.Add[T]("POST", "/metadata", openapi.WithResponse[any](200))
}

func TestSchemaTransformsKeepInferredFieldsAndRollback(t *testing.T) {
	type contact struct {
		Email string `json:"email" openapi:"description='Email address'"`
		Phone string `json:"phone" openapi:"description='Phone number'"`
	}
	type request struct {
		ID      string  `uri:"id"`
		Contact contact `json:"contact" validate:"required"`
	}
	var retained *openapi.Schema
	g := openapi.MustNew("t", "1", openapi.WithSchemaTransform[contact](func(schema *openapi.Schema) error {
		schema.AnyOf = []*openapi.Schema{{Required: []string{"email"}}, {Required: []string{"phone"}}}
		retained = schema
		return nil
	}), openapi.WithSchemaTransform[request](func(schema *openapi.Schema) error {
		if _, exists := schema.Properties["ID"]; exists {
			return fmt.Errorf("path parameter leaked into request body")
		}
		schema.Description = "Contact update"
		return nil
	}))
	if err := g.Add[request]("POST", "/contacts/{id}", openapi.WithResponse[contact](200)); err != nil {
		t.Fatal(err)
	}
	doc := g.Document()
	if doc.Paths["/contacts/{id}"]["post"].RequestBody.Content["application/json"].Schema.Description != "Contact update" || len(doc.Components.Schemas["contact"].AnyOf) != 2 || len(doc.Components.Schemas["contact"].Properties) != 2 {
		t.Fatal("schema transform lost inferred properties or composition")
	}
	before, _ := g.JSON()
	retained.AnyOf[0].Required[0] = "changed"
	doc.Components.Schemas["contact"].AnyOf[0].Required[0] = "changed"
	after, err := g.JSON()
	if err != nil || string(before) != string(after) {
		t.Fatal("transformed schemas were aliased")
	}
	broken := true
	g = openapi.MustNew("t", "1", openapi.WithSchemaTransform[contact](func(schema *openapi.Schema) error {
		if broken {
			return errors.New("cannot describe contact")
		}
		schema.Description = "Contact"
		return nil
	}))
	if err := g.Add[request]("POST", "/contacts/{id}", openapi.WithOperationID("updateContact"), openapi.WithResponse[contact](200)); err == nil {
		t.Fatal("transform failure ignored")
	}
	if len(g.Document().Paths) != 0 || len(g.Document().Components.Schemas) != 0 {
		t.Fatal("transform failure polluted state")
	}
	broken = false
	if err := g.Add[request]("POST", "/contacts/{id}", openapi.WithOperationID("updateContact"), openapi.WithResponse[contact](200)); err != nil {
		t.Fatal(err)
	}
	if _, present := g.Document().Components.Schemas["contact"]; !present {
		t.Fatal("failed transform consumed component name")
	}
}

func TestSchemaOverrideAndJSONNullComposition(t *testing.T) {
	type money struct{ Value string }
	type request struct {
		Total money `json:"total" openapi:"example='12.5'"`
	}
	g := openapi.MustNew("t", "1", openapi.WithSchema[money](&openapi.Schema{Type: "number"}),
		openapi.WithSchemaTransform[money](func(*openapi.Schema) error { return errors.New("override must win") }))
	if err := g.Add[request]("POST", "/totals", openapi.WithResponse[money](200)); err != nil {
		t.Fatal(err)
	}
	if g.Document().Paths["/totals"]["post"].RequestBody.Content["application/json"].Schema.Properties["total"].Type != "number" {
		t.Fatal("custom wire type was not overridden")
	}
	type empty struct{}
	nullable := &openapi.Schema{AnyOf: []*openapi.Schema{{Type: "string"}, {Type: "null"}}, Example: jsontext.Value("null"), Default: jsontext.Value("null")}
	g = openapi.MustNew("t", "1", openapi.WithSchema[empty](nullable))
	if err := g.Add[empty]("POST", "/nullable", openapi.RequestRequired(), openapi.WithRequestExample(nil), openapi.WithResponse[empty](200)); err != nil {
		t.Fatal(err)
	}
	encoded, err := g.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"example": null`) || !strings.Contains(string(encoded), `"default": null`) || !g.Document().Paths["/nullable"]["post"].RequestBody.Required {
		t.Fatalf("null metadata or explicit body schema missing: %s", encoded)
	}
}

func TestGenericComponentNamesUseOpenAPICharacters(t *testing.T) {
	type response[T any] struct {
		Data T `json:"data"`
	}
	g := openapi.MustNew("t", "1")
	if err := g.Add[openapi.NoBody]("GET", "/result", openapi.WithResponse[response[any]](200)); err != nil {
		t.Fatal(err)
	}
	valid := regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
	for name := range g.Document().Components.Schemas {
		if !valid.MatchString(name) {
			t.Fatalf("invalid component name %q", name)
		}
	}
}

func TestSchemaTransformScopeAndFrequency(t *testing.T) {
	if _, err := openapi.New("t", "1", openapi.WithSchemaTransform[string](func(*openapi.Schema) error { return nil })); !errors.Is(err, openapi.ErrInvalidOption) {
		t.Fatalf("builtin transform accepted: %v", err)
	}
	if _, err := openapi.New("t", "1", openapi.WithSchemaTransform[struct{}](func(*openapi.Schema) error { return nil })); !errors.Is(err, openapi.ErrInvalidOption) {
		t.Fatalf("anonymous transform accepted: %v", err)
	}
	type label string
	type request struct {
		A     label  `json:"a"`
		B     label  `json:"b"`
		C     label  `json:"c"`
		Plain string `json:"plain"`
	}
	calls := 0
	g := openapi.MustNew("t", "1", openapi.WithSchemaTransform[label](func(schema *openapi.Schema) error {
		calls++
		schema.Description = "Label"
		return nil
	}))
	if err := g.Add[request]("POST", "/labels", openapi.WithResponse[request](200)); err != nil {
		t.Fatal(err)
	}
	if calls != 6 {
		t.Fatalf("named scalar transform calls=%d, want 6 per-use calls", calls)
	}
	fields := g.Document().Paths["/labels"]["post"].RequestBody.Content["application/json"].Schema.Properties
	if fields["a"].Description != "Label" || fields["plain"].Description != "" {
		t.Fatal("named transform affected a builtin string")
	}
}
