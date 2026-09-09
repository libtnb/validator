package openapi_test

import (
	"fmt"
	"net/http"

	"github.com/libtnb/validator/contrib/openapi"
)

func ExampleGenerator_documentation() {
	type createProduct struct {
		Name  string `json:"name" validate:"required" openapi:"description=Product name,example=Notebook"`
		OldID string `json:"oldId" openapi:"description='Compatibility identifier, use id instead',deprecated"`
	}
	type product struct {
		ID int `json:"id" openapi:"description=Product ID,example=42,readOnly"`
	}
	g := openapi.MustNew("Catalog", "1.0.0",
		openapi.WithSecurityScheme("apiKey", openapi.APIKeyScheme("X-API-Key", openapi.HeaderLocation)),
		openapi.WithDefaultSecurity(openapi.SecurityRequirement{"apiKey"}),
	)
	err := g.Add[createProduct](http.MethodPost, "/products",
		openapi.WithOperationID("createProduct"), openapi.WithDescription("Create a product."),
		openapi.WithRequestExample(createProduct{Name: "Notebook"}),
		openapi.WithResponse[product](http.StatusCreated, openapi.ResponseExample(product{ID: 42})),
	)
	if err != nil {
		panic(err)
	}
	operation := g.Document().Paths["/products"]["post"]
	properties := operation.RequestBody.Content["application/json"].Schema.Properties
	fmt.Println(operation.OperationID)
	fmt.Println(properties["name"].Description)
	fmt.Println(properties["oldId"].Deprecated)
	fmt.Println(string(operation.Responses["201"].Content["application/json"].Example))
	// Output:
	// createProduct
	// Product name
	// true
	// {"id":42}
}

func ExampleWithSchemaTransform() {
	type contact struct {
		Email string `json:"email" openapi:"description=Email address"`
		Phone string `json:"phone" openapi:"description=Phone number"`
	}
	g := openapi.MustNew("Contacts", "1.0.0", openapi.WithSchemaTransform[contact](func(schema *openapi.Schema) error {
		schema.AnyOf = []*openapi.Schema{{Required: []string{"email"}}, {Required: []string{"phone"}}}
		return nil
	}))
	if err := g.Add[contact](http.MethodPost, "/contacts", openapi.RequestRequired(), openapi.WithResponse[openapi.NoBody](204)); err != nil {
		panic(err)
	}
	body := g.Document().Paths["/contacts"]["post"].RequestBody
	fmt.Println(body.Required)
	fmt.Println(len(body.Content["application/json"].Schema.Properties))
	fmt.Println(len(body.Content["application/json"].Schema.AnyOf))
	// Output:
	// true
	// 2
	// 2
}
