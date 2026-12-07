package openapi3filter_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers/gorillamux"
)

const (
	filterFastValidatorKey      = "openapi3filter-test-filter"
	filterUnregisteredValidator = "openapi3filter-test-unregistered"
	filterFastValidatorSpec     = `
openapi: 3.1.0
info: {title: fast validator, version: "1"}
paths:
  /search:
    post:
      requestBody:
        required: true
        content:
          application/json:
            schema: {$ref: "#/components/schemas/SearchInput"}
      responses:
        "200": {description: ok}
components:
  schemas:
    SearchInput:
      type: object
      required: [terms]
      properties:
        terms:
          type: array
          items: {type: string}
        limit: {type: integer, default: 20}
        filter: {$ref: "#/components/schemas/Filter"}
    Filter:
      x-fast-validator: KEY
      oneOf:
        - $ref: "#/components/schemas/AndFilter"
        - $ref: "#/components/schemas/NotFilter"
        - $ref: "#/components/schemas/EqualityFilter"
    AndFilter:
      type: object
      required: [and]
      properties:
        and:
          type: array
          items: {$ref: "#/components/schemas/Filter"}
    NotFilter:
      type: object
      required: [not]
      properties:
        not: {$ref: "#/components/schemas/Filter"}
    EqualityFilter:
      type: object
      required: [attribute, eq]
      properties:
        attribute: {type: string}
        eq: {type: string}
`
)

var (
	filterFastValidatorCalls atomic.Int64
	// The walk reports the error of a rejected filter, so any error does.
	errInvalidFilter = errors.New("invalid filter")
)

func init() {
	openapi3.RegisterFastValidator(filterFastValidatorKey, func(value any) error {
		filterFastValidatorCalls.Add(1)
		return validateFilter(value)
	})
}

func validateFilter(value any) error {
	obj, ok := value.(map[string]any)
	if !ok {
		return errInvalidFilter
	}
	_, isAnd := obj["and"]
	_, isNot := obj["not"]
	_, isEq := obj["eq"]
	switch {
	case isAnd && !isNot && !isEq:
		items, ok := obj["and"].([]any)
		if !ok {
			return errInvalidFilter
		}
		for _, item := range items {
			if err := validateFilter(item); err != nil {
				return err
			}
		}
		return nil
	case isNot && !isAnd && !isEq:
		return validateFilter(obj["not"])
	case isEq && !isAnd && !isNot:
		if _, ok := obj["attribute"].(string); !ok {
			return errInvalidFilter
		}
		if _, ok := obj["eq"].(string); !ok {
			return errInvalidFilter
		}
		return nil
	}
	return errInvalidFilter
}

// openapi3filter validates the request body through the schema of the
// operation, so a fast validator registered for a schema nested in it must run
// and must leave the outcome and the error unchanged.
func TestValidateRequestNestedFastValidator(t *testing.T) {
	validate := func(t *testing.T, key, body string) error {
		t.Helper()
		spec := strings.Replace(filterFastValidatorSpec, "KEY", key, 1)
		loader := openapi3.NewLoader()
		doc, err := loader.LoadFromData([]byte(spec))
		require.NoError(t, err)
		require.NoError(t, doc.Validate(context.Background()))
		router, err := gorillamux.NewRouter(doc)
		require.NoError(t, err)

		req, err := http.NewRequest(http.MethodPost, "/search", strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		route, pathParams, err := router.FindRoute(req)
		require.NoError(t, err)
		return openapi3filter.ValidateRequest(context.Background(), &openapi3filter.RequestValidationInput{
			Request:    req,
			PathParams: pathParams,
			Route:      route,
			Options:    &openapi3filter.Options{MultiError: true},
		})
	}

	for _, tc := range []struct {
		name  string
		body  string
		valid bool
	}{
		{name: "no filter", body: `{"terms": ["a"]}`, valid: true},
		{name: "equality", body: `{"terms": ["a"], "filter": {"attribute": "path", "eq": "a.go"}}`, valid: true},
		{name: "deep", body: `{"terms": ["a"], "filter": {"and": [{"not": {"and": [{"not": {"attribute": "p", "eq": "x"}}]}}, {"attribute": "p", "eq": "y"}]}}`, valid: true},
		{name: "filter matches none", body: `{"terms": ["a"], "filter": {}}`},
		{name: "invalid deep", body: `{"terms": ["a"], "filter": {"and": [{"not": {"and": [{"not": {"attribute": "p"}}]}}]}}`},
		{name: "invalid outside the filter", body: `{"terms": "a", "filter": {"attribute": "path", "eq": "a.go"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			genericErr := validate(t, filterUnregisteredValidator, tc.body)

			before := filterFastValidatorCalls.Load()
			fastErr := validate(t, filterFastValidatorKey, tc.body)
			if strings.Contains(tc.body, `"filter"`) {
				require.Greater(t, filterFastValidatorCalls.Load(), before, "the nested fast validator must run")
			}

			require.Equal(t, tc.valid, genericErr == nil, "%v", genericErr)
			require.Equal(t, tc.valid, fastErr == nil, "%v", fastErr)
			if !tc.valid {
				want, got := genericErr.Error(), fastErr.Error()
				require.Equal(t, want, got)
			}
		})
	}
}
