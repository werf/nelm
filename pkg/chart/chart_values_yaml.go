package chart

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/samber/lo"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"

	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	"github.com/werf/nelm/v2/pkg/log"
)

// MergeValuesYAML merges overrides over the values of the values.yaml data, like
// chartcommon.MergeMaps: maps are merged recursively, other values replaced, and a null override
// is written as null. The documents of the data are merged like the chart loader merges them, and
// the data may be empty. The result is a single document with exactly the merged values. Where the
// merge can be done in place, the comments and key order of the data are kept, though line endings
// and blank lines may be normalized; otherwise the merged values are written anew without
// comments, with 64-bit integers unrounded. Data that is empty or ends with a newline and has no
// document markers is returned as is when the merge changes nothing.
func MergeValuesYAML(ctx context.Context, data []byte, overrides map[string]any) ([]byte, error) {
	current, err := LoadValuesYAML(ctx, data)
	if err != nil {
		return nil, fmt.Errorf("parse values: %w", err)
	}

	overridesData, err := json.Marshal(overrides)
	if err != nil {
		return nil, fmt.Errorf("marshal values to merge: %w", err)
	}

	// Normalized like the values of the data, so that nested maps of any type are merged and the
	// results can be compared.
	var normalizedOverrides map[string]any

	overridesDecoder := json.NewDecoder(bytes.NewReader(overridesData))
	overridesDecoder.UseNumber()

	if err := overridesDecoder.Decode(&normalizedOverrides); err != nil {
		return nil, fmt.Errorf("parse values to merge: %w", err)
	}

	merged := chartcommon.MergeMaps(current, normalizedOverrides)

	// The YAML reader adds a missing final newline and ignores trailing document markers, so data
	// without a final newline or with document markers may have other values for Helm.
	if reflect.DeepEqual(merged, current) && (len(data) == 0 || bytes.HasSuffix(data, []byte("\n"))) && !hasYAMLDocumentMarkers(data) {
		return data, nil
	}

	result, err := mergeValuesYAMLInPlace(ctx, data, current, normalizedOverrides, merged)
	if err == nil {
		return result, nil
	}

	log.FromContext(ctx).Debug(ctx, "Rewriting values without their comments and formatting: %s", err)

	result, err = yaml.Marshal(merged)
	if err != nil {
		return nil, fmt.Errorf("marshal merged values: %w", err)
	}

	if resultValues, err := LoadValuesYAML(ctx, result); err != nil || !reflect.DeepEqual(resultValues, merged) {
		return nil, errors.New("merged values change when written as YAML")
	}

	return result, nil
}

// LoadValuesYAML parses the values.yaml data, merging its documents like the chart loader, but
// keeps numbers as json.Number, so that they survive marshaling unchanged.
func LoadValuesYAML(ctx context.Context, data []byte) (map[string]any, error) {
	values := map[string]any{}

	reader := utilyaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(data)))
	for {
		document, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, fmt.Errorf("read YAML document: %w", err)
		}

		documentValues := map[string]any{}
		if err := yaml.Unmarshal(document, &documentValues, func(d *json.Decoder) *json.Decoder {
			d.UseNumber()

			return d
		}); err != nil {
			return nil, fmt.Errorf("unmarshal YAML document: %w", err)
		}

		values = chartcommon.MergeMaps(values, documentValues)
	}

	return values, nil
}

// mergeValuesYAMLInPlace merges overrides into the values data, failing if the result doesn't have
// exactly the merged values.
func mergeValuesYAMLInPlace(ctx context.Context, data []byte, current, overrides, merged map[string]any) ([]byte, error) {
	// The parse error isn't wrapped, because it quotes the data, which may have secrets.
	file, err := parser.ParseBytes(data, parser.ParseComments)
	if err != nil {
		return nil, errors.New("values can't be parsed with comments")
	}

	if len(file.Docs) > 1 {
		return nil, fmt.Errorf("expected a single YAML document, got %d", len(file.Docs))
	}

	var result []byte
	if len(current) == 0 {
		// The YAML reader ignores trailing document markers, after which appended values would go
		// into another document.
		if hasYAMLDocumentMarkers(data) {
			return nil, errors.New("expected no document markers in values without values")
		}

		overridesYAML, err := yaml.Marshal(overrides)
		if err != nil {
			return nil, fmt.Errorf("marshal values to merge: %w", err)
		}

		result = slices.Clone(data)
		if len(result) > 0 && !bytes.HasSuffix(result, []byte("\n")) {
			result = append(result, '\n')
		}

		result = append(result, overridesYAML...)
	} else {
		body, ok := file.Docs[0].Body.(*ast.MappingNode)
		if !ok || body.IsFlowStyle || len(body.Values) == 0 {
			return nil, errors.New("expected a block mapping at the top level")
		}

		if err := mergeValuesYAMLMapping(body, current, overrides); err != nil {
			return nil, err
		}

		result = []byte(file.String())
		if !bytes.HasSuffix(result, []byte("\n")) {
			result = append(result, '\n')
		}
	}

	resultValues, err := LoadValuesYAML(ctx, result)
	if err != nil {
		return nil, fmt.Errorf("parse merged values: %w", err)
	}

	if !reflect.DeepEqual(resultValues, merged) {
		return nil, errors.New("merged values are not as expected")
	}

	return result, nil
}

