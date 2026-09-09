// Package openapi generates OpenAPI 3.1 documents from Go request and
// response types, translating validate tags into JSON Schema constraints
// (min:3 on a string becomes minLength, in:a,b becomes enum, required
// populates the required list). Rules without a JSON Schema counterpart are
// skipped rather than approximated. A Generator accumulates operations and
// renders a Document or its JSON; DocsHTML serves a Scalar page for it.
package openapi

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/libtnb/validator"
)

// Errors returned for invalid generator configuration and operations; they
// are wrapped, so match them with errors.Is.
var (
	// ErrInvalidOption reports nil options or invalid option arguments, including
	// empty required text, nil schemas or invalid transforms, unsupported authentication,
	// undefined or empty security requirements, malformed examples, duplicate or
	// forbidden headers/parameters, and optional explicit path parameters.
	ErrInvalidOption = errors.New("openapi: invalid option")
	// ErrInvalidOperation reports an unusable Add call: an unknown method, a
	// relative path or one with a query or fragment, no response, a duplicate
	// response code or operation ID, a status outside 100..599, a missing explicit
	// path placeholder, or body metadata/examples on an operation without content.
	ErrInvalidOperation = errors.New("openapi: invalid operation")
	// ErrOperationExists reports an Add for a method and path already
	// registered.
	ErrOperationExists = errors.New("openapi: operation already exists")
)

// NoBody is the type argument for an operation without a JSON request body
// or for a response without content, such as 204.
type NoBody struct{}

var noBodyType = reflect.TypeFor[NoBody]()

// Generator accumulates operations and the component schemas they reference.
// Schema names are allocated on first use and kept stable; distinct types
// that flatten to the same name get numeric suffixes. It is not safe for
// concurrent use.
type Generator struct {
	doc          *Document
	v            *validator.Validator
	named        map[reflect.Type]string
	owner        map[string]reflect.Type
	override     map[reflect.Type]*Schema
	rules        map[reflect.Type]map[string]validator.FieldRules
	transforms   map[reflect.Type]func(*Schema) error
	operationIDs map[string]string
}

// Option configures a Generator during New; the first error aborts
// construction.
type Option func(*Generator) error

// WithValidator selects the Validator whose tag name, naming function and
// rule registry are used to inspect validate tags; the default is
// validator.Default. A nil v is ErrInvalidOption.
func WithValidator(v *validator.Validator) Option {
	return func(g *Generator) error {
		if v == nil {
			return fmt.Errorf("%w: validator is nil", ErrInvalidOption)
		}
		g.v = v
		return nil
	}
}

// New constructs a Generator for an API with the given title and version.
// Returns ErrInvalidOption when either is blank or an option fails.
func New(title, version string, opts ...Option) (*Generator, error) {
	if strings.TrimSpace(title) == "" {
		return nil, fmt.Errorf("%w: title is empty", ErrInvalidOption)
	}
	if strings.TrimSpace(version) == "" {
		return nil, fmt.Errorf("%w: version is empty", ErrInvalidOption)
	}
	g := &Generator{
		doc: &Document{
			OpenAPI: "3.1.0",
			Info:    Info{Title: title, Version: version},
			Paths:   map[string]PathItem{},
			Components: &Components{
				Schemas: map[string]*Schema{},
			},
		},
		v:            validator.Default(),
		named:        map[reflect.Type]string{},
		owner:        map[string]reflect.Type{},
		override:     map[reflect.Type]*Schema{},
		rules:        map[reflect.Type]map[string]validator.FieldRules{},
		transforms:   map[reflect.Type]func(*Schema) error{},
		operationIDs: map[string]string{},
	}
	for i, opt := range opts {
		if opt == nil {
			return nil, fmt.Errorf("%w: option %d is nil", ErrInvalidOption, i)
		}
		if err := opt(g); err != nil {
			return nil, err
		}
	}
	if err := validateSecurity(g.doc.Security, g.doc.Components.SecuritySchemes); err != nil {
		return nil, err
	}
	return g, nil
}

// MustNew is New with panic-on-error semantics.
func MustNew(title, version string, opts ...Option) *Generator {
	g, err := New(title, version, opts...)
	if err != nil {
		panic(err)
	}
	return g
}

// WithSchema replaces the schema inferred for T (pointer layers ignored)
// wherever T appears, for types whose wire format reflection cannot see. The
// schema is deep-copied. A nil schema or T being NoBody is ErrInvalidOption.
func WithSchema[T any](schema *Schema) Option {
	return func(g *Generator) error {
		if schema == nil {
			return fmt.Errorf("%w: schema is nil", ErrInvalidOption)
		}
		t := derefType(reflect.TypeFor[T]())
		if t == noBodyType {
			return fmt.Errorf("%w: NoBody cannot have a schema", ErrInvalidOption)
		}
		g.override[t] = cloneSchema(schema)
		return nil
	}
}

