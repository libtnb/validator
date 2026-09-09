package openapi_test

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/libtnb/validator/contrib/openapi"
)

func TestOperationMetadataAndAuthentication(t *testing.T) {
	type createProduct struct {
		Name string `json:"name" validate:"required" openapi:"description='Product name',example='Notebook'"`
	}
	type product struct {
		ID int `json:"id" openapi:"description='Product ID',example='42'"`
	}
	g := openapi.MustNew("Catalog", "1", openapi.WithInfoDescription("Product catalog"),
		openapi.WithServer("https://api.example.com", "Production"),
		openapi.WithDefaultSecurity(openapi.SecurityRequirement{"apiKey"}),
		openapi.WithSecurityScheme("apiKey", openapi.APIKeyScheme("X-API-Key", openapi.HeaderLocation)),
		openapi.WithSecurityScheme("bearer", openapi.HTTPScheme("bearer", "JWT")),
	)
	if err := g.Add[createProduct](http.MethodPost, "/products",
		openapi.WithOperationID("createProduct"), openapi.WithSummary("Create product"), openapi.WithDescription("Add a product."),
		openapi.Deprecated(), openapi.WithSecurity(openapi.SecurityRequirement{"apiKey", "bearer"}, openapi.SecurityRequirement{"bearer"}),
		openapi.WithRequestDescription("Product details"), openapi.RequestRequired(), openapi.WithRequestExample(map[string]any{"name": "Notebook"}),
		openapi.WithParameter(openapi.Parameter{Name: "X-Request-Time", In: "header", Required: true, Description: "Request timestamp",
			Schema: &openapi.Schema{Type: "integer"}, Example: jsontext.Value("1700000000")}),
		openapi.WithResponse[product](http.StatusCreated, openapi.ResponseDescription("Product created"), openapi.ResponseExample(product{ID: 42})),
		openapi.WithResponse[openapi.NoBody](http.StatusTooManyRequests, openapi.ResponseHeader("Retry-After", openapi.Header{
			Description: "Seconds before retrying", Schema: &openapi.Schema{Type: "integer"}, Example: jsontext.Value("1")})),
	); err != nil {
		t.Fatal(err)
	}
	if err := g.Add[openapi.NoBody](http.MethodGet, "/health", openapi.WithOperationID("health"), openapi.WithoutSecurity(), openapi.WithResponse[openapi.NoBody](200)); err != nil {
		t.Fatal(err)
	}
	if err := g.Add[openapi.NoBody](http.MethodGet, "/products", openapi.WithOperationID("listProducts"), openapi.WithResponse[[]product](200)); err != nil {
		t.Fatal(err)
	}
	doc := g.Document()
	op := doc.Paths["/products"]["post"]
	if doc.Info.Description != "Product catalog" || len(doc.Servers) != 1 || len(doc.Security) != 1 || len(doc.Components.SecuritySchemes) != 2 {
		t.Fatalf("document metadata missing: %+v", doc)
	}
	if op.OperationID != "createProduct" || op.Description != "Add a product." || !op.Deprecated || len(op.Security) != 2 || len(op.Security[0]) != 2 {
		t.Fatalf("operation metadata missing: %+v", op)
	}
	if op.RequestBody.Description != "Product details" || !op.RequestBody.Required || string(op.RequestBody.Content["application/json"].Example) != `{"name":"Notebook"}` {
		t.Fatalf("request metadata missing: %+v", op.RequestBody)
	}
	if len(op.Parameters) != 1 || op.Parameters[0].In != "header" || string(op.Parameters[0].Example) != "1700000000" {
		t.Fatalf("header parameter missing: %+v", op.Parameters)
	}
	if string(op.Responses["201"].Content["application/json"].Example) != `{"id":42}` || op.Responses["429"].Headers["Retry-After"].Description != "Seconds before retrying" {
		t.Fatal("response metadata missing")
	}
	encoded, err := g.JSON()
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Security []map[string]json.RawMessage                     `json:"security"`
		Paths    map[string]map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	if string(wire.Security[0]["apiKey"]) != "[]" || string(wire.Paths["/health"]["get"]["security"]) != "[]" {
		t.Fatalf("empty security or scopes were lost: %s", encoded)
	}
	if _, present := wire.Paths["/products"]["get"]["security"]; present {
		t.Fatal("inherited security must be omitted, not disabled")
	}
}

