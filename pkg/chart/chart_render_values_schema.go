package chart

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/samber/lo"

	helmchart "github.com/werf/nelm/v2/pkg/helm/pkg/chart"
	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	chartcommonutil "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common/util"
	"github.com/werf/nelm/v2/pkg/log"
)

type valuesSchemaViolation struct {
	ChartName string
	Err       error
	// ValuesPath is the path of the chart values in the root chart values.
	ValuesPath []string
}

// mergeExtraFreeValuesLayers merges the processed values layers like the values to render the
// chart with, but without the values that the extra values layers set themselves: the values that
// export-values and import-values copied from them are kept. layers are the values layers before
// processing, in the order of processedLayers.
func mergeExtraFreeValuesLayers(layers, processedLayers []valuesLayer, chartVals map[string]interface{}) (map[string]interface{}, error) {
	extraFreeLayers := make([]valuesLayer, 0, len(processedLayers))
	for i, layer := range processedLayers {
		if layer.IsService {
			layerVals, err := chartcommonutil.DeepCopyValues(layer.Values)
			if err != nil {
				return nil, fmt.Errorf("copy extra values layer: %w", err)
			}

			deleteValuesAtLeafPaths(layerVals, layers[i].Values)
			layer.Values = layerVals
		}

		extraFreeLayers = append(extraFreeLayers, layer)
	}

	vals, err := mergeValuesLayers(extraFreeLayers, chartVals)
	if err != nil {
		return nil, fmt.Errorf("merge values layers without extra values: %w", err)
	}

	return vals, nil
}

// renderValuesToleratingExtraValues coalesces the chart values and validates them against the
// values.schema.json of the chart and its dependencies, tolerating the extra values: they are
// injected into the root chart values, with their globals into the values of every dependency, so
// a schema that rejects unknown keys would reject them.
//
// extraFreeVals are the values without the values set by the extra values, but with the values
// that export-values and import-values copied from them, or nil if there are no extra values. A
// chart fails the validation only if both its values and its values without the extra values
// violate its schema, and the violations of the latter are reported.
func renderValuesToleratingExtraValues(ctx context.Context, chrt helmchart.Charter, vals, extraFreeVals map[string]interface{}, releaseOptions chartcommon.ReleaseOptions, caps *chartcommon.Capabilities, skipSchemaValidation bool) (chartcommon.Values, error) {
	renderedValues, err := chartcommonutil.ToRenderValuesWithSchemaValidation(chrt, vals, releaseOptions, caps, skipSchemaValidation || extraFreeVals != nil)
	if err != nil {
		return nil, fmt.Errorf("render values: %w", err)
	}

	if skipSchemaValidation || extraFreeVals == nil {
		return renderedValues, nil
	}

	violations, err := valuesSchemaViolations(chrt, renderedValues["Values"].(chartcommon.Values), nil)
	if err != nil {
		return nil, fmt.Errorf("validate values: %w", err)
	}

	if len(violations) == 0 {
		return renderedValues, nil
	}

	extraFreeRenderedValues, err := chartcommonutil.ToRenderValuesWithSchemaValidation(chrt, extraFreeVals, releaseOptions, caps, true)
	if err != nil {
		return nil, fmt.Errorf("render values without extra values: %w", err)
	}

	extraFreeViolations, err := valuesSchemaViolations(chrt, extraFreeRenderedValues["Values"].(chartcommon.Values), nil)
	if err != nil {
		return nil, fmt.Errorf("validate values without extra values: %w", err)
	}

	extraFreeViolations = lo.Filter(extraFreeViolations, func(extraFreeViolation valuesSchemaViolation, _ int) bool {
		return lo.ContainsBy(violations, func(violation valuesSchemaViolation) bool {
			return slices.Equal(violation.ValuesPath, extraFreeViolation.ValuesPath)
		})
	})

	if len(extraFreeViolations) == 0 {
		log.FromContext(ctx).Debug(ctx, "Tolerating values schema violations caused only by the injected extra values in charts: %s", strings.Join(lo.Map(violations, func(v valuesSchemaViolation, _ int) string {
			return v.ChartName
		}), ", "))

		return renderedValues, nil
	}

	var sb strings.Builder
	for _, v := range extraFreeViolations {
		fmt.Fprintf(&sb, "%s:\n%s\n", v.ChartName, strings.TrimSuffix(v.Err.Error(), "\n"))
	}

	return nil, fmt.Errorf("render values: values don't meet the specifications of the schema(s) in the following chart(s):\n%s", sb.String())
}

// deleteValuesAtLeafPaths deletes the values at the paths of the leaves of leafVals, empty maps
// included, and the maps left empty.
func deleteValuesAtLeafPaths(vals, leafVals map[string]interface{}) {
	for key, leafVal := range leafVals {
		leafMap, leafIsMap := leafVal.(map[string]interface{})
		valMap, valIsMap := vals[key].(map[string]interface{})

		if leafIsMap && len(leafMap) > 0 && valIsMap {
			deleteValuesAtLeafPaths(valMap, leafMap)

			if len(valMap) > 0 {
				continue
			}
		}

		delete(vals, key)
	}
}

func hasExtraValuesLayers(layers []valuesLayer) bool {
	return lo.ContainsBy(layers, func(layer valuesLayer) bool {
		return layer.IsService && len(layer.Values) > 0
	})
}

// valuesSchemaViolations validates the coalesced values of the chart and of its dependencies
// against their schemas like Helm does, and returns a violation for each chart with invalid values.
func valuesSchemaViolations(chrt helmchart.Charter, vals map[string]interface{}, valuesPath []string) ([]valuesSchemaViolation, error) {
	acc, err := helmchart.NewAccessor(chrt)
	if err != nil {
		return nil, fmt.Errorf("create chart accessor: %w", err)
	}

	var violations []valuesSchemaViolation

	if acc.Schema() != nil {
		if err := chartcommonutil.ValidateAgainstSingleSchema(vals, acc.Schema()); err != nil {
			violations = append(violations, valuesSchemaViolation{ChartName: acc.Name(), Err: err, ValuesPath: valuesPath})
		}
	}

	for _, dep := range acc.Dependencies() {
		depAcc, err := helmchart.NewAccessor(dep)
		if err != nil {
			return nil, fmt.Errorf("create dependency accessor: %w", err)
		}

		raw, ok := vals[depAcc.Name()]
		if !ok || raw == nil {
			continue
		}

		depValuesPath := append(slices.Clone(valuesPath), depAcc.Name())

		depVals, ok := raw.(map[string]interface{})
		if !ok {
			violations = append(violations, valuesSchemaViolation{
				ChartName:  depAcc.Name(),
				Err:        fmt.Errorf("invalid type for values: expected object (map), got %T", raw),
				ValuesPath: depValuesPath,
			})

			continue
		}

		depViolations, err := valuesSchemaViolations(dep, depVals, depValuesPath)
		if err != nil {
			return nil, err
		}

		violations = append(violations, depViolations...)
	}

	return violations, nil
}
