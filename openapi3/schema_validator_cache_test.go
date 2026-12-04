package openapi3

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSchemaValidatorCache(t *testing.T) {
	t.Run("validate refreshes a validator compiled before a change", func(t *testing.T) {
		schema := &Schema{Type: &Types{TypeInteger}}
		require.Error(t, schema.VisitJSON(nil, EnableJSONSchema2020()))
		require.NoError(t, schema.VisitJSON(int64(1), EnableJSONSchema2020()))

		schema.Type = &Types{TypeInteger, TypeNull}
		require.NoError(t, schema.Validate(context.Background(), IsOpenAPI31OrLater()))
		require.NoError(t, schema.VisitJSON(nil, EnableJSONSchema2020()))
	})

	t.Run("per-validation formats are not shared through the cache", func(t *testing.T) {
		schema := &Schema{Type: &Types{TypeString}, Format: "custom"}
		reject := WithStringFormatValidators(map[string]StringFormatValidator{
			"custom": NewCallbackValidator(func(string) error { return errors.New("rejected") }),
		})
		accept := WithStringFormatValidators(map[string]StringFormatValidator{
			"custom": NewCallbackValidator(func(string) error { return nil }),
		})

		require.Error(t, schema.VisitJSON("x", EnableJSONSchema2020(), reject))
		require.NoError(t, schema.VisitJSON("x", EnableJSONSchema2020(), accept))
		require.Error(t, schema.VisitJSON("x", EnableJSONSchema2020(), reject))
	})
}

// Marshaling copies a Schema by value while validating fills the cache, so the
// cache must not live in a field of Schema. Run with -race.
func TestSchemaValidatorCacheConcurrentWithMarshal(t *testing.T) {
	schema := &Schema{Type: &Types{TypeObject}, Properties: Schemas{
		"a": &SchemaRef{Value: &Schema{Type: &Types{TypeString}}},
	}}

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range 50 {
				require.NoError(t, schema.VisitJSON(map[string]any{"a": "x"}, EnableJSONSchema2020()))
			}
		}()
		go func() {
			defer wg.Done()
			for range 50 {
				_, err := json.Marshal(schema)
				require.NoError(t, err)
				_, err = schema.MarshalYAML()
				require.NoError(t, err)
				_, err = schema.JSONLookup("type")
				require.NoError(t, err)
			}
		}()
	}
	wg.Wait()
}
