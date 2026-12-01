package chart

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"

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

// renderValuesToleratingExtraValues coalesces the chart values and validates them against the
// values.schema.json of the chart and its dependencies, tolerating the extra values: they are
// injected into the root chart values, with their globals into the values of every dependency, so
// a schema that rejects unknown keys would reject them.
//
// The violations are found in the rendered values. Then a violation is dropped if it is caused only
// by the values injected by the extra values: it is inside them, or it is an unknown key whose
// value consists only of them. The values exported from the extra values are not dropped, since
// export-values is set by the user. The remaining violations of a chart whose values meet its schema
// without the injected extra values are caused by the extra values too, e.g. by a schema that
// forbids one of their keys, and are dropped as well. The violations left describe the rendered values.
func renderValuesToleratingExtraValues(ctx context.Context, chrt helmchart.Charter, vals map[string]interface{}, userVals userValues, releaseOptions chartcommon.ReleaseOptions, caps *chartcommon.Capabilities, skipSchemaValidation bool) (chartcommon.Values, error) {
	extraVals := userValuesExtraValues(chrt, userVals)
	if skipSchemaValidation || len(extraVals) == 0 {
		renderedValues, err := chartcommonutil.ToRenderValuesWithSchemaValidation(chrt, vals, releaseOptions, caps, skipSchemaValidation)
		if err != nil {
			return nil, fmt.Errorf("render values: %w", err)
		}

		return renderedValues, nil
	}

	renderedValues, err := chartcommonutil.ToRenderValuesWithSchemaValidation(chrt, vals, releaseOptions, caps, true)
	if err != nil {
		return nil, fmt.Errorf("render values: %w", err)
	}

	coalescedVals, ok := renderedValues["Values"].(chartcommon.Values)
	if !ok {
		return nil, fmt.Errorf("rendered values have unexpected type %T", renderedValues["Values"])
	}

	violations, err := valuesSchemaViolations(chrt, coalescedVals, nil)
	if err != nil {
		return nil, fmt.Errorf("validate values: %w", err)
	}

	if len(violations) == 0 {
		return renderedValues, nil
	}

	extraFreeVals, err := chartcommonutil.DeepCopyValues(coalescedVals)
	if err != nil {
		return nil, fmt.Errorf("copy values: %w", err)
	}

	if err := deleteExtraValues(chrt, extraFreeVals, extraVals, nil, false); err != nil {
		return nil, fmt.Errorf("delete extra values: %w", err)
	}

	violations = lo.Filter(violations, func(v valuesSchemaViolation, _ int) bool {
		return !dropExtraValuesViolations(v, coalescedVals, extraFreeVals)
	})

	if len(violations) > 0 {
		extraFreeViolations, err := valuesSchemaViolations(chrt, extraFreeVals, nil)
		if err != nil {
			return nil, fmt.Errorf("validate values without extra values: %w", err)
		}

		violations = lo.Filter(violations, func(v valuesSchemaViolation, _ int) bool {
			return lo.ContainsBy(extraFreeViolations, func(extraFreeViolation valuesSchemaViolation) bool {
				return slices.Equal(extraFreeViolation.ValuesPath, v.ValuesPath)
			})
		})
	}

	if len(violations) > 0 {
		var sb strings.Builder
		for _, v := range violations {
			fmt.Fprintf(&sb, "%s:\n%s\n", v.ChartName, strings.TrimSuffix(v.Err.Error(), "\n"))
		}

		return nil, fmt.Errorf("render values: values don't meet the specifications of the schema(s) in the following chart(s):\n%s", sb.String())
	}

	log.Default.Debug(ctx, "Tolerating values schema violations caused only by the injected extra values")

	return renderedValues, nil
}

// dropExtraValuesViolations removes from the schema violation of the chart the errors caused
// only by the values injected by the extra values, and reports whether nothing is left.
func dropExtraValuesViolations(violation valuesSchemaViolation, vals, extraFreeVals map[string]interface{}) bool {
	var verr *jsonschema.ValidationError
	if !errors.As(violation.Err, &verr) {
		return false
	}

	chartVals, ok := valueAtValuesPath(vals, violation.ValuesPath)
	if !ok {
		return false
	}

	chartExtraFreeVals, ok := valueAtValuesPath(extraFreeVals, violation.ValuesPath)
	if !ok {
		return false
	}

	return pruneExtraValuesErrors(verr, chartVals, chartExtraFreeVals) == nil
}

