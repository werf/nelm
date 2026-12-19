package action

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	helmchart "github.com/werf/nelm/v2/pkg/helm/pkg/chart"
	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	v2chart "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func TestRenderContextFor_MarksOnlyTheRootChartAsRoot(t *testing.T) {
	cache := &v2chart.Chart{Metadata: &v2chart.Metadata{Name: "cache", Version: "4.5.6"}}
	parent := &v2chart.Chart{Metadata: &v2chart.Metadata{Name: "app", Version: "1.2.3"}}
	parent.AddDependency(cache)

	accessor, err := helmchart.NewAccessor(parent)
	require.NoError(t, err)

	renderContext, err := renderContextFor(accessor, map[string]interface{}{"Values": map[string]interface{}{}})
	require.NoError(t, err)

	require.Equal(t, true, renderContext.Chart.(map[string]interface{})["IsRoot"])
	require.Equal(t, false, renderContext.Subcharts["app/charts/cache"].Chart.(map[string]interface{})["IsRoot"])
}

func TestRenderContextFor_NoSubchartsLeavesNoEntries(t *testing.T) {
	accessor, err := helmchart.NewAccessor(&v2chart.Chart{Metadata: &v2chart.Metadata{Name: "app"}})
	require.NoError(t, err)

	withChart, err := renderContextFor(accessor, map[string]interface{}{})
	require.NoError(t, err)
	require.Empty(t, withChart.Subcharts)

	withoutChart, err := renderContextFor(nil, map[string]interface{}{})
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

	renderContext, err := renderContextFor(accessor, renderedValues)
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
	_, err := resolveDiffPatches(nil, true, nil, spec.Patches{
		Diff: []spec.Patch{{Patch: `.x = $Values.a`}},
	})
	require.ErrorContains(t, err, "only available in renderPatches")
}

func TestResolveDiffPatches_SkipsRenderPatches(t *testing.T) {
	chart := aiChartWithPatches(t, "app", "diffPatches:\n- patch: .order += [\"chart\"]\nplanDisplayPatches:\n- patch: .order += [\"chart\"]\nrenderPatches:\n- patch: .order += [\"chart\"]\n")

	patches, err := resolveDiffPatches(chart, false, nil, spec.Patches{})
	require.NoError(t, err)

	require.NotEmpty(t, patches.Diff)
	require.Empty(t, patches.PlanDisplay)
	require.Empty(t, patches.Render)
}

func TestResolvePatches_DefaultPatchesDisableKeepsLegacyPatches(t *testing.T) {
	chart := aiChartWithPatches(t, "app", "renderPatches:\n- patch: .order += [\"chart\"]\n")

	legacy := spec.Patches{Render: []spec.Patch{{Patch: `.order += ["legacy"]`}}}

	patches, err := resolvePatches(chart, true, nil, legacy, aiRenderedValues())
	require.NoError(t, err)

	require.Equal(t, []interface{}{"legacy"}, aiApplyOrder(t, patches.Render, "app/templates/web.yaml"))
}

func TestResolvePatches_FailsOnUnsupportedWerfDataAPIVersion(t *testing.T) {
	chart, err := helmchart.NewAccessor(&v2chart.Chart{
		Metadata:      &v2chart.Metadata{Name: "app"},
		WerfDataFiles: []*chartcommon.File{{Name: ".werf-data/metadata.yaml", Data: []byte("apiVersion: v3\n")}},
	})
	require.NoError(t, err)

	_, err = resolveDiffPatches(chart, false, nil, spec.Patches{})
	require.ErrorContains(t, err, `unsupported .werf-data/metadata.yaml apiVersion "v3"`)
}

func TestResolvePatches_InvalidLegacyPatchFailsClosed(t *testing.T) {
	_, err := resolvePatches(nil, true, nil, spec.Patches{
		Render: []spec.Patch{{Patch: "del(.spec.replicas"}},
	}, aiRenderedValues())
	require.ErrorContains(t, err, "compile render patches")
}

func TestResolvePatches_InvalidLegacyPlanDisplayPatchFailsClosed(t *testing.T) {
	_, err := resolvePatches(nil, true, nil, spec.Patches{
		PlanDisplay: []spec.Patch{{Patch: "del(.spec.replicas"}},
	}, aiRenderedValues())
	require.ErrorContains(t, err, "compile plan display patches")
}

