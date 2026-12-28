package spec_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	helmchart "github.com/werf/nelm/v2/pkg/helm/pkg/chart"
	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	v2chart "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	"github.com/werf/nelm/v2/pkg/resource/spec"
	"github.com/werf/nelm/v2/pkg/werfdata"
)

func TestRenderContextFor_MarksOnlyTheRootChartAsRoot(t *testing.T) {
	cache := &v2chart.Chart{Metadata: &v2chart.Metadata{Name: "cache", Version: "4.5.6"}}
	parent := &v2chart.Chart{Metadata: &v2chart.Metadata{Name: "app", Version: "1.2.3"}}
	parent.AddDependency(cache)

	accessor, err := helmchart.NewAccessor(parent)
	require.NoError(t, err)

	renderContext, err := spec.RenderContextFor(accessor, map[string]interface{}{"Values": map[string]interface{}{}})
	require.NoError(t, err)

	require.Equal(t, true, renderContext.Chart.(map[string]interface{})["IsRoot"])
	require.Equal(t, false, renderContext.Subcharts["app/charts/cache"].Chart.(map[string]interface{})["IsRoot"])
}

func TestRenderContextFor_NoSubchartsLeavesNoEntries(t *testing.T) {
	accessor, err := helmchart.NewAccessor(&v2chart.Chart{Metadata: &v2chart.Metadata{Name: "app"}})
	require.NoError(t, err)

	withChart, err := spec.RenderContextFor(accessor, map[string]interface{}{})
	require.NoError(t, err)
	require.Empty(t, withChart.Subcharts)

	withoutChart, err := spec.RenderContextFor(nil, map[string]interface{}{})
	require.NoError(t, err)
	require.Empty(t, withoutChart.Subcharts)
}

func TestRenderContextFor_ScopesEachSubchartToItsOwnValuesAndMetadata(t *testing.T) {
	cache := &v2chart.Chart{Metadata: &v2chart.Metadata{Name: "cache", Version: "4.5.6"}}
	inner := &v2chart.Chart{Metadata: &v2chart.Metadata{Name: "inner", Version: "7.8.9"}}
	cache.AddDependency(inner)

	parent := &v2chart.Chart{Metadata: &v2chart.Metadata{Name: "app", Version: "1.2.3"}}
	parent.AddDependency(cache)

	accessor, err := helmchart.NewAccessor(parent)
	require.NoError(t, err)

	renderedValues := map[string]interface{}{
		"Chart": map[string]interface{}{"Name": "app"},
		"Values": chartcommon.Values{
			"replicaCount": int64(1),
			"cache": map[string]interface{}{
				"replicaCount": int64(2),
				"inner":        map[string]interface{}{"replicaCount": int64(3)},
			},
		},
	}

	renderContext, err := spec.RenderContextFor(accessor, renderedValues)
	require.NoError(t, err)

	require.Equal(t, renderedValues["Values"], renderContext.Values)

	cacheCtx, found := renderContext.Subcharts["app/charts/cache"]
	require.True(t, found)
	require.Equal(t, "cache", cacheCtx.Chart.(map[string]interface{})["Name"])
	require.Equal(t, int64(2), cacheCtx.Values.(map[string]interface{})["replicaCount"])

	innerCtx, found := renderContext.Subcharts["app/charts/cache/charts/inner"]
	require.True(t, found)
	require.Equal(t, "inner", innerCtx.Chart.(map[string]interface{})["Name"])
	require.Equal(t, int64(3), innerCtx.Values.(map[string]interface{})["replicaCount"])
}

func TestResolveDiffPatches_RejectsRenderContextVariables(t *testing.T) {
	_, err := spec.ResolveDiffPatches(context.Background(), nil, spec.ResolveDiffPatchesOptions{
		DefaultPatchesDisable: true,
		Patches:               spec.Patches{Diff: []spec.Patch{{Patch: `.x = $Values.a`}}},
	})
	require.ErrorContains(t, err, "only available in renderPatches")
}

