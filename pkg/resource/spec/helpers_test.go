package spec_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/werf/logboek"
	"github.com/werf/nelm/v2/pkg/common"
	helmchart "github.com/werf/nelm/v2/pkg/helm/pkg/chart"
	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	v2chart "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	"github.com/werf/nelm/v2/pkg/log"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func renderVarsObj(t *testing.T, patches []*spec.CompiledPatch, filePath string) *unstructured.Unstructured {
	t.Helper()

	out, err := spec.BuildRenderPatchedResourceSpecs(context.Background(), "prod", []*spec.ResourceSpec{
		spec.NewResourceSpec(varsObj(), "prod", spec.ResourceSpecOptions{FilePath: filePath}),
	}, patches)
	require.NoError(t, err)

	return out[0].Unstruct
}

func renderedSpec(t *testing.T, name, namespace, filePath string, annotations map[string]interface{}) *spec.ResourceSpec {
	t.Helper()

	res := resourceSpec(t, "apps/v1", "Deployment", name, namespace, filePath, annotations, "")
	res.Unstruct.Object["spec"] = map[string]interface{}{"replicas": int64(3)}

	return res
}

func aiApplyOrder(t *testing.T, patches []*spec.CompiledPatch, filePath string) []interface{} {
	t.Helper()

	obj := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "apps/v1",
		"kind":       "Deployment",
		"metadata":   map[string]interface{}{"name": "web"},
		"order":      []interface{}{},
	}}

	out, err := spec.BuildRenderPatchedResourceSpecs(context.Background(), "prod", []*spec.ResourceSpec{
		spec.NewResourceSpec(obj, "prod", spec.ResourceSpecOptions{FilePath: filePath}),
	}, patches)
	require.NoError(t, err)

	order, ok := out[0].Unstruct.Object["order"].([]interface{})
	require.True(t, ok)

	return order
}

func aiChartWithPatches(t *testing.T, name, patchesYAML string) helmchart.Accessor {
	t.Helper()

	chart := &v2chart.Chart{
		Metadata: &v2chart.Metadata{Name: name},
		Files:    []*chartcommon.File{{Name: "patches.yaml", Data: []byte(patchesYAML)}},
	}

	accessor, err := helmchart.NewAccessor(chart)
	require.NoError(t, err)

	return accessor
}

func aiChartWithWerfDataPatches(t *testing.T, publishDefaultDisable bool) helmchart.Accessor {
	t.Helper()

	metadata := fmt.Sprintf("apiVersion: v2\npatches: [patches/0, patches/1]\ndefaultPatchesDisable: %t\n", publishDefaultDisable)
	chart := &v2chart.Chart{
		Metadata: &v2chart.Metadata{Name: "app"},
		Files: []*chartcommon.File{
			{Name: "patches.yaml", Data: []byte("diffPatches:\n- patch: .order += [\"chart\"]\nrenderPatches:\n- patch: .order += [\"chart\"]\n")},
		},
		WerfDataFiles: []*chartcommon.File{
			{Name: ".werf-data/metadata.yaml", Data: []byte(metadata)},
			{Name: ".werf-data/patches/0", Data: []byte("diffPatches:\n- patch: .order += [\"publish-0\"]\nrenderPatches:\n- patch: .order += [\"publish-0\"]\n")},
			{Name: ".werf-data/patches/1", Data: []byte("diffPatches:\n- patch: .order += [\"publish-1\"]\nrenderPatches:\n- patch: .order += [\"publish-1\"]\n")},
		},
	}

	accessor, err := helmchart.NewAccessor(chart)
	require.NoError(t, err)

	return accessor
}

func aiRenderedValues() map[string]interface{} {
	return map[string]interface{}{"Values": map[string]interface{}{}}
}

func aiWritePatchesFile(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "patches.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))

	return path
}

func patchDebugContext(t *testing.T, lvl log.Level) (context.Context, *bytes.Buffer) {
	t.Helper()

	var output bytes.Buffer

	ctx := logboek.NewContext(context.Background(), logboek.NewLogger(&output, &output))
	previous := log.Default.Level(ctx)
	log.Default.SetLevel(ctx, lvl)
	t.Cleanup(func() { log.Default.SetLevel(ctx, previous) })

	return ctx, &output
}

func resourceSpec(t *testing.T, apiVersion, kind, name, namespace, filePath string, annotations map[string]interface{}, storeAs common.StoreAs) *spec.ResourceSpec {
	t.Helper()

	metadata := map[string]interface{}{"name": name}
	if namespace != "" {
		metadata["namespace"] = namespace
	}

	if annotations != nil {
		metadata["annotations"] = annotations
	}

	unstruct := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": apiVersion,
		"kind":       kind,
		"metadata":   metadata,
	}}

	return spec.NewResourceSpec(unstruct, "prod", spec.ResourceSpecOptions{FilePath: filePath, StoreAs: storeAs})
}

func varsObj() *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "apps/v1",
		"kind":       "Deployment",
		"metadata":   map[string]interface{}{"name": "web", "labels": map[string]interface{}{}},
		"spec":       map[string]interface{}{"replicas": int64(1)},
	}}
}

// varsRenderContext mirrors a two-chart tree: the parent myapp with the subchart
// cache, each with its own values section and metadata.
func varsRenderContext() spec.RenderContext {
	return spec.RenderContext{
		Values: map[string]interface{}{
			"replicaCount": int64(7),
			"cache":        map[string]interface{}{"replicaCount": int64(9)},
		},
		Release:      map[string]interface{}{"Name": "myrel"},
		Chart:        map[string]interface{}{"Name": "myapp", "Version": "1.2.3"},
		Capabilities: map[string]interface{}{"KubeVersion": map[string]interface{}{"Version": "v1.30.0"}},
		Subcharts: map[string]spec.SubchartContext{
			"myapp/charts/cache": {
				Values: map[string]interface{}{"replicaCount": int64(9)},
				Chart:  map[string]interface{}{"Name": "cache", "Version": "4.5.6"},
			},
		},
	}
}