func TestResolvePatches_PlanDisplayPatchesRejectRenderContextVariables(t *testing.T) {
	_, err := resolvePatches(nil, true, nil, spec.Patches{
		PlanDisplay: []spec.Patch{{Patch: `.x = $Values.a`}},
	}, aiRenderedValues())
	require.ErrorContains(t, err, "only available in renderPatches")
}

func TestResolvePatches_LegacyPatchesAppliedLast(t *testing.T) {
	chart := aiChartWithPatches(t, "app", "diffPatches:\n- patch: .order += [\"chart\"]\nplanDisplayPatches:\n- patch: .order += [\"chart\"]\nrenderPatches:\n- patch: .order += [\"chart\"]\n")
	patchesFile := aiWritePatchesFile(t, "diffPatches:\n- patch: .order += [\"file\"]\nplanDisplayPatches:\n- patch: .order += [\"file\"]\nrenderPatches:\n- patch: .order += [\"file\"]\n")

	legacy := spec.Patches{
		Diff:        []spec.Patch{{Patch: `.order += ["legacy"]`}},
		PlanDisplay: []spec.Patch{{Patch: `.order += ["legacy"]`}},
		Render:      []spec.Patch{{Patch: `.order += ["legacy"]`}},
	}

	patches, err := resolvePatches(chart, false, []string{patchesFile}, legacy, aiRenderedValues())
	require.NoError(t, err)

	require.Equal(t, []interface{}{"chart", "file", "legacy"}, aiApplyOrder(t, patches.Diff, "app/templates/web.yaml"))
	require.Equal(t, []interface{}{"chart", "file", "legacy"}, aiApplyOrder(t, patches.PlanDisplay, "app/templates/web.yaml"))
	require.Equal(t, []interface{}{"chart", "file", "legacy"}, aiApplyOrder(t, patches.Render, "app/templates/web.yaml"))
}

func TestResolvePatches_LegacyPatchesScopeViaMatchCharts(t *testing.T) {
	legacy := spec.Patches{
		Render: []spec.Patch{{
			Match: spec.ResourceMatcher{Charts: []string{"app/charts/cache"}},
			Patch: `.order += ["legacy"]`,
		}},
	}

	patches, err := resolvePatches(nil, true, nil, legacy, aiRenderedValues())
	require.NoError(t, err)

	require.Equal(t, []interface{}{"legacy"}, aiApplyOrder(t, patches.Render, "app/charts/cache/templates/redis.yaml"))
	require.Empty(t, aiApplyOrder(t, patches.Render, "app/templates/web.yaml"))
}

func TestResolvePatches_RejectsMissingRenderedValues(t *testing.T) {
	chart := aiChartWithPatches(t, "app", "renderPatches:\n- patch: .order += [\"chart\"]\n")

	_, err := resolvePatches(chart, false, nil, spec.Patches{}, nil)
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

	_, err = resolvePatches(chart, false, nil, spec.Patches{}, aiRenderedValues())
	require.NoError(t, err)

	_, err = chartMetadataWerfData(chart)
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
			patchesFile := aiWritePatchesFile(t, "diffPatches:\n- patch: .order += [\"file\"]\nplanDisplayPatches:\n- patch: .order += [\"file\"]\nrenderPatches:\n- patch: .order += [\"file\"]\n")
			legacy := spec.Patches{
				Diff:        []spec.Patch{{Patch: `.order += ["legacy"]`}},
				PlanDisplay: []spec.Patch{{Patch: `.order += ["legacy"]`}},
				Render:      []spec.Patch{{Patch: `.order += ["legacy"]`}},
			}

			patches, err := resolvePatches(chart, tt.callerDefaultDisable, []string{patchesFile}, legacy, aiRenderedValues())
			require.NoError(t, err)
			require.Equal(t, tt.want, aiApplyOrder(t, patches.Render, "app/templates/web.yaml"))
			require.Equal(t, tt.want, aiApplyOrder(t, patches.PlanDisplay, "app/templates/web.yaml"))
			require.Equal(t, tt.want, aiApplyOrder(t, patches.Diff, "app/templates/web.yaml"))

			diffPatches, err := resolveDiffPatches(chart, tt.callerDefaultDisable, []string{patchesFile}, legacy)
			require.NoError(t, err)
			require.Equal(t, tt.want, aiApplyOrder(t, diffPatches.Diff, "app/templates/web.yaml"))
			require.Empty(t, diffPatches.PlanDisplay)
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

	patches, err := resolvePatches(chart, false, nil, spec.Patches{}, aiRenderedValues())
	require.NoError(t, err)

	require.NotEmpty(t, patches.Diff)
	require.Empty(t, patches.Render)
}