func TestResolveDiffPatches_SkipsRenderPatches(t *testing.T) {
	chart := aiChartWithPatches(t, "app", "diffPatches:\n- patch: .order += [\"chart\"]\nrenderPatches:\n- patch: .order += [\"chart\"]\n")

	patches, err := spec.ResolveDiffPatches(context.Background(), chart, spec.ResolveDiffPatchesOptions{})
	require.NoError(t, err)

	require.Len(t, patches, 1)
}

func TestResolvePatches_DefaultPatchesDisableKeepsLegacyPatches(t *testing.T) {
	chart := aiChartWithPatches(t, "app", "renderPatches:\n- patch: .order += [\"chart\"]\n")

	legacy := spec.Patches{Render: []spec.Patch{{Patch: `.order += ["legacy"]`}}}

	patches, err := spec.ResolvePatches(context.Background(), chart, aiRenderedValues(), spec.ResolvePatchesOptions{DefaultPatchesDisable: true, Patches: legacy})
	require.NoError(t, err)

	require.Equal(t, []interface{}{"legacy"}, aiApplyOrder(t, patches.Render, "app/templates/web.yaml"))
}

func TestResolvePatches_FailsOnUnsupportedWerfDataAPIVersion(t *testing.T) {
	chart, err := helmchart.NewAccessor(&v2chart.Chart{
		Metadata:      &v2chart.Metadata{Name: "app"},
		WerfDataFiles: []*chartcommon.File{{Name: ".werf-data/metadata.yaml", Data: []byte("apiVersion: v3\n")}},
	})
	require.NoError(t, err)

	_, err = spec.ResolveDiffPatches(context.Background(), chart, spec.ResolveDiffPatchesOptions{})
	require.ErrorContains(t, err, `unsupported .werf-data/metadata.yaml apiVersion "v3"`)
}

func TestResolvePatches_InvalidLegacyPatchFailsClosed(t *testing.T) {
	_, err := spec.ResolvePatches(context.Background(), nil, aiRenderedValues(), spec.ResolvePatchesOptions{
		DefaultPatchesDisable: true,
		Patches:               spec.Patches{Render: []spec.Patch{{Patch: "del(.spec.replicas"}}},
	})
	require.ErrorContains(t, err, "compile render patches")
}

func TestResolvePatches_LegacyPatchesAppliedLast(t *testing.T) {
	chart := aiChartWithPatches(t, "app", "diffPatches:\n- patch: .order += [\"chart\"]\nrenderPatches:\n- patch: .order += [\"chart\"]\n")
	patchesFile := aiWritePatchesFile(t, "diffPatches:\n- patch: .order += [\"file\"]\nrenderPatches:\n- patch: .order += [\"file\"]\n")

	legacy := spec.Patches{
		Diff:   []spec.Patch{{Patch: `.order += ["legacy"]`}},
		Render: []spec.Patch{{Patch: `.order += ["legacy"]`}},
	}

	patches, err := spec.ResolvePatches(context.Background(), chart, aiRenderedValues(), spec.ResolvePatchesOptions{Patches: legacy, PatchesFiles: []string{patchesFile}})
	require.NoError(t, err)

	require.Equal(t, []interface{}{"chart", "file", "legacy"}, aiApplyOrder(t, patches.Diff, "app/templates/web.yaml"))
	require.Equal(t, []interface{}{"chart", "file", "legacy"}, aiApplyOrder(t, patches.Render, "app/templates/web.yaml"))
}

func TestResolvePatches_LegacyPatchesScopeViaMatchCharts(t *testing.T) {
	legacy := spec.Patches{
		Render: []spec.Patch{{
			Match: spec.ResourceMatcher{Charts: []string{"app/charts/cache"}},
			Patch: `.order += ["legacy"]`,
		}},
	}

	patches, err := spec.ResolvePatches(context.Background(), nil, aiRenderedValues(), spec.ResolvePatchesOptions{DefaultPatchesDisable: true, Patches: legacy})
	require.NoError(t, err)

	require.Equal(t, []interface{}{"legacy"}, aiApplyOrder(t, patches.Render, "app/charts/cache/templates/redis.yaml"))
	require.Empty(t, aiApplyOrder(t, patches.Render, "app/templates/web.yaml"))
}

