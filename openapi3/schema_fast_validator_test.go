package openapi3_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getkin/kin-openapi/openapi3"
)

// The keys are registered once, in init, so that no test writes to the
// registry while another validates.
const (
	fastFilterKey       = "openapi3-test-filter"
	fastAcceptAllKey    = "openapi3-test-accept-all"
	fastRejectAllKey    = "openapi3-test-reject-all"
	fastUnregisteredKey = "openapi3-test-unregistered"
)

var (
	fastFilterCalls   atomic.Int64
	errFastRejectsAll = errors.New("rejects all")
)

func init() {
	openapi3.RegisterFastValidator(fastFilterKey, func(value any) error {
		fastFilterCalls.Add(1)
		return validateFilterFast(value)
	})
	openapi3.RegisterFastValidator(fastAcceptAllKey, func(any) error { return nil })
	openapi3.RegisterFastValidator(fastRejectAllKey, func(any) error { return errFastRejectsAll })
}

// validateFilterFast is a hand-written equivalent of the Filter schema of
// fastValidatorSpec, in the style code-intelligence's
// dev/oneof-validator-generator emits for LexicalSearchFilter: it dispatches
// on the uniquely required key of each oneOf branch.
func validateFilterFast(value any) error {
	obj, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("filter: expected object, got %T", value)
	}
	matched := 0
	var branchErr error
	for key, branch := range map[string]func(map[string]any) error{
		"and":      func(obj map[string]any) error { return validateFilterArrayFast(obj["and"]) },
		"or":       func(obj map[string]any) error { return validateFilterArrayFast(obj["or"]) },
		"not":      func(obj map[string]any) error { return validateFilterFast(obj["not"]) },
		"eq":       func(obj map[string]any) error { return validateStringsFast(obj, "attribute", "eq") },
		"wildcard": func(obj map[string]any) error { return validateStringsFast(obj, "attribute", "wildcard") },
	} {
		if _, present := obj[key]; present {
			matched++
			branchErr = branch(obj)
		}
	}
	switch matched {
	case 0:
		return errors.New("filter: value matches none of the oneOf branches")
	case 1:
		return branchErr
	default:
		return errors.New("filter: value matches more than one oneOf branch")
	}
}

func validateFilterArrayFast(value any) error {
	arr, ok := value.([]any)
	if !ok {
		return fmt.Errorf("expected array, got %T", value)
	}
	for _, elem := range arr {
		if err := validateFilterFast(elem); err != nil {
			return err
		}
	}
	return nil
}

func validateStringsFast(obj map[string]any, keys ...string) error {
	for _, key := range keys {
		v, present := obj[key]
		if !present {
			return fmt.Errorf("missing required property %q", key)
		}
		if _, ok := v.(string); !ok {
			return fmt.Errorf("property %q: expected string, got %T", key, v)
		}
	}
	return nil
}

// fastValidatorSpec mirrors code-intelligence's LexicalSearchFilter: a oneOf
// of object branches, three of which recurse into the oneOf through a $ref.
// Batch reaches Filter at depth 3: Batch.inputs[i].filter.
func fastValidatorSpec(key string) string {
	return `
openapi: 3.1.0
info: {title: fast validator, version: "1"}
paths: {}
components:
  schemas:
    Batch:
      type: object
      required: [inputs]
      properties:
        inputs:
          type: array
          items: {$ref: "#/components/schemas/Input"}
    Input:
      type: object
      required: [filter]
      properties:
        name: {type: string}
        limit: {type: integer, default: 10}
        filter: {$ref: "#/components/schemas/Filter"}
    Filter:
      x-fast-validator: ` + key + `
      oneOf:
        - $ref: "#/components/schemas/AndFilter"
        - $ref: "#/components/schemas/OrFilter"
        - $ref: "#/components/schemas/NotFilter"
        - $ref: "#/components/schemas/EqualityFilter"
        - $ref: "#/components/schemas/WildcardFilter"
    AndFilter:
      type: object
      required: [and]
      properties:
        and:
          type: array
          items: {$ref: "#/components/schemas/Filter"}
    OrFilter:
      type: object
      required: [or]
      properties:
        or:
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
    WildcardFilter:
      type: object
      required: [attribute, wildcard]
      properties:
        attribute: {type: string}
        wildcard: {type: string}
`
}

func loadFastValidatorSpec(t *testing.T, key string) *openapi3.T {
	t.Helper()
	loader := openapi3.NewLoader()
	doc, err := loader.LoadFromData([]byte(fastValidatorSpec(key)))
	require.NoError(t, err)
	require.NoError(t, doc.Validate(context.Background()))
	return doc
}