type operationConfig struct {
	operationID        string
	description        string
	deprecated         bool
	security           []SecurityRequirement
	parameters         []Parameter
	requestDescription *string
	requestRequired    *bool
	requestExample     jsontext.Value
	summary            string
	tags               []string
	responses          []responseConfig
}

type responseConfig struct {
	code        string
	description string
	body        reflect.Type
	example     jsontext.Value
	headers     map[string]*Header
}

// OperationOption configures one Add call.
type OperationOption func(*operationConfig) error

// WithSummary sets the operation summary, trimmed of surrounding whitespace.
func WithSummary(summary string) OperationOption {
	return func(config *operationConfig) error {
		config.summary = strings.TrimSpace(summary)
		return nil
	}
}

// WithTags appends operation tags, trimmed; a blank tag is ErrInvalidOption.
func WithTags(tags ...string) OperationOption {
	return func(config *operationConfig) error {
		for i, tag := range tags {
			tag = strings.TrimSpace(tag)
			if tag == "" {
				return fmt.Errorf("%w: tag %d is empty", ErrInvalidOption, i)
			}
			config.tags = append(config.tags, tag)
		}
		return nil
	}
}

type responseOptions struct {
	description string
	example     jsontext.Value
	headers     map[string]*Header
}

// ResponseOption configures one WithResponse or WithDefaultResponse entry.
type ResponseOption func(*responseOptions) error

// ResponseDescription overrides the response description, which defaults to
// the HTTP status text ("Created") or "Response" for the default response. A
// blank description is ErrInvalidOption.
func ResponseDescription(description string) ResponseOption {
	return func(config *responseOptions) error {
		description = strings.TrimSpace(description)
		if description == "" {
			return fmt.Errorf("%w: response description is empty", ErrInvalidOption)
		}
		config.description = description
		return nil
	}
}

// WithResponse adds a response for an HTTP status whose JSON body is Body;
// use NoBody for a response without content. A status outside 100..599 or a
// code declared twice on one operation is ErrInvalidOperation at Add.
func WithResponse[Body any](status int, opts ...ResponseOption) OperationOption {
	return responseOption[Body](
		fmt.Sprintf("%d", status),
		status,
		opts,
	)
}

// WithDefaultResponse adds the OpenAPI "default" response, used for any
// status not listed explicitly; Body follows the WithResponse rules.
func WithDefaultResponse[Body any](opts ...ResponseOption) OperationOption {
	return responseOption[Body]("default", 0, opts)
}

