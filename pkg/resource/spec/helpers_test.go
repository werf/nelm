package spec_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/werf/logboek"
	"github.com/werf/nelm/v2/pkg/common"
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
