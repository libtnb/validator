package openapi

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
)

// WithServer appends an API base URL. Relative URLs are allowed by OpenAPI.
func WithServer(url, description string) Option {
	return func(g *Generator) error {
		if strings.TrimSpace(url) == "" {
			return fmt.Errorf("%w: server URL is empty", ErrInvalidOption)
		}
		g.doc.Servers = append(g.doc.Servers, Server{URL: url, Description: description})
		return nil
	}
}

// WithInfoDescription sets the API's overall description.
func WithInfoDescription(description string) Option {
	return func(g *Generator) error {
		g.doc.Info.Description = description
		return nil
	}
}

// APIKeyScheme describes an API key passed in a header, query, or cookie.
// WithSecurityScheme validates the name and location when registering it.
func APIKeyScheme(name string, location APIKeyLocation) SecurityScheme {
	return SecurityScheme{kind: "apiKey", name: name, location: location}
}

// HTTPScheme describes HTTP authentication, such as basic or bearer. The bearer
// format is optional and is valid only for the bearer scheme.
func HTTPScheme(scheme, bearerFormat string) SecurityScheme {
	return SecurityScheme{kind: "http", httpScheme: scheme, bearerFormat: bearerFormat}
}

// WithSecurityScheme registers API key or HTTP authentication by name. Duplicate
// names and incomplete schemes are errors. Requirement references are checked
// after New's options have all been applied, so option order does not matter.
func WithSecurityScheme(name string, scheme SecurityScheme) Option {
	return func(g *Generator) error {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("%w: security scheme name is empty", ErrInvalidOption)
		}
		switch scheme.kind {
		case "apiKey":
			if strings.TrimSpace(scheme.name) == "" || (scheme.location != HeaderLocation && scheme.location != QueryLocation && scheme.location != CookieLocation) ||
				scheme.location == HeaderLocation && !validHeaderName(scheme.name) {
				return fmt.Errorf("%w: apiKey requires a name and header, query, or cookie location", ErrInvalidOption)
			}
		case "http":
			if !validHeaderName(scheme.httpScheme) || scheme.bearerFormat != "" && !strings.EqualFold(scheme.httpScheme, "bearer") {
				return fmt.Errorf("%w: invalid HTTP authentication scheme or bearer format", ErrInvalidOption)
			}
		default:
			return fmt.Errorf("%w: create a scheme with APIKeyScheme or HTTPScheme", ErrInvalidOption)
		}
		if g.doc.Components.SecuritySchemes == nil {
			g.doc.Components.SecuritySchemes = make(map[string]*SecurityScheme)
		}
		if _, exists := g.doc.Components.SecuritySchemes[name]; exists {
			return fmt.Errorf("%w: duplicate security scheme %q", ErrInvalidOption, name)
		}
		g.doc.Components.SecuritySchemes[name] = new(scheme)
		return nil
	}
}

// WithDefaultSecurity sets document-wide authentication requirements. Each
// requirement combines schemes with AND; separate requirements are alternatives.
func WithDefaultSecurity(first SecurityRequirement, alternatives ...SecurityRequirement) Option {
	security := cloneSecurity(append([]SecurityRequirement{first}, alternatives...))
	return func(g *Generator) error {
		g.doc.Security = cloneSecurity(security)
		return nil
	}
}

// WithOperationID sets a nonblank operation identifier. An ID must be unique
// within the document; it is not derived from a handler or URL.
func WithOperationID(id string) OperationOption {
	return func(config *operationConfig) error {
		if strings.TrimSpace(id) == "" {
			return fmt.Errorf("%w: operation ID is empty", ErrInvalidOption)
		}
		config.operationID = id
		return nil
	}
}

// WithDescription sets the operation's description.
func WithDescription(description string) OperationOption {
	return func(config *operationConfig) error {
		config.description = description
		return nil
	}
}