// fastValidatorFilters are Filter values; each case wraps them in an Input
// and a Batch so that Filter is nested at depth 1 and 3.
var fastValidatorFilters = []struct {
	name   string
	filter string
	valid  bool
}{
	{name: "equality", filter: `{"attribute": "path", "eq": "a.go"}`, valid: true},
	{name: "wildcard", filter: `{"attribute": "path", "wildcard": "*.go"}`, valid: true},
	{name: "and", filter: `{"and": [{"attribute": "path", "eq": "a.go"}, {"attribute": "repo", "wildcard": "r*"}]}`, valid: true},
	{name: "empty and", filter: `{"and": []}`, valid: true},
	{name: "not", filter: `{"not": {"attribute": "path", "eq": "a.go"}}`, valid: true},
	{name: "deep", filter: `{"and": [{"or": [{"attribute": "p", "wildcard": "*"}, {"attribute": "p", "eq": "x"}]}, {"not": {"and": [{"not": {"or": [{"attribute": "p", "eq": "y"}]}}]}}]}`, valid: true},
	{name: "not an object", filter: `"path:a.go"`},
	{name: "matches none", filter: `{}`},
	{name: "matches several", filter: `{"attribute": "path", "eq": "a.go", "wildcard": "*"}`},
	{name: "missing attribute", filter: `{"eq": "a.go"}`},
	{name: "wrong type", filter: `{"attribute": 1, "eq": "a.go"}`},
	{name: "and not an array", filter: `{"and": {"attribute": "path", "eq": "a.go"}}`},
	{name: "invalid in and", filter: `{"and": [{"attribute": "path", "eq": "a.go"}, {"eq": "b.go"}]}`},
	{name: "invalid in not", filter: `{"not": {"or": [{"attribute": "path", "wildcard": 3}]}}`},
	{name: "invalid deep", filter: `{"and": [{"or": [{"attribute": "p", "wildcard": "*"}]}, {"not": {"and": [{"not": {"or": [{"attribute": "p"}]}}]}}]}`},
}

var fastValidatorOptions = []struct {
	name string
	opts func() []openapi3.SchemaValidationOption
}{
	{name: "built-in", opts: func() []openapi3.SchemaValidationOption { return nil }},
	{name: "multi errors", opts: func() []openapi3.SchemaValidationOption {
		return []openapi3.SchemaValidationOption{openapi3.MultiErrors()}
	}},
	{name: "fail fast", opts: func() []openapi3.SchemaValidationOption {
		return []openapi3.SchemaValidationOption{openapi3.FailFast()}
	}},
	// What openapi3filter passes for a request body of an OpenAPI 3.1 document.
	{name: "JSON Schema 2020-12 as request", opts: func() []openapi3.SchemaValidationOption {
		return []openapi3.SchemaValidationOption{
			openapi3.VisitAsRequest(), openapi3.MultiErrors(), openapi3.DefaultsSet(func() {}), openapi3.EnableJSONSchema2020(),
		}
	}},
}

// fastValidatorValues returns the values the Input and Batch schemas
// validate for filter.
func fastValidatorValues(t *testing.T, filter string) map[string]any {
	t.Helper()
	var values map[string]any
	input := `{"name": "n", "filter": ` + filter + `}`
	require.NoError(t, json.Unmarshal([]byte(`{
		"Input": `+input+`,
		"Batch": {"inputs": [{"filter": {"attribute": "p", "eq": "ok"}}, `+input+`]}
	}`), &values))
	return values
}

