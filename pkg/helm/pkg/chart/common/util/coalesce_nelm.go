package util

import (
	"fmt"
	"log/slog"

	v3 "github.com/werf/nelm/v2/pkg/helm/intern/chart/v3"
	"github.com/werf/nelm/v2/pkg/helm/intern/copystructure"
	"github.com/werf/nelm/v2/pkg/helm/pkg/chart"
	"github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	v2 "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
)

// DeepCopyValues returns a deep copy of vals, or an empty map if vals is nil.
func DeepCopyValues(vals map[string]any) (map[string]any, error) {
	valsCopy, err := copystructure.Copy(vals)
	if err != nil {
		return nil, fmt.Errorf("deep copy values: %w", err)
	}

	result := valsCopy.(map[string]any)
	if result == nil {
		return map[string]any{}, nil
	}

	return result, nil
}

// DeleteValuesAtPaths deletes the values at the paths from vals. A path whose parent is not a map is
// skipped.
func DeleteValuesAtPaths(vals map[string]any, paths [][]string) {
	for _, path := range paths {
		table := vals
		for _, key := range path[:len(path)-1] {
			if table, _ = table[key].(map[string]any); table == nil {
				break
			}
		}

		if table != nil {
			delete(table, path[len(path)-1])
		}
	}
}

// ApplyDefaultSecretValues merges the decrypted secret-values.yaml of the chart over its values.yaml
// in place, so that it has the priority of the chart defaults. Use it for subcharts: CoalesceValues
// and MergeValues apply the secret-values.yaml of the chart passed to them, but not of its subcharts.
func ApplyDefaultSecretValues(chrt chart.Charter) error {
	switch c := chrt.(type) {
	case *v2.Chart:
		vals, err := mergeDefaultSecretValues(c.Values, c.SecretsRuntimeData)
		if err != nil {
			return fmt.Errorf("merge secret values of chart %q: %w", c.Name(), err)
		}

		if vals != nil {
			c.Values = vals
		}
	case *v3.Chart:
		vals, err := mergeDefaultSecretValues(c.Values, c.SecretsRuntimeData)
		if err != nil {
			return fmt.Errorf("merge secret values of chart %q: %w", c.Name(), err)
		}

		if vals != nil {
			c.Values = vals
		}
	}

	return nil
}

// SetNullValuesBeforeProcessing saves the nulls of the values of the chart and of its dependencies,
// recursively, with their secret-values.yaml, as their nulls before processing dependencies, unless
// already saved.
func SetNullValuesBeforeProcessing(chrt chart.Charter) error {
	switch c := chrt.(type) {
	case *v2.Chart:
		if c.NullValuesBeforeProcessing == nil {
			nulls, err := nullValuesWithDefaultSecretValues(c.Values, c.SecretsRuntimeData)
			if err != nil {
				return fmt.Errorf("get null values of chart %q: %w", c.Name(), err)
			}

			c.NullValuesBeforeProcessing = nulls
		}

		for _, dep := range c.Dependencies() {
			if err := SetNullValuesBeforeProcessing(dep); err != nil {
				return err
			}
		}
	case *v3.Chart:
		if c.NullValuesBeforeProcessing == nil {
			nulls, err := nullValuesWithDefaultSecretValues(c.Values, c.SecretsRuntimeData)
			if err != nil {
				return fmt.Errorf("get null values of chart %q: %w", c.Name(), err)
			}

			c.NullValuesBeforeProcessing = nulls
		}

		for _, dep := range c.Dependencies() {
			if err := SetNullValuesBeforeProcessing(dep); err != nil {
				return err
			}
		}
	}

	return nil
}

func nullValuesWithDefaultSecretValues(vals map[string]any, secretsRuntimeData common.RuntimeData) (map[string]any, error) {
	mergedVals, err := mergeDefaultSecretValues(vals, secretsRuntimeData)
	if err != nil {
		return nil, err
	}

	if mergedVals == nil {
		mergedVals = vals
	}

	return nullValues(mergedVals), nil
}

// nullValues returns the nulls of vals and the maps that have them.
func nullValues(vals map[string]any) map[string]any {
	nulls := map[string]any{}
	for key, val := range vals {
		if val == nil {
			nulls[key] = nil
		} else if table, ok := val.(map[string]any); ok {
			if tableNulls := nullValues(table); len(tableNulls) > 0 {
				nulls[key] = tableNulls
			}
		}
	}

	return nulls
}

// nullValuesBeforeProcessing returns the saved nulls of the chart values, or the chart values when
// they were not saved, i.e. dependencies were not processed and the chart values are unchanged.
func nullValuesBeforeProcessing(chrt chart.Charter) map[string]any {
	switch c := chrt.(type) {
	case *v2.Chart:
		if c.NullValuesBeforeProcessing != nil {
			return c.NullValuesBeforeProcessing
		}

		return c.Values
	case v2.Chart:
		return nullValuesBeforeProcessing(&c)
	case *v3.Chart:
		if c.NullValuesBeforeProcessing != nil {
			return c.NullValuesBeforeProcessing
		}

		return c.Values
	case v3.Chart:
		return nullValuesBeforeProcessing(&c)
	default:
		return nil
	}
}

// cleanSubchartDefaultNilValues removes from vals, the chart values under the key of a subchart, the
// nils that the chart did not have before processing dependencies. Processing dependencies merges
// the values of the subcharts, nils included, into the chart values, and these nils must not leak
// into the coalesced values. All nils under the global key and under any map key named global are
// removed, as for other keys: coalescing shares the nested maps of the globals between charts, so a
// nil there may come from any chart.
func cleanSubchartDefaultNilValues(chrt chart.Charter, key string, vals map[string]any) {
	if key == common.GlobalKey {
		cleanNilValues(vals)
		return
	}

	nulls, _ := nullValuesBeforeProcessing(chrt)[key].(map[string]any)
	cleanNilValuesNotIn(vals, nulls)
}

func cleanNilValuesNotIn(vals, nulls map[string]any) {
	for key, val := range vals {
		null, found := nulls[key]

		switch {
		case val == nil && (!found || null != nil || key == common.GlobalKey):
			delete(vals, key)
		case istable(val) && key == common.GlobalKey:
			cleanNilValues(val.(map[string]any))
		case istable(val):
			nullsTable, _ := null.(map[string]any)
			cleanNilValuesNotIn(val.(map[string]any), nullsTable)
		}
	}
}

func logWarning(format string, v ...any) {
	slog.Warn(fmt.Sprintf(format, v...))
}
