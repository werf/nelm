package spec_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/werf/logboek"
	"github.com/werf/nelm/v2/pkg/common"
	"github.com/werf/nelm/v2/pkg/log"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func TestBuildRenderPatchedResourceSpecs_DebugLinesAreGroupedByRule(t *testing.T) {
	ctx, output := patchDebugContext(t, log.DebugLevel)
	logboek.Context(ctx).Streams().DisableLineWrapping()

	patches, err := spec.CompileRenderPatches([]spec.Patch{
		{Patch: `.metadata.annotations["rule"] = "1" | debug("rule 1 on \(.metadata.name)")`},
		{Patch: `.metadata.annotations["rule"] = "2" | debug("rule 2 on \(.metadata.name)")`},
	}, spec.RenderContext{})
	require.NoError(t, err)

	_, err = spec.BuildRenderPatchedResourceSpecs(ctx, "prod", []*spec.ResourceSpec{
		renderedSpec(t, "web", "", "myapp/templates/web.yaml", nil),
		renderedSpec(t, "api", "", "myapp/templates/api.yaml", nil),
	}, patches)
	require.NoError(t, err)

	require.Equal(t,
		"Applying render patch #1 to resource \"Deployment/web\": rule 1 on web\n"+
			"Applying render patch #1 to resource \"Deployment/api\": rule 1 on api\n"+
			"Applying render patch #2 to resource \"Deployment/web\": rule 2 on web\n"+
			"Applying render patch #2 to resource \"Deployment/api\": rule 2 on api\n",
		output.String())
}

func TestBuildRenderPatchedResourceSpecs_ErrorOrderIsPatchMajor(t *testing.T) {
	web := renderedSpec(t, "web", "", "myapp/templates/web.yaml", nil)
	api := renderedSpec(t, "api", "", "myapp/templates/api.yaml", nil)

	patches, err := spec.CompileRenderPatches([]spec.Patch{
		{Match: spec.ResourceMatcher{Names: []string{"web"}}, Patch: `.metadata.annotations["rendered"] = ($Resources | length | tostring) | empty`},
		{Match: spec.ResourceMatcher{Names: []string{"api"}}, Patch: `empty`},
	}, spec.RenderContext{})
	require.NoError(t, err)

	_, err = spec.BuildRenderPatchedResourceSpecs(context.Background(), "prod", []*spec.ResourceSpec{api, web}, patches)
	require.ErrorContains(t, err, `resource "Deployment/web": patch #1`, "the first rule runs over every resource, snapshot included, before the second one starts")
	require.NotContains(t, err.Error(), "patch #2")
}

func TestBuildRenderPatchedResourceSpecs_NamesRulesByTheirNumber(t *testing.T) {
	web := renderedSpec(t, "web", "", "myapp/templates/web.yaml", nil)

	patches, err := spec.CompileRenderPatches([]spec.Patch{
		{Patch: `.`},
		{Match: spec.ResourceMatcher{Names: []string{"web"}}, Patch: `.metadata.annotations["rendered"] = ($Resources | length | tostring)`},
		{Patch: `.spec.replicas = 1`},
		{Patch: `$Resources | length | empty`},
	}, spec.RenderContext{})
	require.NoError(t, err)

	_, err = spec.BuildRenderPatchedResourceSpecs(context.Background(), "prod", []*spec.ResourceSpec{web}, patches)
	require.ErrorContains(t, err, `resource "Deployment/web": patch #4`)
}

func TestBuildRenderPatchedResourceSpecs_ResourcesHoldsEveryResourceInRenderOrder(t *testing.T) {
	crd := resourceSpec(t, "apiextensions.k8s.io/v1", "CustomResourceDefinition", "foos", "", "myapp/crds/foo.yaml", nil, common.StoreAsNone)
	job := resourceSpec(t, "batch/v1", "Job", "migrate", "", "myapp/templates/job.yaml", map[string]interface{}{"helm.sh/hook": "post-install"}, "")
	collector := resourceSpec(t, "v1", "ConfigMap", "collector", "", "myapp/templates/collector.yaml", nil, "")
	web := resourceSpec(t, "apps/v1", "Deployment", "web", "", "myapp/templates/web.yaml", nil, "")
	other := resourceSpec(t, "apps/v1", "Deployment", "other", "other", "myapp/templates/other.yaml", nil, "")

	patches, err := spec.CompileRenderPatches([]spec.Patch{{
		Match: spec.ResourceMatcher{Kinds: []string{"ConfigMap"}, Names: []string{"collector"}},
		Patch: `
			.data.kinds = ($Resources | map(.kind) | join(","))
			| .data.namespaces = ($Resources | map(.metadata.namespace // "-") | join(","))
		`,
	}}, spec.RenderContext{})
	require.NoError(t, err)

	out, err := spec.BuildRenderPatchedResourceSpecs(context.Background(), "prod", []*spec.ResourceSpec{crd, job, collector, web, other}, patches)
	require.NoError(t, err)

	require.Len(t, out, 5)
	require.Equal(t, common.StoreAsNone, out[0].StoreAs)
	require.Equal(t, common.StoreAsHook, out[1].StoreAs)

	data, _, err := unstructured.NestedStringMap(out[2].Unstruct.Object, "data")
	require.NoError(t, err)
	require.Equal(t, "CustomResourceDefinition,Job,ConfigMap,Deployment,Deployment", data["kinds"], "hooks, standalone CRDs and the resource being patched are all there, in render order")
	require.Equal(t, "-,-,-,-,other", data["namespaces"], "each entry is the resource as a rule receives its own as input")
}

func TestBuildRenderPatchedResourceSpecs_ResourcesSeesResultOfPreviousRules(t *testing.T) {
	web := renderedSpec(t, "web", "", "myapp/templates/web.yaml", nil)
	api := renderedSpec(t, "api", "", "myapp/templates/api.yaml", nil)

	apiReplicas := `$Resources[] | select(.metadata.name == "api") | .spec.replicas | tostring`
	patches, err := spec.CompileRenderPatches([]spec.Patch{
		{Match: spec.ResourceMatcher{Names: []string{"api"}}, Patch: `.spec.replicas = 5`},
		{Match: spec.ResourceMatcher{Names: []string{"web"}}, Patch: `.metadata.annotations["after-first"] = (` + apiReplicas + `)`},
		{Match: spec.ResourceMatcher{Names: []string{"api"}}, Patch: `.spec.replicas = 7`},
		{Match: spec.ResourceMatcher{Names: []string{"web"}}, Patch: `.metadata.annotations["after-third"] = (` + apiReplicas + `)`},
	}, spec.RenderContext{})
	require.NoError(t, err)

	out, err := spec.BuildRenderPatchedResourceSpecs(context.Background(), "prod", []*spec.ResourceSpec{web, api}, patches)
	require.NoError(t, err)

	annotations := out[0].Unstruct.GetAnnotations()
	require.Equal(t, "5", annotations["after-first"], "the second rule sees the result of the first one")
	require.Equal(t, "7", annotations["after-third"], "the fourth rule sees the result of the third one")

	replicas, _, err := unstructured.NestedInt64(api.Unstruct.Object, "spec", "replicas")
	require.NoError(t, err)
	require.Equal(t, int64(3), replicas, "the input specs are never mutated")
}