func TestSetEnvUntilRestore(t *testing.T) {
	const (
		name      = "NELM_TEST_SET_ENV_UNTIL_RESTORE"
		otherName = "NELM_TEST_SET_ENV_UNTIL_RESTORE_OTHER"
	)

	t.Run("previously set to empty", func(t *testing.T) {
		t.Setenv(name, "")

		setEnvUntilRestore(name, "new")()

		value, isSet := os.LookupEnv(name)
		assert.True(t, isSet)
		assert.Empty(t, value)
	})

	t.Run("empty override is a no-op", func(t *testing.T) {
		t.Setenv(name, "previous")

		restore := setEnvUntilRestore(name, "")
		assert.Equal(t, "previous", os.Getenv(name))

		t.Setenv(name, "changed")
		restore()
		assert.Equal(t, "changed", os.Getenv(name))
	})

	t.Run("nested distinct keys", func(t *testing.T) {
		t.Setenv(name, "previous")
		t.Setenv(otherName, "")
		require.NoError(t, os.Unsetenv(otherName))

		restoreName := setEnvUntilRestore(name, "new")
		restoreOtherName := setEnvUntilRestore(otherName, "other")

		assert.Equal(t, "new", os.Getenv(name))
		assert.Equal(t, "other", os.Getenv(otherName))

		restoreOtherName()
		restoreName()

		assert.Equal(t, "previous", os.Getenv(name))

		_, isOtherSet := os.LookupEnv(otherName)
		assert.False(t, isOtherSet)
	})

	t.Run("error return", func(t *testing.T) {
		t.Setenv(name, "previous")

		err := func() error {
			defer setEnvUntilRestore(name, "new")()

			return errors.New("action failed")
		}()
		require.Error(t, err)

		assert.Equal(t, "previous", os.Getenv(name))
	})

	t.Run("recovered panic", func(t *testing.T) {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))

		assert.Panics(t, func() {
			defer setEnvUntilRestore(name, "new")()

			panic("action panicked")
		})

		_, isSet := os.LookupEnv(name)
		assert.False(t, isSet)
	})
}

func aiApplyOrder(t *testing.T, patches []*spec.CompiledPatch, filePath string) []interface{} {
	t.Helper()

	obj := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "apps/v1",
		"kind":       "Deployment",
		"metadata":   map[string]interface{}{"name": "web"},
		"order":      []interface{}{},
	}}

	meta := &spec.ResourceMeta{
		Name:             "web",
		GroupVersionKind: schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"},
		FilePath:         filePath,
	}

	out, err := spec.ApplyPatches(context.Background(), patches, meta, "prod", obj, spec.ApplyPatchesOptions{})
	require.NoError(t, err)

	order, ok := out.Object["order"].([]interface{})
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
			{Name: "patches.yaml", Data: []byte("diffPatches:\n- patch: .order += [\"chart\"]\nplanDisplayPatches:\n- patch: .order += [\"chart\"]\nrenderPatches:\n- patch: .order += [\"chart\"]\n")},
		},
		WerfDataFiles: []*chartcommon.File{
			{Name: ".werf-data/metadata.yaml", Data: []byte(metadata)},
			{Name: ".werf-data/patches/0", Data: []byte("diffPatches:\n- patch: .order += [\"publish-0\"]\nplanDisplayPatches:\n- patch: .order += [\"publish-0\"]\nrenderPatches:\n- patch: .order += [\"publish-0\"]\n")},
			{Name: ".werf-data/patches/1", Data: []byte("diffPatches:\n- patch: .order += [\"publish-1\"]\nplanDisplayPatches:\n- patch: .order += [\"publish-1\"]\nrenderPatches:\n- patch: .order += [\"publish-1\"]\n")},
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