func hasYAMLDocumentMarkers(data []byte) bool {
	return lo.SomeBy(strings.Split(string(data), "\n"), func(line string) bool {
		return strings.HasPrefix(line, "---") || strings.HasPrefix(line, "...")
	})
}

// mergeValuesYAMLMapping merges overrides into the non-empty block mapping in place, recursing into
// the block mappings of both, and replacing or adding the other values. current are the values of
// the mapping.
func mergeValuesYAMLMapping(mapping *ast.MappingNode, current, overrides map[string]any) error {
	existingValues := map[string]*ast.MappingValueNode{}
	for _, value := range mapping.Values {
		var key string
		if err := yaml.Unmarshal([]byte(value.Key.String()), &key); err != nil {
			return fmt.Errorf("parse key %q as a string: %w", value.Key.String(), err)
		}

		if _, found := existingValues[key]; found {
			return fmt.Errorf("duplicate key %q", key)
		}

		existingValues[key] = value
	}

	indent := mapping.Values[0].Key.GetToken().Position.Column - 1

	keys := lo.Keys(overrides)
	sort.Strings(keys)

	for _, key := range keys {
		existing := existingValues[key]

		value := overrides[key]
		overridesMap, overridesIsMap := value.(map[string]any)
		currentMap, currentIsMap := current[key].(map[string]any)

		if overridesIsMap && currentIsMap {
			value = chartcommon.MergeMaps(currentMap, overridesMap)
		}

		currentValue, found := current[key]
		if existing != nil && found && reflect.DeepEqual(currentValue, value) {
			continue
		}

		if overridesIsMap && currentIsMap && existing != nil {
			if existingMapping, ok := existing.Value.(*ast.MappingNode); ok && !existingMapping.IsFlowStyle && len(existingMapping.Values) > 0 {
				if err := mergeValuesYAMLMapping(existingMapping, currentMap, overridesMap); err != nil {
					return fmt.Errorf("merge %q: %w", key, err)
				}

				continue
			}
		}

		valueYAML, err := yaml.Marshal(map[string]any{key: value})
		if err != nil {
			return fmt.Errorf("marshal %q: %w", key, err)
		}

		var valueText strings.Builder
		for _, line := range strings.SplitAfter(string(valueYAML), "\n") {
			if strings.TrimSpace(line) != "" {
				valueText.WriteString(strings.Repeat(" ", indent))
			}

			valueText.WriteString(line)
		}

		// The parse error isn't wrapped, because it quotes the values, which may have secrets.
		valueFile, err := parser.ParseBytes([]byte(valueText.String()), parser.ParseComments)
		if err != nil {
			return fmt.Errorf("generated YAML of %q can't be parsed", key)
		}

		newMapping, ok := valueFile.Docs[0].Body.(*ast.MappingNode)
		if !ok || len(newMapping.Values) != 1 {
			return fmt.Errorf("unexpected generated YAML of %q", key)
		}

		newValue := newMapping.Values[0]

		if existing == nil {
			mapping.Values = append(mapping.Values, newValue)

			continue
		}

		_, existingIsScalar := existing.Value.(ast.ScalarNode)
		_, newIsScalar := newValue.Value.(ast.ScalarNode)

		if comment := existing.Value.GetComment(); comment != nil && existingIsScalar && newIsScalar {
			if err := newValue.Value.SetComment(comment); err != nil {
				return fmt.Errorf("keep comment of %q: %w", key, err)
			}
		}

		existing.Value = newValue.Value
	}

	return nil
}