func TestResponseExamplesKeepExplicitZeroValues(t *testing.T) {
	for _, test := range []struct {
		name  string
		value any
		want  string
	}{
		{"null", nil, "null"}, {"false", false, "false"}, {"zero", 0, "0"},
		{"empty string", "", `""`}, {"empty array", []string{}, "[]"}, {"empty object", map[string]any{}, "{}"},
		{"nested null", map[string]any{"data": nil}, `{"data":null}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			g := openapi.MustNew("t", "1")
			if err := g.Add[openapi.NoBody]("GET", "/example", openapi.WithResponse[any](200, openapi.ResponseExample(test.value))); err != nil {
				t.Fatal(err)
			}
			blob, err := g.JSON()
			if err != nil {
				t.Fatal(err)
			}
			var document struct {
				Paths map[string]map[string]struct {
					Responses map[string]struct {
						Content map[string]struct {
							Example json.RawMessage `json:"example"`
						} `json:"content"`
					} `json:"responses"`
				} `json:"paths"`
			}
			if err := json.Unmarshal(blob, &document); err != nil {
				t.Fatal(err)
			}
			got := document.Paths["/example"]["get"].Responses["200"].Content["application/json"].Example
			var compact bytes.Buffer
			if err := json.Compact(&compact, got); err != nil {
				t.Fatal(err)
			}
			if compact.String() != test.want {
				t.Fatalf("example = %s, want %s", got, test.want)
			}
		})
	}
}

func TestMetadataSnapshotsAreIsolated(t *testing.T) {
	type request struct {
		Value string `json:"value"`
	}
	example := map[string]any{"items": []any{map[string]any{"value": "original"}}}
	requestExample, responseExample := openapi.WithRequestExample(example), openapi.ResponseExample(example)
	example["items"].([]any)[0].(map[string]any)["value"] = "changed"
	minimum := 1.0
	parameter := openapi.Parameter{Name: "X-Count", In: "header", Schema: &openapi.Schema{Type: "number", Minimum: &minimum}, Example: jsontext.Value("2")}
	parameterOption := openapi.WithParameter(parameter)
	minimum = 99
	parameter.Example[0] = '9'
	requirement := openapi.SecurityRequirement{"key"}
	securityOption := openapi.WithSecurity(requirement)
	requirement[0] = "missing"
	g := openapi.MustNew("t", "1", openapi.WithSecurityScheme("key", openapi.APIKeyScheme("X-Key", openapi.HeaderLocation)))
	for _, path := range []string{"/first", "/second"} {
		if err := g.Add[request]("POST", path, requestExample, parameterOption, securityOption, openapi.WithResponse[any](200, responseExample)); err != nil {
			t.Fatal(err)
		}
	}
	before, err := g.JSON()
	if err != nil {
		t.Fatal(err)
	}
	doc := g.Document()
	op := doc.Paths["/first"]["post"]
	if *op.Parameters[0].Schema.Minimum != 1 || string(op.Parameters[0].Example) != "2" || strings.Contains(string(op.RequestBody.Content["application/json"].Example), "changed") {
		t.Fatal("caller-owned metadata changed the operation")
	}
	op.RequestBody.Content["application/json"].Example[0] = 'x'
	op.Responses["200"].Content["application/json"].Example[0] = 'x'
	*op.Parameters[0].Schema.Minimum = 123
	op.Security[0][0] = "changed"
	doc.Components.SecuritySchemes["key"].Description = "changed"
	after, err := g.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("Document leaked mutable metadata")
	}
}

func TestInvalidMetadataDoesNotCommitOperations(t *testing.T) {
	type request struct {
		Value string `json:"value"`
	}
	g := openapi.MustNew("t", "1", openapi.WithSecurityScheme("key", openapi.APIKeyScheme("X-Key", openapi.HeaderLocation)))
	if err := g.Add[openapi.NoBody]("GET", "/existing", openapi.WithOperationID("existing"), openapi.WithResponse[any](200)); err != nil {
		t.Fatal(err)
	}
	before, _ := g.JSON()
	for _, test := range []struct {
		name    string
		options []openapi.OperationOption
	}{
		{"empty ID", []openapi.OperationOption{openapi.WithOperationID(" ")}},
		{"duplicate ID", []openapi.OperationOption{openapi.WithOperationID("existing")}},
		{"unknown scheme", []openapi.OperationOption{openapi.WithSecurity(openapi.SecurityRequirement{"missing"})}},
		{"empty requirement", []openapi.OperationOption{openapi.WithSecurity(nil)}},
		{"invalid example", []openapi.OperationOption{openapi.WithRequestExample(make(chan int))}},
		{"missing path placeholder", []openapi.OperationOption{openapi.WithParameter(openapi.Parameter{Name: "id", In: "path", Required: true, Schema: &openapi.Schema{Type: "string"}})}},
		{"optional path", []openapi.OperationOption{openapi.WithParameter(openapi.Parameter{Name: "id", In: "path", Schema: &openapi.Schema{Type: "string"}})}},
		{"reserved header", []openapi.OperationOption{openapi.WithParameter(openapi.Parameter{Name: "Authorization", In: "header", Schema: &openapi.Schema{Type: "string"}})}},
		{"duplicate header", []openapi.OperationOption{
			openapi.WithParameter(openapi.Parameter{Name: "X-Key", In: "header", Schema: &openapi.Schema{Type: "string"}}),
			openapi.WithParameter(openapi.Parameter{Name: "x-key", In: "header", Schema: &openapi.Schema{Type: "string"}})}},
		{"NoBody with example", []openapi.OperationOption{openapi.WithResponse[openapi.NoBody](204, openapi.ResponseExample(nil))}},
		{"invalid response example", []openapi.OperationOption{openapi.WithResponse[any](201, openapi.ResponseExample(make(chan int)))}},
		{"duplicate response header", []openapi.OperationOption{openapi.WithResponse[any](201,
			openapi.ResponseHeader("X-Count", openapi.Header{Schema: &openapi.Schema{Type: "integer"}}),
			openapi.ResponseHeader("x-count", openapi.Header{Schema: &openapi.Schema{Type: "integer"}}))}},
	} {
		t.Run(test.name, func(t *testing.T) {
			opts := append([]openapi.OperationOption{openapi.WithResponse[any](200)}, test.options...)
			if err := g.Add[request]("POST", "/invalid", opts...); err == nil {
				t.Fatal("invalid metadata accepted")
			}
			after, err := g.JSON()
			if err != nil || string(after) != string(before) {
				t.Fatalf("failed Add changed state: %v", err)
			}
		})
	}
	if err := g.Add[openapi.NoBody]("GET", "/no-body", openapi.WithRequestExample(nil), openapi.WithResponse[any](200)); !errors.Is(err, openapi.ErrInvalidOperation) {
		t.Fatalf("request example without body: %v", err)
	}
}

func TestExplicitParameterReplacesInference(t *testing.T) {
	type request struct {
		ID    string `uri:"id"`
		Query string `query:"q"`
	}
	g := openapi.MustNew("t", "1")
	if err := g.Add[request]("GET", "/products/{id}",
		openapi.WithParameter(openapi.Parameter{Name: "q", In: "query", Required: true, Description: "Search term", Schema: &openapi.Schema{Type: "string"}}),
		openapi.WithParameter(openapi.Parameter{Name: "session", In: "cookie", Schema: &openapi.Schema{Type: "string"}}),
		openapi.WithResponse[any](200)); err != nil {
		t.Fatal(err)
	}
	parameters := g.Document().Paths["/products/{id}"]["get"].Parameters
	if len(parameters) != 3 || parameters[1].Description != "Search term" || !parameters[1].Required || parameters[2].In != "cookie" {
		t.Fatalf("parameters were not replaced/added: %+v", parameters)
	}
}

func TestUnsetMetadataBooleansAreOmitted(t *testing.T) {
	type request struct {
		ID   string `uri:"id"`
		Name string `json:"name"`
	}
	g := openapi.MustNew("t", "1")
	if err := g.Add[request]("POST", "/products/{id}", openapi.WithResponse[any](200,
		openapi.ResponseHeader("X-Count", openapi.Header{Schema: &openapi.Schema{Type: "integer"}}))); err != nil {
		t.Fatal(err)
	}
	encoded, err := g.JSON()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"deprecated", "readOnly", "writeOnly"} {
		if strings.Contains(string(encoded), `"`+key+`": false`) {
			t.Errorf("zero %s was serialized", key)
		}
	}
	if strings.Contains(string(encoded), `"required": false`) {
		t.Error("unset header required was serialized")
	}
}

func TestDocumentationIgnoresUnrelatedTags(t *testing.T) {
	type settings struct {
		Timeout int `json:"timeout" default:"5s" description:"configuration description" example:"not JSON" deprecated:"not boolean"`
	}
	g := openapi.MustNew("t", "1")
	if err := g.Add[settings]("POST", "/settings", openapi.WithResponse[settings](200)); err != nil {
		t.Fatal(err)
	}
	field := g.Document().Paths["/settings"]["post"].RequestBody.Content["application/json"].Schema.Properties["timeout"]
	if field.Description != "" || field.Example != nil || field.Default != nil || field.Deprecated {
		t.Fatal("unrelated struct tags changed OpenAPI metadata")
	}
}

func TestAuthenticationRequiresExplicitIntent(t *testing.T) {
	// The first argument cannot disappear through an empty variadic expansion.
	type protectedSecurityOption func(openapi.SecurityRequirement, ...openapi.SecurityRequirement) openapi.OperationOption
	var _ protectedSecurityOption = openapi.WithSecurity
	g := openapi.MustNew("t", "1", openapi.WithSecurityScheme("key", openapi.APIKeyScheme("X-Key", openapi.HeaderLocation)),
		openapi.WithDefaultSecurity(openapi.SecurityRequirement{"key"}))
	for _, requirement := range []openapi.SecurityRequirement{nil, {}, {"key", "key"}} {
		if err := g.Add[openapi.NoBody]("GET", "/bad", openapi.WithSecurity(requirement), openapi.WithResponse[any](200)); !errors.Is(err, openapi.ErrInvalidOption) {
			t.Fatalf("invalid requirement %v was accepted: %v", requirement, err)
		}
	}
	if len(g.Document().Paths) != 0 {
		t.Fatal("invalid security created a public operation")
	}
	if err := g.Add[openapi.NoBody]("GET", "/public", openapi.WithoutSecurity(), openapi.WithResponse[any](200)); err != nil {
		t.Fatal(err)
	}
	security := g.Document().Paths["/public"]["get"].Security
	if security == nil || len(security) != 0 {
		t.Fatal("explicit public security was lost")
	}
}

func TestSecuritySchemeConstructors(t *testing.T) {
	for _, test := range []struct {
		name   string
		scheme openapi.SecurityScheme
		valid  bool
	}{
		{"header", openapi.APIKeyScheme("X-Key", openapi.HeaderLocation), true},
		{"query", openapi.APIKeyScheme("key", openapi.QueryLocation), true},
		{"cookie", openapi.APIKeyScheme("session", openapi.CookieLocation), true},
		{"bearer", openapi.HTTPScheme("bearer", "JWT"), true},
		{"basic", openapi.HTTPScheme("basic", ""), true},
		{"zero scheme", openapi.SecurityScheme{}, false},
		{"blank key", openapi.APIKeyScheme(" ", openapi.HeaderLocation), false},
		{"invalid key header", openapi.APIKeyScheme("X\nKey", openapi.HeaderLocation), false},
		{"invalid location", openapi.APIKeyScheme("key", "body"), false},
		{"empty HTTP scheme", openapi.HTTPScheme("", ""), false},
		{"invalid bearer format", openapi.HTTPScheme("basic", "JWT"), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := openapi.New("t", "1", openapi.WithSecurityScheme("scheme", test.scheme))
			if (err == nil) != test.valid {
				t.Fatalf("valid=%v, error=%v", test.valid, err)
			}
		})
	}
}

func TestRequestPresenceOptions(t *testing.T) {
	type request struct {
		Name string `json:"name" validate:"required"`
	}
	g := openapi.MustNew("t", "1")
	if err := g.Add[request]("POST", "/optional", openapi.RequestOptional(), openapi.WithResponse[any](200)); err != nil {
		t.Fatal(err)
	}
	body := g.Document().Paths["/optional"]["post"].RequestBody
	if body.Required || len(body.Content["application/json"].Schema.Required) != 1 {
		t.Fatal("body optionality changed field requirements")
	}
}