// Add registers an operation for method and path. Request describes the
// input: fields tagged uri become path parameters, fields tagged query become
// query parameters (required when their rules say so), and for POST, PUT and
// PATCH the remaining json-visible fields form the request body; use NoBody
// for none. At least one WithResponse or WithDefaultResponse option is
// required. Generation is transactional: on error, paths, components and
// schema-name allocation are unchanged.
//
// Returns ErrInvalidOperation for a bad method, path or response set,
// ErrOperationExists when the method and path are already registered,
// ErrInvalidOption for invalid option arguments (including security references),
// and a wrapped contextual error when a type's validate/openapi tags or schema
// transform fail. Documentation tags do not constitute generator options.
func (g *Generator) Add[Request any](method, path string, opts ...OperationOption) error {
	method = strings.ToLower(strings.TrimSpace(method))
	path = strings.TrimSpace(path)
	validPath := strings.HasPrefix(path, "/") && !strings.ContainsAny(path, "?#")
	if !validMethod(method) || !validPath {
		return fmt.Errorf("%w: method and absolute path are required", ErrInvalidOperation)
	}
	if item, ok := g.doc.Paths[path]; ok && item[method] != nil {
		return fmt.Errorf("%w: %s %s", ErrOperationExists, method, path)
	}
	config := operationConfig{}
	for i, opt := range opts {
		if opt == nil {
			return fmt.Errorf("%w: operation option %d is nil", ErrInvalidOption, i)
		}
		if err := opt(&config); err != nil {
			return err
		}
	}
	if len(config.responses) == 0 {
		return fmt.Errorf("%w: at least one response is required", ErrInvalidOperation)
	}
	if config.operationID != "" {
		if existing, duplicate := g.operationIDs[config.operationID]; duplicate {
			return fmt.Errorf("%w: operation ID %q is already used by %s", ErrInvalidOperation, config.operationID, existing)
		}
	}
	if err := validateSecurity(config.security, g.doc.Components.SecuritySchemes); err != nil {
		return err
	}
	seenResponses := make(map[string]struct{}, len(config.responses))
	for _, response := range config.responses {
		if _, duplicate := seenResponses[response.code]; duplicate {
			return fmt.Errorf("%w: duplicate response %q", ErrInvalidOperation, response.code)
		}
		seenResponses[response.code] = struct{}{}
	}

	tx := g.transaction()
	operation := &Operation{
		OperationID: config.operationID, Description: config.description,
		Deprecated: config.deprecated, Security: cloneSecurity(config.security),
		Summary:   config.summary,
		Tags:      slices.Clone(config.tags),
		Responses: make(map[string]*Response, len(config.responses)),
	}
	requestType := derefType(reflect.TypeFor[Request]())
	if requestType != noBodyType {
		if err := tx.request(method, requestType, operation); err != nil {
			return fmt.Errorf("%s %s: %w", method, path, err)
		}
	}
	for _, parameter := range config.parameters {
		if parameter.In == "path" && !strings.Contains(path, "{"+parameter.Name+"}") {
			return fmt.Errorf("%w: path parameter %q has no matching placeholder", ErrInvalidOperation, parameter.Name)
		}
		index := slices.IndexFunc(operation.Parameters, func(existing *Parameter) bool {
			return parameterKey(*existing) == parameterKey(parameter)
		})
		copy := new(parameter)
		if index >= 0 {
			operation.Parameters[index] = copy
		} else {
			operation.Parameters = append(operation.Parameters, copy)
		}
	}
	if config.requestDescription != nil || config.requestRequired != nil || config.requestExample != nil {
		if operation.RequestBody == nil {
			return fmt.Errorf("%w: request metadata requires a JSON body", ErrInvalidOperation)
		}
		if config.requestDescription != nil {
			operation.RequestBody.Description = *config.requestDescription
		}
		if config.requestRequired != nil {
			operation.RequestBody.Required = *config.requestRequired
		}
		operation.RequestBody.Content["application/json"].Example = slices.Clone(config.requestExample)
	}
	for _, configured := range config.responses {
		response := &Response{Description: configured.description, Headers: cloneHeaders(configured.headers, make(map[*Schema]*Schema))}
		if configured.body == noBodyType && configured.example != nil {
			return fmt.Errorf("%w: response %s has no body for its example", ErrInvalidOperation, configured.code)
		}
		if configured.body != noBodyType {
			schema, err := tx.schemaOf(configured.body)
			if err != nil {
				return fmt.Errorf("%s %s response %s: %w", method, path, configured.code, err)
			}
			response.Content = map[string]*MediaType{
				"application/json": {Schema: schema, Example: slices.Clone(configured.example)},
			}
		}
		operation.Responses[configured.code] = response
	}
	item := maps.Clone(tx.doc.Paths[path])
	if item == nil {
		item = PathItem{}
	}
	tx.doc.Paths[path] = item
	item[method] = operation
	if config.operationID != "" {
		tx.operationIDs[config.operationID] = method + " " + path
	}
	g.commit(tx)
	return nil
}

// Document returns a deep copy of the document built so far, so callers can
// post-process it without affecting later Add calls.
func (g *Generator) Document() Document { return cloneDocument(*g.doc) }

// JSON renders the document as indented JSON with sorted map keys, so the
// output is byte-stable across runs and suitable for committing.
func (g *Generator) JSON() ([]byte, error) {
	return json.Marshal(
		g.doc,
		json.Deterministic(true),
		jsontext.WithIndent("  "),
	)
}

func (g *Generator) transaction() *Generator {
	doc := *g.doc
	doc.Paths = maps.Clone(g.doc.Paths)
	if g.doc.Components != nil {
		components := *g.doc.Components
		components.Schemas = maps.Clone(g.doc.Components.Schemas)
		doc.Components = &components
	}
	return &Generator{
		doc: &doc, v: g.v,
		named: maps.Clone(g.named), owner: maps.Clone(g.owner),
		override: maps.Clone(g.override), rules: maps.Clone(g.rules),
		transforms: maps.Clone(g.transforms), operationIDs: maps.Clone(g.operationIDs),
	}
}

func (g *Generator) commit(tx *Generator) {
	g.doc = tx.doc
	g.named = tx.named
	g.owner = tx.owner
	g.override = tx.override
	g.rules = tx.rules
	g.transforms = tx.transforms
	g.operationIDs = tx.operationIDs
}

