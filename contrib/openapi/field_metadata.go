package openapi

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"math/big"
	"reflect"
	"strconv"
	"strings"
)

// Documentation tags are deliberately separate from validate: they describe
// the wire contract without registering rules or changing runtime validation.
func applyFieldDocumentation(schema *Schema, field reflect.StructField) error {
	tag, present := field.Tag.Lookup("openapi")
	if !present {
		return nil
	}
	metadata, err := parseDocumentationTag(tag)
	if err != nil {
		return fmt.Errorf("field %s: invalid openapi tag: %w", field.Name, err)
	}
	if description, ok := metadata["description"]; ok {
		schema.Description = description
	}
	for _, entry := range []struct {
		name        string
		destination *bool
	}{
		{"deprecated", &schema.Deprecated},
		{"readOnly", &schema.ReadOnly},
		{"writeOnly", &schema.WriteOnly},
	} {
		if text, ok := metadata[entry.name]; ok {
			value, err := strconv.ParseBool(text)
			if err != nil {
				return fmt.Errorf("field %s: invalid openapi %s: %w", field.Name, entry.name, err)
			}
			*entry.destination = value
		}
	}
	if schema.ReadOnly && schema.WriteOnly {
		return fmt.Errorf("field %s: openapi cannot be both readOnly and writeOnly", field.Name)
	}
	for _, entry := range []struct {
		name        string
		destination *jsontext.Value
	}{
		{"example", &schema.Example},
		{"default", &schema.Default},
	} {
		if text, ok := metadata[entry.name]; ok {
			value, err := fieldValue(text, schema.Type)
			if err != nil {
				return fmt.Errorf("field %s: invalid openapi %s: %w", field.Name, entry.name, err)
			}
			*entry.destination = value
		}
	}
	return nil
}

func parseDocumentationTag(tag string) (map[string]string, error) {
	metadata := make(map[string]string)
	rest := strings.TrimSpace(tag)
	for rest != "" {
		end := strings.IndexAny(rest, "=,")
		if end < 0 {
			end = len(rest)
		}
		key := strings.TrimSpace(rest[:end])
		switch key {
		case "description", "example", "default", "deprecated", "readOnly", "writeOnly":
		default:
			return nil, fmt.Errorf("unknown property %q", key)
		}
		if _, duplicate := metadata[key]; duplicate {
			return nil, fmt.Errorf("duplicate property %q", key)
		}
		rest = rest[end:]
		value := "true"
		if strings.HasPrefix(rest, "=") {
			var err error
			value, rest, err = documentationValue(strings.TrimSpace(rest[1:]), key == "example" || key == "default")
			if err != nil {
				return nil, fmt.Errorf("%s: %w", key, err)
			}
		} else if key != "deprecated" && key != "readOnly" && key != "writeOnly" {
			return nil, fmt.Errorf("%s requires a value", key)
		}
		metadata[key] = value
		rest = strings.TrimSpace(rest)
		if rest == "" {
			break
		}
		if rest[0] != ',' {
			return nil, fmt.Errorf("expected a comma after %s", key)
		}
		rest = strings.TrimSpace(rest[1:])
		if rest == "" {
			return nil, fmt.Errorf("empty property after comma")
		}
	}
	return metadata, nil
}

func documentationValue(input string, jsonValue bool) (string, string, error) {
	if input == "" {
		return "", "", nil
	}
	if jsonValue && (input[0] == '[' || input[0] == '{') {
		decoder := jsontext.NewDecoder(strings.NewReader(input))
		value, err := decoder.ReadValue()
		if err != nil {
			return "", "", fmt.Errorf("invalid JSON value: %w", err)
		}
		return string(value), input[decoder.InputOffset():], nil
	}
	if input[0] == '\'' || input[0] == '"' {
		quote := input[0]
		var value strings.Builder
		for i := 1; i < len(input); i++ {
			if input[i] == quote {
				return value.String(), input[i+1:], nil
			}
			if input[i] == '\\' {
				i++
				if i == len(input) {
					break
				}
				switch input[i] {
				case '\\', '\'', '"':
					value.WriteByte(input[i])
				case 'n':
					value.WriteByte('\n')
				case 'r':
					value.WriteByte('\r')
				case 't':
					value.WriteByte('\t')
				default:
					return "", "", fmt.Errorf("unsupported escape \\%c", input[i])
				}
			} else {
				value.WriteByte(input[i])
			}
		}
		return "", "", fmt.Errorf("unterminated quoted value")
	}
	value, rest, comma := strings.Cut(input, ",")
	if comma {
		rest = "," + rest
	}
	return strings.TrimSpace(value), rest, nil
}

func fieldValue(text, schemaType string) (jsontext.Value, error) {
	// String examples are ordinary tag text, without an extra layer of quotes.
	if schemaType == "string" {
		return json.Marshal(text)
	}
	data := jsontext.Value(strings.TrimSpace(text))
	if !data.IsValid() {
		return nil, fmt.Errorf("expected a JSON %s value", schemaType)
	}
	valid := false
	switch schemaType {
	case "":
		valid = true // an unconstrained or referenced schema
	case "object":
		valid = data[0] == '{'
	case "array":
		valid = data[0] == '['
	case "null":
		valid = string(data) == "null"
	case "boolean":
		valid = string(data) == "true" || string(data) == "false"
	case "integer", "number":
		if number, ok := new(big.Rat).SetString(string(data)); ok {
			valid = schemaType == "number" || number.IsInt()
		}
	}
	if !valid {
		return nil, fmt.Errorf("expected a JSON %s value", schemaType)
	}
	return data, nil
}

func (g *Generator) transformSchema(t reflect.Type, schema *Schema) (*Schema, error) {
	if transform := g.transforms[t]; transform != nil {
		// The transform never receives pointers owned by an override or another
		// component, and retaining its result cannot mutate generator state.
		copy := cloneSchema(schema)
		if err := transform(copy); err != nil {
			return nil, fmt.Errorf("%s: schema transform: %w", t, err)
		}
		return cloneSchema(copy), nil
	}
	return schema, nil
}
