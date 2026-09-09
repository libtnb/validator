package openapi

import (
	"reflect"
	"testing"
)

func TestDocumentationTagValues(t *testing.T) {
	for _, test := range []struct {
		name string
		tag  string
		want map[string]string
	}{
		{"plain", "description=Product name,example=Notebook", map[string]string{"description": "Product name", "example": "Notebook"}},
		{"quoted comma", "description='Old identifier, use id instead',deprecated", map[string]string{"description": "Old identifier, use id instead", "deprecated": "true"}},
		{"apostrophe", `description='Customer\'s name, optional'`, map[string]string{"description": "Customer's name, optional"}},
		{"plain apostrophe", "description=Customer's name", map[string]string{"description": "Customer's name"}},
		{"Markdown link", "description=[Details](https://example.com)", map[string]string{"description": "[Details](https://example.com)"}},
		{"escaped text", `description="line\nbreak\tand \\ path"`, map[string]string{"description": "line\nbreak\tand \\ path"}},
		{"JSON array", `example=["new","sale"],description=Labels`, map[string]string{"example": `["new","sale"]`, "description": "Labels"}},
		{"JSON object", `example={"message":"a,b","items":[1,2]},readOnly`, map[string]string{"example": `{"message":"a,b","items":[1,2]}`, "readOnly": "true"}},
		{"quoted JSON", `example='["new","sale"]'`, map[string]string{"example": `["new","sale"]`}},
		{"empty string", "default='',example=", map[string]string{"default": "", "example": ""}},
		{"spaces", " description = ' spaced value ' , deprecated=false ", map[string]string{"description": " spaced value ", "deprecated": "false"}},
		{"empty", "", map[string]string{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseDocumentationTag(test.tag)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("got %#v, want %#v", got, test.want)
			}
		})
	}
}

func TestDocumentationTagRejectsMalformedInput(t *testing.T) {
	for _, tag := range []string{
		"unknown=1", "description", "deprecated,deprecated", "example=1,example=2", ",deprecated", "deprecated,",
		"description='unfinished", `description='bad\q'`, "description='text' junk", "example=[1,", "example={oops}",
	} {
		t.Run(tag, func(t *testing.T) {
			if _, err := parseDocumentationTag(tag); err == nil {
				t.Fatal("malformed tag accepted")
			}
		})
	}
}

func FuzzDocumentationTag(f *testing.F) {
	for _, tag := range []string{"description=Product,example=42", "description='a,b',deprecated", `example={"data":[null,false,0]}`, `description='a\'b'`} {
		f.Add(tag)
	}
	f.Fuzz(func(t *testing.T, tag string) {
		_, _ = parseDocumentationTag(tag)
	})
}