func (g *Generator) request(method string, t reflect.Type, operation *Operation) error {
	if t.Kind() != reflect.Struct {
		return fmt.Errorf("request type must be a struct, got %s", t)
	}
	rules, err := g.rulesFor(t)
	if err != nil {
		return err
	}
	hasBody := method == strings.ToLower(http.MethodPost) ||
		method == strings.ToLower(http.MethodPut) ||
		method == strings.ToLower(http.MethodPatch)
	body := &Schema{Type: "object", Properties: map[string]*Schema{}}
	for _, field := range jsonFields(t, nil, map[reflect.Type]bool{}) {
		fieldRules := rules[indexKey(field.index)]
		if name, _, _ := strings.Cut(field.Tag.Get("uri"), ","); name != "" && name != "-" {
			schema, err := g.schemaOf(field.Type)
			if err != nil {
				return err
			}
			applyRules(schema, fieldRules.Rules)
			if err := applyFieldDocumentation(schema, field.StructField); err != nil {
				return err
			}
			operation.Parameters = append(operation.Parameters, &Parameter{
				Name: name, In: "path", Required: true, Schema: schema,
				Description: schema.Description, Deprecated: schema.Deprecated, Example: slices.Clone(schema.Example),
			})
			schema.Description, schema.Example, schema.Deprecated = "", nil, false
			continue
		}
		if name, _, _ := strings.Cut(field.Tag.Get("query"), ","); name != "" && name != "-" {
			schema, err := g.schemaOf(field.Type)
			if err != nil {
				return err
			}
			required := applyRules(schema, fieldRules.Rules)
			applyElementRules(schema, fieldRules.Element)
			if err := applyFieldDocumentation(schema, field.StructField); err != nil {
				return err
			}
			operation.Parameters = append(operation.Parameters, &Parameter{
				Name: name, In: "query", Required: required, Schema: schema,
				Description: schema.Description, Deprecated: schema.Deprecated, Example: slices.Clone(schema.Example),
			})
			schema.Description, schema.Example, schema.Deprecated = "", nil, false
			continue
		}
		if !hasBody || field.name == "" {
			continue
		}
		if _, exists := body.Properties[field.name]; exists {
			continue
		}
		property, err := g.schemaOf(field.Type)
		if err != nil {
			return err
		}
		if applyRules(property, fieldRules.Rules) {
			body.Required = append(body.Required, field.name)
		}
		applyElementRules(property, fieldRules.Element)
		if err := applyFieldDocumentation(property, field.StructField); err != nil {
			return err
		}
		body.Properties[field.name] = property
	}
	if hasBody && (len(body.Properties) > 0 || g.override[t] != nil || g.transforms[t] != nil) {
		if override, ok := g.override[t]; ok {
			body = cloneSchema(override)
		} else {
			body, err = g.transformSchema(t, body)
			if err != nil {
				return err
			}
		}
		operation.RequestBody = &RequestBody{
			Required: len(body.Required) > 0,
			Content:  map[string]*MediaType{"application/json": {Schema: body}},
		}
	}
	return nil
}

func (g *Generator) rulesFor(t reflect.Type) (map[string]validator.FieldRules, error) {
	if cached, ok := g.rules[t]; ok {
		return cached, nil
	}
	fields, err := g.v.DescribeType(t)
	if err == nil {
		err = g.v.CheckType(t)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: invalid validate tags: %w", t, err)
	}
	out := make(map[string]validator.FieldRules, len(fields))
	for _, field := range fields {
		out[indexKey(field.Index)] = field
	}
	g.rules[t] = out
	return out, nil
}

func responseOption[Body any](code string, status int, opts []ResponseOption) OperationOption {
	return func(operation *operationConfig) error {
		if code != "default" && (status < 100 || status > 599) {
			return fmt.Errorf("%w: invalid response status %d", ErrInvalidOperation, status)
		}
		config := responseOptions{}
		for i, opt := range opts {
			if opt == nil {
				return fmt.Errorf("%w: response option %d is nil", ErrInvalidOption, i)
			}
			if err := opt(&config); err != nil {
				return err
			}
		}
		if config.description == "" {
			config.description = http.StatusText(status)
			if config.description == "" {
				config.description = "Response"
			}
		}
		operation.responses = append(operation.responses, responseConfig{
			code:        code,
			description: config.description,
			body:        derefType(reflect.TypeFor[Body]()),
			example:     slices.Clone(config.example),
			headers:     cloneHeaders(config.headers, make(map[*Schema]*Schema)),
		})
		return nil
	}
}

func validMethod(method string) bool {
	switch method {
	case "get", "put", "post", "delete", "options", "head", "patch", "trace":
		return true
	default:
		return false
	}
}

func indexKey(index []int) string { return fmt.Sprint(index) }