func TestResolvePatches_RejectsMissingRenderedValues(t *testing.T) {
	chart := aiChartWithPatches(t, "app", "renderPatches:\n- patch: .order += [\"chart\"]\n")

	_, err := spec.ResolvePatches(context.Background(), chart, nil, spec.ResolvePatchesOptions{})
	require.ErrorContains(t, err, "rendered values are required")
}

// A stored release keeps the chart files but not .werf-data, so the root extra_*.json a .werf-data
// chart ignored at install must not be read when rollback or uninstall collect its patches.
func TestResolvePatches_StoredChartIgnoresLegacyExtraJSON(t *testing.T) {
	stored := &v2chart.Chart{
		Metadata: &v2chart.Metadata{Name: "app"},
		Files: []*chartcommon.File{
			{Name: "extra_annotations.json", Data: []byte("not json")},
			{Name: "extra_labels.json", Data: []byte("not json")},
		},
	}

	chart, err := helmchart.NewAccessor(stored)
	require.NoError(t, err)

	_, err = spec.ResolvePatches(context.Background(), chart, aiRenderedValues(), spec.ResolvePatchesOptions{})
	require.NoError(t, err)

	_, err = werfdata.FromChartWithLegacyMetadata(chart)
	require.Error(t, err)
}

func TestResolvePatches_WerfDataPatchesOrder(t *testing.T) {
	tests := []struct {
		name                  string
		callerDefaultDisable  bool
		publishDefaultDisable bool
		want                  []interface{}
	}{
		{name: "chart, publish, caller", want: []interface{}{"chart", "publish-0", "publish-1", "file", "legacy"}},
		{name: "caller disables chart patches", callerDefaultDisable: true, want: []interface{}{"publish-0", "publish-1", "file", "legacy"}},
		{name: "publish disables chart patches", publishDefaultDisable: true, want: []interface{}{"publish-0", "publish-1", "file", "legacy"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			chart := aiChartWithWerfDataPatches(t, tt.publishDefaultDisable)
			patchesFile := aiWritePatchesFile(t, "diffPatches:\n- patch: .order += [\"file\"]\nrenderPatches:\n- patch: .order += [\"file\"]\n")
			legacy := spec.Patches{
				Diff:   []spec.Patch{{Patch: `.order += ["legacy"]`}},
				Render: []spec.Patch{{Patch: `.order += ["legacy"]`}},
			}

			patches, err := spec.ResolvePatches(context.Background(), chart, aiRenderedValues(), spec.ResolvePatchesOptions{DefaultPatchesDisable: tt.callerDefaultDisable, Patches: legacy, PatchesFiles: []string{patchesFile}})
			require.NoError(t, err)
			require.Equal(t, tt.want, aiApplyOrder(t, patches.Render, "app/templates/web.yaml"))
			require.Equal(t, tt.want, aiApplyOrder(t, patches.Diff, "app/templates/web.yaml"))

			diffPatches, err := spec.ResolveDiffPatches(context.Background(), chart, spec.ResolveDiffPatchesOptions{
				DefaultPatchesDisable: tt.callerDefaultDisable,
				Patches:               legacy,
				PatchesFiles:          []string{patchesFile},
			})
			require.NoError(t, err)
			require.Equal(t, tt.want, aiApplyOrder(t, diffPatches, "app/templates/web.yaml"))
		})
	}
}

// A dependency without metadata makes subchartContexts panic while walking the
// tree, so this only passes while an empty render rule set skips building the
// context at all.
func TestResolvePatches_WithoutRenderPatchesSkipsRenderContext(t *testing.T) {
	parent := &v2chart.Chart{
		Metadata: &v2chart.Metadata{Name: "app"},
		Files:    []*chartcommon.File{{Name: "patches.yaml", Data: []byte("diffPatches:\n- patch: .\n")}},
	}
	parent.AddDependency(&v2chart.Chart{})

	chart, err := helmchart.NewAccessor(parent)
	require.NoError(t, err)

	patches, err := spec.ResolvePatches(context.Background(), chart, aiRenderedValues(), spec.ResolvePatchesOptions{})
	require.NoError(t, err)

	require.NotEmpty(t, patches.Diff)
	require.Empty(t, patches.Render)
}