// deleteExtraValues deletes from the coalesced values of the chart the values injected by the
// extra values of the chart and by the global extra values of its parent charts, and the maps
// left empty. A value that differs from the extra value at its path is set by other values and
// is kept. If keepGlobal, the global values are kept as a map, like Helm coalesces them into a
// dependency of a chart whose global values are a map.
func deleteExtraValues(chrt helmchart.Charter, vals, extraVals, parentGlobalExtraVals map[string]interface{}, keepGlobal bool) error {
	acc, err := helmchart.NewAccessor(chrt)
	if err != nil {
		return fmt.Errorf("create chart accessor: %w", err)
	}

	deps := map[string]helmchart.Charter{}
	for _, dep := range acc.Dependencies() {
		depAcc, err := helmchart.NewAccessor(dep)
		if err != nil {
			return fmt.Errorf("create dependency accessor: %w", err)
		}

		deps[depAcc.Name()] = dep
	}

	_, hasGlobal := vals["global"]

	deleteEqualValues(vals, lo.OmitByKeys(extraVals, lo.Keys(deps)))

	if parentGlobalExtraVals != nil {
		deleteEqualValues(vals, map[string]interface{}{"global": parentGlobalExtraVals})
	}

	if _, ok := vals["global"]; !ok && hasGlobal && keepGlobal {
		vals["global"] = map[string]interface{}{}
	}

	global, hasGlobal := vals["global"]
	_, globalIsMap := global.(map[string]interface{})
	keepDependencyGlobal := !hasGlobal || globalIsMap

	globalExtraVals := chartcommon.MergeMaps(tableValue(extraVals, "global"), parentGlobalExtraVals)

	for name, dep := range deps {
		depVals, ok := vals[name].(map[string]interface{})
		if !ok {
			continue
		}

		if err := deleteExtraValues(dep, depVals, tableValue(extraVals, name), globalExtraVals, keepDependencyGlobal); err != nil {
			return err
		}
	}

	return nil
}

// pruneExtraValuesErrors removes from the validation error the errors caused only by the values
// injected by the extra values and returns what is left, nil if nothing. An error is caused by
// them if its value is deleted from the values with the extra values deleted, or if it is about
// unknown keys whose values are deleted. An anyOf error whose alternative fails only because of
// them is removed too.
func pruneExtraValuesErrors(verr *jsonschema.ValidationError, vals, extraFreeVals interface{}) *jsonschema.ValidationError {
	isDeleted := func(path []string) bool {
		_, exists := valueAtValuesPath(vals, path)
		_, existsWithoutExtraValues := valueAtValuesPath(extraFreeVals, path)

		return exists && !existsWithoutExtraValues
	}

	if isDeleted(verr.InstanceLocation) {
		return nil
	}

	if additional, ok := verr.ErrorKind.(*kind.AdditionalProperties); ok {
		additional.Properties = lo.Reject(additional.Properties, func(property string, _ int) bool {
			return isDeleted(append(slices.Clone(verr.InstanceLocation), property))
		})

		if len(additional.Properties) == 0 {
			return nil
		}
	}

	if len(verr.Causes) == 0 {
		return verr
	}

	_, isAnyOf := verr.ErrorKind.(*kind.AnyOf)

	var causes []*jsonschema.ValidationError
	for _, cause := range verr.Causes {
		pruned := pruneExtraValuesErrors(cause, vals, extraFreeVals)
		if pruned == nil && isAnyOf {
			return nil
		}

		if pruned != nil {
			causes = append(causes, pruned)
		}
	}

	if len(causes) == 0 {
		return nil
	}

	verr.Causes = causes

	return verr
}

// deleteEqualValues deletes the values of vals equal to the values at the same paths of
// deletedVals, and the maps left empty.
func deleteEqualValues(vals, deletedVals map[string]interface{}) {
	for key, deletedVal := range deletedVals {
		val, ok := vals[key]
		if !ok {
			continue
		}

		deletedMap, deletedIsMap := deletedVal.(map[string]interface{})
		valMap, valIsMap := val.(map[string]interface{})

		if deletedIsMap && valIsMap && len(valMap) > 0 {
			deleteEqualValues(valMap, deletedMap)

			if len(valMap) == 0 {
				delete(vals, key)
			}
		} else if reflect.DeepEqual(val, deletedVal) {
			delete(vals, key)
		}
	}
}

// userValuesExtraValues returns the extra values of the values layers applied to the chart: those of
// the disabled dependencies are not.
func userValuesExtraValues(chrt helmchart.Charter, userVals userValues) map[string]interface{} {
	var extraVals map[string]interface{}
	for _, layer := range userValuesLayers(userVals) {
		if layer.IsService && len(layer.Values) > 0 && hasDependencyAtPath(chrt, layer.DependencyPath) {
			extraVals = chartcommon.MergeMaps(extraVals, layer.Values)
		}
	}

	return extraVals
}

func valueAtValuesPath(vals interface{}, path []string) (interface{}, bool) {
	for _, key := range path {
		switch v := vals.(type) {
		case map[string]interface{}:
			val, ok := v[key]
			if !ok {
				return nil, false
			}

			vals = val
		case []interface{}:
			i, err := strconv.Atoi(key)
			if err != nil || i < 0 || i >= len(v) {
				return nil, false
			}

			vals = v[i]
		default:
			return nil, false
		}
	}

	return vals, true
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