// Deprecated marks an operation as deprecated without removing it.
func Deprecated() OperationOption {
	return func(config *operationConfig) error {
		config.deprecated = true
		return nil
	}
}

// WithSecurity overrides document authentication for an operation. At least one
// nonempty requirement is mandatory; use WithoutSecurity for a public operation.
func WithSecurity(first SecurityRequirement, alternatives ...SecurityRequirement) OperationOption {
	security := cloneSecurity(append([]SecurityRequirement{first}, alternatives...))
	return func(config *operationConfig) error {
		config.security = cloneSecurity(security)
		return nil
	}
}

// WithoutSecurity explicitly makes an operation public in the document by
// emitting security: [], overriding any document-wide requirements.
func WithoutSecurity() OperationOption {
	return func(config *operationConfig) error {
		config.security = []SecurityRequirement{}
		return nil
	}
}

// WithParameter adds a typed parameter or replaces the inferred parameter with
// the same (in, name). Replacement is complete, including its schema and required
// flag. Path parameters must be required. Repeated explicit parameters are errors.
func WithParameter(parameter Parameter) OperationOption {
	parameter.Schema = cloneSchema(parameter.Schema)
	parameter.Example = slices.Clone(parameter.Example)
	return func(config *operationConfig) error {
		if err := validateParameter(parameter); err != nil {
			return err
		}
		for _, existing := range config.parameters {
			if parameterKey(existing) == parameterKey(parameter) {
				return fmt.Errorf("%w: duplicate parameter %s %q", ErrInvalidOption, parameter.In, parameter.Name)
			}
		}
		copy := parameter
		copy.Schema = cloneSchema(parameter.Schema)
		copy.Example = slices.Clone(parameter.Example)
		config.parameters = append(config.parameters, copy)
		return nil
	}
}

// WithRequestDescription describes the JSON request body. It is an error to use
// this option when the operation has no generated body.
func WithRequestDescription(description string) OperationOption {
	return func(config *operationConfig) error {
		config.requestDescription = &description
		return nil
	}
}

// WithRequestExample snapshots a JSON request example, including an explicit
// nil (JSON null). Invalid JSON values and operations without a body are errors.
func WithRequestExample(value any) OperationOption {
	example, err := encodeExample(value)
	return func(config *operationConfig) error {
		if err != nil {
			return err
		}
		config.requestExample = slices.Clone(example)
		return nil
	}
}

// RequestRequired marks the generated request body as required without changing
// property requirements or the server's runtime validation.
func RequestRequired() OperationOption {
	return func(config *operationConfig) error {
		config.requestRequired = new(true)
		return nil
	}
}

// RequestOptional allows omitting the generated request body, even when some of
// its properties are required if a body is supplied.
func RequestOptional() OperationOption {
	return func(config *operationConfig) error {
		config.requestRequired = new(false)
		return nil
	}
}

// ResponseExample snapshots the response's JSON example. Passing nil emits
// example: null; omitting this option emits no example. NoBody cannot have one.
func ResponseExample(value any) ResponseOption {
	example, err := encodeExample(value)
	return func(config *responseOptions) error {
		if err != nil {
			return err
		}
		config.example = slices.Clone(example)
		return nil
	}
}

// ResponseHeader documents a response header. Names are compared without case;
// repeated names are errors. Content-Type is described through response content.
func ResponseHeader(name string, header Header) ResponseOption {
	header.Schema = cloneSchema(header.Schema)
	header.Example = slices.Clone(header.Example)
	return func(config *responseOptions) error {
		if !validHeaderName(name) || strings.EqualFold(name, "Content-Type") || header.Schema == nil {
			return fmt.Errorf("%w: response header %q requires a valid name and schema", ErrInvalidOption, name)
		}
		if header.Example != nil && !header.Example.IsValid() {
			return fmt.Errorf("%w: response header %q has an invalid JSON example", ErrInvalidOption, name)
		}
		for existing := range config.headers {
			if strings.EqualFold(existing, name) {
				return fmt.Errorf("%w: duplicate response header %q", ErrInvalidOption, name)
			}
		}
		if config.headers == nil {
			config.headers = make(map[string]*Header)
		}
		copy := header
		copy.Schema = cloneSchema(header.Schema)
		copy.Example = slices.Clone(header.Example)
		config.headers[name] = &copy
		return nil
	}
}