// errorShape renders everything a caller can observe of a validation error.
func errorShape(err error) string {
	if err == nil {
		return "<nil>"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%T %q", err, err.Error())
	var me openapi3.MultiError
	if errors.As(err, &me) {
		for _, e := range me {
			fmt.Fprintf(&b, "\n  [%s]", errorShape(e))
		}
		return b.String()
	}
	var se *openapi3.SchemaError
	if errors.As(err, &se) {
		fmt.Fprintf(&b, " pointer=%q field=%q reason=%q origin=%s", se.JSONPointer(), se.SchemaField, se.Reason, errorShape(se.Origin))
	}
	return b.String()
}

func TestFastValidatorNestedMatchesFullWalk(t *testing.T) {
	doc := loadFastValidatorSpec(t, fastFilterKey)

	for _, schemaName := range []string{"Input", "Batch"} {
		schema := doc.Components.Schemas[schemaName].Value
		for _, options := range fastValidatorOptions {
			for _, tc := range fastValidatorFilters {
				t.Run(schemaName+"/"+options.name+"/"+tc.name, func(t *testing.T) {
					genericValue := fastValidatorValues(t, tc.filter)[schemaName]
					genericErr := schema.VisitJSONGeneric(genericValue, options.opts()...)

					before := fastFilterCalls.Load()
					fastValue := fastValidatorValues(t, tc.filter)[schemaName]
					fastErr := schema.VisitJSON(fastValue, options.opts()...)
					require.Greater(t, fastFilterCalls.Load(), before, "the nested fast validator must run")

					require.Equal(t, tc.valid, genericErr == nil, "full walk: %v", genericErr)
					require.Equal(t, tc.valid, fastErr == nil, "fast validator: %v", fastErr)
					require.Equal(t, errorShape(genericErr), errorShape(fastErr))
					// Defaults outside the fast-validated schema are still set.
					require.Equal(t, genericValue, fastValue)
				})
			}
		}
	}
}

func TestFastValidatorNotUsedByVisitJSONGeneric(t *testing.T) {
	doc := loadFastValidatorSpec(t, fastFilterKey)
	schema := doc.Components.Schemas["Batch"].Value

	before := fastFilterCalls.Load()
	value := fastValidatorValues(t, fastValidatorFilters[0].filter)["Batch"]
	require.NoError(t, schema.VisitJSONGeneric(value))
	require.NoError(t, schema.VisitJSONGeneric(value, openapi3.EnableJSONSchema2020()))
	require.NoError(t, doc.Components.Schemas["Filter"].Value.VisitJSONGeneric(map[string]any{"not": map[string]any{"attribute": "p", "eq": "x"}}))
	require.Equal(t, before, fastFilterCalls.Load())
}

// The fast validator, not the schema's keywords, decides whether a nested
// value matches, as it does for the schema VisitJSON is called on.
func TestFastValidatorNestedDecides(t *testing.T) {
	invalid := `{"attribute": "path"}`
	valid := `{"attribute": "path", "eq": "a.go"}`

	t.Run("accepts", func(t *testing.T) {
		doc := loadFastValidatorSpec(t, fastAcceptAllKey)
		schema := doc.Components.Schemas["Batch"].Value
		for _, options := range fastValidatorOptions {
			require.Error(t, schema.VisitJSONGeneric(fastValidatorValues(t, invalid)["Batch"], options.opts()...), options.name)
			require.NoError(t, schema.VisitJSON(fastValidatorValues(t, invalid)["Batch"], options.opts()...), options.name)
		}
	})

	t.Run("rejects", func(t *testing.T) {
		doc := loadFastValidatorSpec(t, fastRejectAllKey)
		schema := doc.Components.Schemas["Batch"].Value
		for _, options := range fastValidatorOptions {
			require.NoError(t, schema.VisitJSONGeneric(fastValidatorValues(t, valid)["Batch"], options.opts()...), options.name)
			err := schema.VisitJSON(fastValidatorValues(t, valid)["Batch"], options.opts()...)
			require.Error(t, err, options.name)
			if options.name == "fail fast" {
				continue
			}
			require.ErrorIs(t, err, errFastRejectsAll, options.name)
			var se *openapi3.SchemaError
			require.ErrorAs(t, err, &se, options.name)
			require.Equal(t, []string{"inputs", "0", "filter"}, se.JSONPointer(), options.name)
			require.Equal(t, "x-fast-validator", se.SchemaField, options.name)
		}
	})
}

func TestFastValidatorUnregisteredKeyUnaffected(t *testing.T) {
	doc := loadFastValidatorSpec(t, fastUnregisteredKey)

	before := fastFilterCalls.Load()
	for _, schemaName := range []string{"Input", "Batch", "Filter"} {
		schema := doc.Components.Schemas[schemaName].Value
		for _, options := range fastValidatorOptions {
			for _, tc := range fastValidatorFilters {
				t.Run(schemaName+"/"+options.name+"/"+tc.name, func(t *testing.T) {
					values := fastValidatorValues(t, tc.filter)
					values["Filter"] = values["Input"].(map[string]any)["filter"]
					genericErr := schema.VisitJSONGeneric(values[schemaName], options.opts()...)

					values = fastValidatorValues(t, tc.filter)
					values["Filter"] = values["Input"].(map[string]any)["filter"]
					err := schema.VisitJSON(values[schemaName], options.opts()...)

					require.Equal(t, tc.valid, err == nil, "%v", err)
					require.Equal(t, errorShape(genericErr), errorShape(err))
				})
			}
		}
	}
	require.Equal(t, before, fastFilterCalls.Load())
}
