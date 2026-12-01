package util

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	chart "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
)

func TestDeepCopyValues(t *testing.T) {
	vals := map[string]any{"a": map[string]any{"b": []any{map[string]any{"c": "d"}}}}

	got, err := DeepCopyValues(vals)
	require.NoError(t, err)
	assert.Equal(t, vals, got)

	got["a"].(map[string]any)["b"].([]any)[0].(map[string]any)["c"] = "changed"
	assert.Equal(t, "d", vals["a"].(map[string]any)["b"].([]any)[0].(map[string]any)["c"])

	got, err = DeepCopyValues(nil)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{}, got)
}

func TestDeleteValuesAtPaths(t *testing.T) {
	vals := map[string]any{
		"a": map[string]any{"b": "deleted", "c": "kept"},
		"d": "scalar",
		"e": "deleted",
	}

	DeleteValuesAtPaths(vals, [][]string{{"a", "b"}, {"d", "x"}, {"missing", "x"}, {"e"}})

	assert.Equal(t, map[string]any{"a": map[string]any{"c": "kept"}, "d": "scalar"}, vals)
}

func TestCoalesceValuesTypeMismatchNamesSubchartPath(t *testing.T) {
	c := withDeps(&chart.Chart{Metadata: &chart.Metadata{Name: "p"}},
		withDeps(&chart.Chart{Metadata: &chart.Metadata{Name: "mid"}},
			&chart.Chart{Metadata: &chart.Metadata{Name: "leaf"}},
		),
	)

	_, err := CoalesceValues(c, map[string]any{
		"mid": map[string]any{"leaf": "some-string"},
	})

	assert.EqualError(t, err, "type mismatch on p.mid.leaf: expected a table, got string (some-string)")
}

func TestCoalesceValuesSubchartDefaultNilsInParentValuesCleaned(t *testing.T) {
	subchart := &chart.Chart{
		Metadata: &chart.Metadata{Name: "sub"},
		Values: map[string]any{
			"limits": map[string]any{"cpu": 1},
			"nested": map[string]any{"a": 1, "default-nil": nil},
			"token":  "secret",
		},
	}

	// Processing dependencies merges the subchart values, with their nils, into the parent values.
	parent := withDeps(&chart.Chart{
		Metadata: &chart.Metadata{Name: "parent"},
		Values: map[string]any{
			"sub": map[string]any{
				"limits": nil,
				"nested": map[string]any{"a": 1, "default-nil": nil},
				"other":  nil,
				"token":  nil,
			},
		},
		NullValuesBeforeProcessing: map[string]any{
			"sub": map[string]any{
				"limits": nil,
				"other":  nil,
			},
		},
	}, subchart)

	vals, err := CoalesceValues(parent, map[string]any{})
	require.NoError(t, err)

	assert.Equal(t, map[string]any{
		"global": map[string]any{},
		"nested": map[string]any{"a": 1},
		"other":  nil,
		"token":  "secret",
	}, vals["sub"])
}

func TestSetNullValuesBeforeProcessing(t *testing.T) {
	subchart := &chart.Chart{
		Metadata: &chart.Metadata{Name: "sub"},
		Values:   map[string]any{"x": nil, "y": 1},
	}
	parent := withDeps(&chart.Chart{
		Metadata: &chart.Metadata{Name: "parent"},
		Values: map[string]any{
			"a": nil,
			"b": map[string]any{"c": nil, "d": 1},
			"e": map[string]any{"f": 1},
		},
	}, subchart)

	require.NoError(t, SetNullValuesBeforeProcessing(parent))

	assert.Equal(t, map[string]any{"a": nil, "b": map[string]any{"c": nil}}, parent.NullValuesBeforeProcessing)
	assert.Equal(t, map[string]any{"x": nil}, subchart.NullValuesBeforeProcessing)

	parent.Values["g"] = nil
	require.NoError(t, SetNullValuesBeforeProcessing(parent))

	assert.Equal(t, map[string]any{"a": nil, "b": map[string]any{"c": nil}}, parent.NullValuesBeforeProcessing)
}

func TestSetNullValuesBeforeProcessingWithSecretValues(t *testing.T) {
	c := &chart.Chart{
		Metadata: &chart.Metadata{Name: "parent"},
		Values:   map[string]any{"replaced-by-null": 1, "replaced-null": nil},
		SecretsRuntimeData: &defaultSecretValuesRuntimeData{
			values: map[string]any{"replaced-by-null": nil, "replaced-null": "secret"},
		},
	}

	require.NoError(t, SetNullValuesBeforeProcessing(c))

	assert.Equal(t, map[string]any{"replaced-by-null": nil}, c.NullValuesBeforeProcessing)
}

type defaultSecretValuesRuntimeData struct {
	common.RuntimeData

	values map[string]any
}

func (d *defaultSecretValuesRuntimeData) GetDecryptedDefaultSecretValues() map[string]any {
	return d.values
}
