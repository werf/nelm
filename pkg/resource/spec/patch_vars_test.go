package spec_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func TestCompilePatches_PassesThroughUnrelatedUndefinedVariable(t *testing.T) {
	for _, variable := range []string{"$ValuesFoo", "$ResourcesFoo"} {
		t.Run(variable, func(t *testing.T) {
			_, err := spec.CompilePatches([]spec.Patch{{Patch: `.x = ` + variable + `.a`}})
			require.ErrorContains(t, err, "variable not defined: "+variable)
			require.NotContains(t, err.Error(), "only available in renderPatches")
		})
	}
}

func TestCompilePatches_RejectsRenderContextVariables(t *testing.T) {
	for _, variable := range []string{"$Values", "$Release", "$Chart", "$Capabilities", "$Resources"} {
		t.Run(variable, func(t *testing.T) {
			_, err := spec.CompilePatches([]spec.Patch{{Patch: `.spec.replicas = ` + variable + `.x`}})
			require.ErrorContains(t, err, "only available in renderPatches")
			require.ErrorContains(t, err, variable)
		})
	}
}

func TestCompileRenderPatches_BindsResourcesForRulesThatReadThem(t *testing.T) {
	tests := []struct {
		name    string
		program string
	}{
		{name: "direct reference", program: `.metadata.annotations.rendered = ($Resources | length | tostring)`},
		{name: "in a definition body", program: `def rendered: $Resources | length | tostring; .metadata.annotations.rendered = rendered`},
		{name: "in a string interpolation", program: `.metadata.annotations.rendered = "\($Resources | length)"`},
		{name: "through an as binding", program: `($Resources | length) as $count | .metadata.annotations.rendered = ($count | tostring)`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			patches, err := spec.CompileRenderPatches([]spec.Patch{{Patch: tt.program}}, varsRenderContext())
			require.NoError(t, err)

			out, err := spec.BuildRenderPatchedResourceSpecs(context.Background(), "prod", []*spec.ResourceSpec{
				renderedSpec(t, "web", "", "myapp/templates/web.yaml", nil),
				renderedSpec(t, "api", "", "myapp/templates/api.yaml", nil),
			}, patches)
			require.NoError(t, err)

			require.Equal(t, "2", out[0].Unstruct.GetAnnotations()["rendered"])
			require.Equal(t, "2", out[1].Unstruct.GetAnnotations()["rendered"])
		})
	}
}

func TestCompileRenderPatches_ExposesRenderContextVariables(t *testing.T) {
	patches, err := spec.CompileRenderPatches([]spec.Patch{{Patch: `
		.spec.replicas = $Values.replicaCount
		| .metadata.labels.release = $Release.Name
		| .metadata.labels.chart = $Chart.Name + "-" + $Chart.Version
		| .metadata.labels.kube = $Capabilities.KubeVersion.Version
	`}}, varsRenderContext())
	require.NoError(t, err)

	out := renderVarsObj(t, patches, "myapp/templates/web.yaml")

	replicas, found, err := unstructured.NestedInt64(out.Object, "spec", "replicas")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, int64(7), replicas)

	labels, _, err := unstructured.NestedStringMap(out.Object, "metadata", "labels")
	require.NoError(t, err)
	require.Equal(t, "myrel", labels["release"])
	require.Equal(t, "myapp-1.2.3", labels["chart"])
	require.Equal(t, "v1.30.0", labels["kube"])
}

func TestCompileRenderPatches_NilRenderContextValuesAreNull(t *testing.T) {
	patches, err := spec.CompileRenderPatches([]spec.Patch{{
		Patch: `.metadata.labels.missing = ($Values.nope // "fallback")`,
	}}, spec.RenderContext{})
	require.NoError(t, err)

	out := renderVarsObj(t, patches, "myapp/templates/web.yaml")

	labels, _, err := unstructured.NestedStringMap(out.Object, "metadata", "labels")
	require.NoError(t, err)
	require.Equal(t, "fallback", labels["missing"])
}

func TestCompileRenderPatches_PassesThroughUnknownVariable(t *testing.T) {
	_, err := spec.CompileRenderPatches([]spec.Patch{{Patch: `.x = $nope.a`}}, varsRenderContext())
	require.ErrorContains(t, err, "variable not defined: $nope")
	require.NotContains(t, err.Error(), "only available in renderPatches")
}

func TestCompileRenderPatches_ScopesSubchartRulesToTheirOwnChart(t *testing.T) {
	patches, err := spec.CompileRenderPatches([]spec.Patch{
		spec.NewChartScopedPatch("myapp/charts/cache", `
			.metadata.labels.chart = $Chart.Name + "-" + $Chart.Version
			| .metadata.labels.replicas = ($Values.replicaCount | tostring)
		`),
	}, varsRenderContext())
	require.NoError(t, err)

	out := renderVarsObj(t, patches, "myapp/charts/cache/templates/redis.yaml")

	labels, _, err := unstructured.NestedStringMap(out.Object, "metadata", "labels")
	require.NoError(t, err)
	require.Equal(t, "cache-4.5.6", labels["chart"])
	require.Equal(t, "9", labels["replicas"])
}

func TestCompileRenderPatches_UnusedVariablesDoNotBreakPatch(t *testing.T) {
	patches, err := spec.CompileRenderPatches([]spec.Patch{{Patch: `del(.spec.replicas)`}}, spec.RenderContext{})
	require.NoError(t, err)

	out := renderVarsObj(t, patches, "myapp/templates/web.yaml")

	_, found, err := unstructured.NestedInt64(out.Object, "spec", "replicas")
	require.NoError(t, err)
	require.False(t, found)
}
