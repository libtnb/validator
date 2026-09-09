package openapi

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"maps"
	"slices"
)

// Document is the generated OpenAPI 3.1 document, the subset of the
// specification the Generator emits. It marshals with encoding/json.
type Document struct {
	OpenAPI    string                `json:"openapi"`
	Info       Info                  `json:"info"`
	Paths      map[string]PathItem   `json:"paths,omitempty"`
	Components *Components           `json:"components,omitempty"`
	Servers    []Server              `json:"servers,omitempty"`
	Security   []SecurityRequirement `json:"security,omitzero"`
}

// Info identifies the API by the title and version given to New.
type Info struct {
	Title       string `json:"title"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
}

// Server is a base URL at which the API is available.
type Server struct {
	URL         string `json:"url"`
	Description string `json:"description,omitempty"`
}

// SecurityRequirement combines named schemes with AND. Multiple requirements
// in a security array are alternatives (OR). Only supported, scope-free schemes
// can be required. WithSecurity rejects empty requirements.
type SecurityRequirement []string

// APIKeyLocation selects the input carrying an API key.
type APIKeyLocation string

const (
	HeaderLocation APIKeyLocation = "header"
	QueryLocation  APIKeyLocation = "query"
	CookieLocation APIKeyLocation = "cookie"
)

// SecurityScheme describes API key or HTTP authentication. The generator does
// not perform authentication; it documents the server's requirements.
type SecurityScheme struct {
	Description  string
	kind         string
	name         string
	location     APIKeyLocation
	httpScheme   string
	bearerFormat string
}

// MarshalJSON encodes supported scheme references using OpenAPI's empty scope arrays.
func (requirement SecurityRequirement) MarshalJSON() ([]byte, error) {
	schemes := make(map[string][]string, len(requirement))
	for _, name := range requirement {
		schemes[name] = []string{}
	}
	return json.Marshal(schemes, json.Deterministic(true))
}

// MarshalJSON renders a scheme created with APIKeyScheme or HTTPScheme.
func (scheme SecurityScheme) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Type         string         `json:"type"`
		Description  string         `json:"description,omitempty"`
		Name         string         `json:"name,omitempty"`
		In           APIKeyLocation `json:"in,omitempty"`
		Scheme       string         `json:"scheme,omitempty"`
		BearerFormat string         `json:"bearerFormat,omitempty"`
	}{scheme.kind, scheme.Description, scheme.name, scheme.location, scheme.httpScheme, scheme.bearerFormat})
}

// PathItem maps a lowercase HTTP method ("get", "post", ...) to its
// operation.
type PathItem map[string]*Operation

// Operation describes one HTTP operation: its parameters, optional request
// body and responses keyed by status code or "default".
type Operation struct {
	OperationID string `json:"operationId,omitempty"`
	Description string `json:"description,omitempty"`
	Deprecated  bool   `json:"deprecated,omitempty,omitzero"`
	// Nil inherits document security; a non-nil empty slice disables it.
	Security    []SecurityRequirement `json:"security,omitzero"`
	Summary     string                `json:"summary,omitempty,omitzero"`
	Tags        []string              `json:"tags,omitempty"`
	Parameters  []*Parameter          `json:"parameters,omitempty"`
	RequestBody *RequestBody          `json:"requestBody,omitempty"`
	Responses   map[string]*Response  `json:"responses"`
}

// Parameter describes an inferred uri/query input or an explicitly declared
// path, query, header, or cookie input. Path parameters are always required.
type Parameter struct {
	Name        string         `json:"name"`
	In          string         `json:"in"` // "path", "query", "header", or "cookie"
	Required    bool           `json:"required,omitempty,omitzero"`
	Schema      *Schema        `json:"schema,omitempty"`
	Description string         `json:"description,omitempty"`
	Deprecated  bool           `json:"deprecated,omitempty,omitzero"`
	Example     jsontext.Value `json:"example,omitzero"`
}

// RequestBody describes a JSON request body; Required is set when any body
// property is required.
type RequestBody struct {
	Description string                `json:"description,omitempty"`
	Required    bool                  `json:"required,omitempty,omitzero"`
	Content     map[string]*MediaType `json:"content"`
}

// MediaType associates a content type entry with its schema.
type MediaType struct {
	Schema *Schema `json:"schema,omitempty"`
	// Nil omits the example; jsontext.Value("null") emits an explicit JSON null.
	Example jsontext.Value `json:"example,omitzero"`
}

// Response describes one HTTP response; Content is nil for NoBody.
type Response struct {
	Description string                `json:"description"`
	Content     map[string]*MediaType `json:"content,omitempty"`
	Headers     map[string]*Header    `json:"headers,omitempty"`
}

// Header describes a response header, whose name is the key in Response.Headers.
type Header struct {
	Description string         `json:"description,omitempty"`
	Required    bool           `json:"required,omitempty,omitzero"`
	Schema      *Schema        `json:"schema,omitempty"`
	Example     jsontext.Value `json:"example,omitzero"`
}

// Components holds the named schemas referenced by $ref, one per named
// struct type reachable from the registered operations.
type Components struct {
	Schemas         map[string]*Schema         `json:"schemas,omitempty"`
	SecuritySchemes map[string]*SecurityScheme `json:"securitySchemes,omitempty"`
}

// Schema is the JSON Schema subset used for parameters, bodies and
// components. Numeric bounds are pointers so that zero is distinguishable
// from unset.
type Schema struct {
	Ref                  string             `json:"$ref,omitempty,omitzero"`
	Type                 string             `json:"type,omitempty,omitzero"`
	Format               string             `json:"format,omitempty,omitzero"`
	Description          string             `json:"description,omitempty,omitzero"`
	Example              jsontext.Value     `json:"example,omitzero"`
	Default              jsontext.Value     `json:"default,omitzero"`
	Const                jsontext.Value     `json:"const,omitzero"`
	Deprecated           bool               `json:"deprecated,omitempty,omitzero"`
	ReadOnly             bool               `json:"readOnly,omitempty,omitzero"`
	WriteOnly            bool               `json:"writeOnly,omitempty,omitzero"`
	AllOf                []*Schema          `json:"allOf,omitempty"`
	AnyOf                []*Schema          `json:"anyOf,omitempty"`
	OneOf                []*Schema          `json:"oneOf,omitempty"`
	Not                  *Schema            `json:"not,omitempty"`
	Properties           map[string]*Schema `json:"properties,omitempty"`
	Items                *Schema            `json:"items,omitempty"`
	AdditionalProperties *Schema            `json:"additionalProperties,omitempty"`
	Required             []string           `json:"required,omitempty"`
	Enum                 []any              `json:"enum,omitempty"`
	Pattern              string             `json:"pattern,omitempty,omitzero"`
	Minimum              *float64           `json:"minimum,omitempty"`
	Maximum              *float64           `json:"maximum,omitempty"`
	ExclusiveMinimum     *float64           `json:"exclusiveMinimum,omitempty"`
	ExclusiveMaximum     *float64           `json:"exclusiveMaximum,omitempty"`
	MinLength            *uint64            `json:"minLength,omitempty"`
	MaxLength            *uint64            `json:"maxLength,omitempty"`
	MinItems             *uint64            `json:"minItems,omitempty"`
	MaxItems             *uint64            `json:"maxItems,omitempty"`
	UniqueItems          bool               `json:"uniqueItems,omitempty,omitzero"`
	// ContentEncoding marks base64 payloads ([]byte fields), per JSON Schema 2020-12.
	ContentEncoding string `json:"contentEncoding,omitempty,omitzero"`
}

func cloneDocument(document Document) Document {
	clone := Document{OpenAPI: document.OpenAPI, Info: document.Info, Servers: slices.Clone(document.Servers), Security: cloneSecurity(document.Security)}
	seen := make(map[*Schema]*Schema)
	if document.Components != nil {
		clone.Components = &Components{Schemas: make(map[string]*Schema, len(document.Components.Schemas))}
		if document.Components.SecuritySchemes != nil {
			clone.Components.SecuritySchemes = make(map[string]*SecurityScheme, len(document.Components.SecuritySchemes))
			for name, scheme := range document.Components.SecuritySchemes {
				if scheme != nil {
					clone.Components.SecuritySchemes[name] = new(*scheme)
				}
			}
		}
		for name, schema := range document.Components.Schemas {
			clone.Components.Schemas[name] = cloneSchemaWith(schema, seen)
		}
	}
	if document.Paths != nil {
		clone.Paths = make(map[string]PathItem, len(document.Paths))
		for path, item := range document.Paths {
			itemClone := make(PathItem, len(item))
			for method, operation := range item {
				itemClone[method] = cloneOperation(operation, seen)
			}
			clone.Paths[path] = itemClone
		}
	}
	return clone
}

func cloneOperation(operation *Operation, seen map[*Schema]*Schema) *Operation {
	if operation == nil {
		return nil
	}
	clone := &Operation{
		OperationID: operation.OperationID, Description: operation.Description,
		Deprecated: operation.Deprecated, Security: cloneSecurity(operation.Security),
		Summary: operation.Summary,
		Tags:    slices.Clone(operation.Tags),
	}
	if operation.Parameters != nil {
		clone.Parameters = make([]*Parameter, len(operation.Parameters))
		for i, parameter := range operation.Parameters {
			if parameter == nil {
				continue
			}
			copy := *parameter
			copy.Example = slices.Clone(parameter.Example)
			copy.Schema = cloneSchemaWith(parameter.Schema, seen)
			clone.Parameters[i] = &copy
		}
	}
	if operation.RequestBody != nil {
		clone.RequestBody = &RequestBody{
			Description: operation.RequestBody.Description,
			Required:    operation.RequestBody.Required,
			Content:     cloneContent(operation.RequestBody.Content, seen),
		}
	}
	if operation.Responses != nil {
		clone.Responses = make(map[string]*Response, len(operation.Responses))
		for code, response := range operation.Responses {
			if response == nil {
				clone.Responses[code] = nil
				continue
			}
			clone.Responses[code] = &Response{
				Description: response.Description,
				Content:     cloneContent(response.Content, seen),
				Headers:     cloneHeaders(response.Headers, seen),
			}
		}
	}
	return clone
}

func cloneContent(content map[string]*MediaType, seen map[*Schema]*Schema) map[string]*MediaType {
	if content == nil {
		return nil
	}
	clone := make(map[string]*MediaType, len(content))
	for name, mediaType := range content {
		if mediaType == nil {
			continue
		}
		clone[name] = &MediaType{Schema: cloneSchemaWith(mediaType.Schema, seen), Example: slices.Clone(mediaType.Example)}
	}
	return clone
}

func cloneSecurity(requirements []SecurityRequirement) []SecurityRequirement {
	if requirements == nil {
		return nil
	}
	clone := make([]SecurityRequirement, len(requirements))
	for i, requirement := range requirements {
		clone[i] = slices.Clone(requirement)
	}
	return clone
}

func cloneHeaders(headers map[string]*Header, seen map[*Schema]*Schema) map[string]*Header {
	clone := maps.Clone(headers)
	for name, header := range headers {
		if header != nil {
			copy := *header
			copy.Schema = cloneSchemaWith(header.Schema, seen)
			copy.Example = slices.Clone(header.Example)
			clone[name] = &copy
		}
	}
	return clone
}