// WithSchemaTransform changes a named Go type's inferred schema without
// replacing its generated fields. Built-in and anonymous types are rejected;
// use WithSchema for scalar wire formats. It runs each time a schema is inferred:
// once for a named struct component, per operation for a request body, and per
// occurrence for any inline named type or custom marshaler. It receives the
// inferred type schema before field-specific rules and tags are added. A struct
// schema already contains its children's rules and tags. A top-level request is
// transformed after its body fields have been generated,
// excluding path/query parameters. WithSchema takes precedence over transforms.
// The callback must not retain or mutate the schema after returning. Errors
// abort Add without committing any generated state.
func WithSchemaTransform[T any](transform func(*Schema) error) Option {
	return func(g *Generator) error {
		t := derefType(reflect.TypeFor[T]())
		if transform == nil || t == noBodyType || t.Name() == "" || t.PkgPath() == "" {
			return fmt.Errorf("%w: schema transform requires a function and a named Go type", ErrInvalidOption)
		}
		if _, exists := g.transforms[t]; exists {
			return fmt.Errorf("%w: duplicate schema transform for %s", ErrInvalidOption, t)
		}
		g.transforms[t] = transform
		return nil
	}
}

func encodeExample(value any) (jsontext.Value, error) {
	data, err := json.Marshal(value, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid JSON example: %w", ErrInvalidOption, err)
	}
	return data, nil
}

func validateSecurity(requirements []SecurityRequirement, schemes map[string]*SecurityScheme) error {
	for _, requirement := range requirements {
		if len(requirement) == 0 {
			return fmt.Errorf("%w: security requirement is empty; use WithoutSecurity for a public operation", ErrInvalidOption)
		}
		seen := make(map[string]bool, len(requirement))
		for _, name := range requirement {
			if schemes[name] == nil {
				return fmt.Errorf("%w: undefined security scheme %q", ErrInvalidOption, name)
			}
			if seen[name] {
				return fmt.Errorf("%w: duplicate security scheme %q in requirement", ErrInvalidOption, name)
			}
			seen[name] = true
		}
	}
	return nil
}

func validateParameter(parameter Parameter) error {
	if strings.TrimSpace(parameter.Name) == "" || parameter.Schema == nil {
		return fmt.Errorf("%w: parameter name and schema are required", ErrInvalidOption)
	}
	switch parameter.In {
	case "path":
		if !parameter.Required {
			return fmt.Errorf("%w: path parameter %q must be required", ErrInvalidOption, parameter.Name)
		}
	case "query", "cookie":
	case "header":
		if !validHeaderName(parameter.Name) {
			return fmt.Errorf("%w: invalid header parameter %q", ErrInvalidOption, parameter.Name)
		}
		switch http.CanonicalHeaderKey(parameter.Name) {
		case "Authorization", "Accept", "Content-Type":
			return fmt.Errorf("%w: header %q belongs in security or content, not parameters", ErrInvalidOption, parameter.Name)
		}
	default:
		return fmt.Errorf("%w: unsupported parameter location %q", ErrInvalidOption, parameter.In)
	}
	if parameter.Example != nil && !parameter.Example.IsValid() {
		return fmt.Errorf("%w: parameter %q has an invalid JSON example", ErrInvalidOption, parameter.Name)
	}
	return nil
}

func parameterKey(parameter Parameter) string {
	name := parameter.Name
	if parameter.In == "header" {
		name = strings.ToLower(name)
	}
	return parameter.In + ":" + name
}

func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for _, c := range name {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", c) {
			continue
		}
		return false
	}
	return true
}
