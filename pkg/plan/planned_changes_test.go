package plan

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/werf/nelm/v2/pkg/common"
	"github.com/werf/nelm/v2/pkg/resource"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func TestCalculatePlannedChanges_BlindApplyReasonContainsDryApplyErr(t *testing.T) {
	localRes := lifecycleInstallable("cm", common.StageInit)
	info := &InstallableResourceInfo{
		ResourceMeta:  localRes.ResourceMeta,
		LocalResource: localRes,
		DryApplyErr:   fmt.Errorf("server-side dry-run apply resource: %w", fmt.Errorf("forbidden")),
		MustInstall:   ResourceInstallTypeApply,
	}

	changes, err := CalculatePlannedChanges(context.Background(), []*InstallableResourceInfo{info}, nil, CalculatePlannedChangesOptions{})
	require.NoError(t, err)

	require.Len(t, changes, 1)
	assert.Equal(t, "blind apply", changes[0].Type)
	assert.Equal(t, "error: server-side dry-run apply resource: forbidden", changes[0].Reason)
}

func TestCalculatePlannedChanges_PlanDisplayPatchesApplyToBothVersions(t *testing.T) {
	ctx := context.Background()

	live := planDisplayTestObject("ConfigMap", "cm", "prod",
		map[string]interface{}{"force-sync": "first", "team": "platform"},
		map[string]interface{}{"real": "before"})
	dryApply := planDisplayTestObject("ConfigMap", "cm", "prod",
		map[string]interface{}{"force-sync": "second", "team": "platform"},
		map[string]interface{}{"real": "after"})

	info := planDisplayUpdateInfo("ConfigMap", "cm", live, dryApply)

	patches, err := spec.CompilePatches([]spec.Patch{{
		Match: spec.ResourceMatcher{Kinds: []string{"ConfigMap"}, Namespaces: []string{"prod"}},
		Patch: `del(.metadata.annotations."force-sync")`,
	}})
	require.NoError(t, err)

	changes, err := CalculatePlannedChanges(ctx, []*InstallableResourceInfo{info}, nil, CalculatePlannedChangesOptions{
		PlanDisplayPatches: patches,
	})
	require.NoError(t, err)
	require.Len(t, changes, 1)
	require.Empty(t, info.ResourceMeta.Namespace)

	change := changes[0]
	require.NotContains(t, change.Before.GetAnnotations(), "force-sync")
	require.NotContains(t, change.After.GetAnnotations(), "force-sync")
	require.Equal(t, "platform", change.Before.GetAnnotations()["team"])
	require.Equal(t, "platform", change.After.GetAnnotations()["team"])

	require.Equal(t, "first", info.GetResult.GetAnnotations()["force-sync"])
	require.Equal(t, "second", info.DryApplyResult.GetAnnotations()["force-sync"])

	diff, err := change.UDiff(common.ResourceDiffOptions{})
	require.NoError(t, err)
	require.NotContains(t, diff, "force-sync")
	require.NotContains(t, diff, "first")
	require.NotContains(t, diff, "second")
	require.Contains(t, diff, "before")
	require.Contains(t, diff, "after")
}

func TestCalculatePlannedChanges_PlanDisplayPatchHidesInsignificantChange(t *testing.T) {
	ctx := context.Background()

	live := planDisplayTestObject("ConfigMap", "cm", "prod",
		map[string]interface{}{"force-sync": "first"},
		map[string]interface{}{"real": "same"})
	dryApply := planDisplayTestObject("ConfigMap", "cm", "prod",
		map[string]interface{}{"force-sync": "second"},
		map[string]interface{}{"real": "same"})

	patches, err := spec.CompilePatches([]spec.Patch{{
		Match: spec.ResourceMatcher{Names: []string{"cm"}},
		Patch: `del(.metadata.annotations."force-sync")`,
	}})
	require.NoError(t, err)

	changes, err := CalculatePlannedChanges(ctx, []*InstallableResourceInfo{planDisplayUpdateInfo("ConfigMap", "cm", live, dryApply)}, nil, CalculatePlannedChangesOptions{
		PlanDisplayPatches: patches,
	})
	require.NoError(t, err)
	require.Len(t, changes, 1)

	diff, err := changes[0].UDiff(common.ResourceDiffOptions{})
	require.NoError(t, err)
	require.Equal(t, HiddenInsignificantChanges, diff)
}

func TestCalculatePlannedChanges_PlanDisplayPatchesMatchSelectedResourcesOnly(t *testing.T) {
	ctx := context.Background()

	prodLive := planDisplayTestObject("ConfigMap", "prod-cm", "prod",
		map[string]interface{}{"force-sync": "first"}, map[string]interface{}{"real": "same"})
	prodDryApply := planDisplayTestObject("ConfigMap", "prod-cm", "prod",
		map[string]interface{}{"force-sync": "second"}, map[string]interface{}{"real": "same"})
	stagingLive := planDisplayTestObject("ConfigMap", "staging-cm", "staging",
		map[string]interface{}{"force-sync": "first"}, map[string]interface{}{"real": "same"})
	stagingDryApply := planDisplayTestObject("ConfigMap", "staging-cm", "staging",
		map[string]interface{}{"force-sync": "second"}, map[string]interface{}{"real": "same"})

	patches, err := spec.CompilePatches([]spec.Patch{{
		Match: spec.ResourceMatcher{Kinds: []string{"ConfigMap"}, Namespaces: []string{"prod"}},
		Patch: `del(.metadata.annotations."force-sync")`,
	}})
	require.NoError(t, err)

	changes, err := CalculatePlannedChanges(ctx, []*InstallableResourceInfo{
		planDisplayUpdateInfo("ConfigMap", "prod-cm", prodLive, prodDryApply),
		planDisplayUpdateInfo("ConfigMap", "staging-cm", stagingLive, stagingDryApply),
	}, nil, CalculatePlannedChangesOptions{PlanDisplayPatches: patches})
	require.NoError(t, err)
	require.Len(t, changes, 2)

	prodChange := resourceChangeByName(t, changes, "prod-cm")
	require.NotContains(t, prodChange.Before.GetAnnotations(), "force-sync")
	require.NotContains(t, prodChange.After.GetAnnotations(), "force-sync")

	stagingChange := resourceChangeByName(t, changes, "staging-cm")
	require.Equal(t, "first", stagingChange.Before.GetAnnotations()["force-sync"])
	require.Equal(t, "second", stagingChange.After.GetAnnotations()["force-sync"])
}

func TestCalculatePlannedChanges_PlanDisplayPatchesApplyToCreateAndDelete(t *testing.T) {
	ctx := context.Background()

	patches, err := spec.CompilePatches([]spec.Patch{{
		Match: spec.ResourceMatcher{Kinds: []string{"ConfigMap"}},
		Patch: `del(.data.noise)`,
	}})
	require.NoError(t, err)

	t.Run("create", func(t *testing.T) {
		meta := planDisplayTestMeta("ConfigMap", "new-cm")
		obj := planDisplayTestObject("ConfigMap", "new-cm", "prod", nil, map[string]interface{}{"noise": "x", "keep": "y"})
		info := &InstallableResourceInfo{
			ResourceMeta:  meta,
			LocalResource: &resource.InstallableResource{ResourceSpec: &spec.ResourceSpec{ResourceMeta: meta, Unstruct: obj}},
			MustInstall:   ResourceInstallTypeCreate,
		}

		changes, err := CalculatePlannedChanges(ctx, []*InstallableResourceInfo{info}, nil, CalculatePlannedChangesOptions{
			PlanDisplayPatches: patches,
		})
		require.NoError(t, err)
		require.Len(t, changes, 1)

		require.Nil(t, changes[0].Before)
		require.NotContains(t, changes[0].After.Object["data"].(map[string]interface{}), "noise")
		require.Equal(t, "y", changes[0].After.Object["data"].(map[string]interface{})["keep"])
		require.Contains(t, obj.Object["data"].(map[string]interface{}), "noise")
	})

	t.Run("delete", func(t *testing.T) {
		meta := planDisplayTestMeta("ConfigMap", "old-cm")
		obj := planDisplayTestObject("ConfigMap", "old-cm", "prod", nil, map[string]interface{}{"noise": "x", "keep": "y"})
		info := &DeletableResourceInfo{
			ResourceMeta: meta,
			GetResult:    obj,
			MustDelete:   true,
		}

		changes, err := CalculatePlannedChanges(ctx, nil, []*DeletableResourceInfo{info}, CalculatePlannedChangesOptions{
			PlanDisplayPatches: patches,
		})
		require.NoError(t, err)
		require.Len(t, changes, 1)

		require.Nil(t, changes[0].After)
		require.NotContains(t, changes[0].Before.Object["data"].(map[string]interface{}), "noise")
		require.Equal(t, "y", changes[0].Before.Object["data"].(map[string]interface{})["keep"])
		require.Contains(t, obj.Object["data"].(map[string]interface{}), "noise")
	})
}

func TestCalculatePlannedChanges_PlanDisplayPatchError(t *testing.T) {
	live := planDisplayTestObject("ConfigMap", "cm", "prod", nil, map[string]interface{}{"real": "before"})
	dryApply := planDisplayTestObject("ConfigMap", "cm", "prod", nil, map[string]interface{}{"real": "after"})

	patches, err := spec.CompilePatches([]spec.Patch{{Patch: `error("boom")`}})
	require.NoError(t, err)

	_, err = CalculatePlannedChanges(context.Background(), []*InstallableResourceInfo{planDisplayUpdateInfo("ConfigMap", "cm", live, dryApply)}, nil, CalculatePlannedChangesOptions{
		PlanDisplayPatches: patches,
	})
	require.ErrorContains(t, err, `apply plan display patches to resource "ConfigMap/cm"`)
	require.ErrorContains(t, err, "boom")
}

func planDisplayTestMeta(kind, name string) *spec.ResourceMeta {
	return &spec.ResourceMeta{
		Name:             name,
		GroupVersionKind: schema.GroupVersionKind{Group: "", Version: "v1", Kind: kind},
		FilePath:         "app/templates/" + name + ".yaml",
		Annotations:      map[string]string{},
		Labels:           map[string]string{},
	}
}

func planDisplayUpdateInfo(kind, name string, live, dryApply *unstructured.Unstructured) *InstallableResourceInfo {
	meta := planDisplayTestMeta(kind, name)

	return &InstallableResourceInfo{
		ResourceMeta:   meta,
		LocalResource:  &resource.InstallableResource{ResourceSpec: &spec.ResourceSpec{ResourceMeta: meta}},
		GetResult:      live,
		DryApplyResult: dryApply,
		MustInstall:    ResourceInstallTypeUpdate,
	}
}

func planDisplayTestObject(kind, name, namespace string, annotations, data map[string]interface{}) *unstructured.Unstructured {
	metadata := map[string]interface{}{"name": name}
	if namespace != "" {
		metadata["namespace"] = namespace
	}

	if annotations != nil {
		metadata["annotations"] = annotations
	}

	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1",
		"kind":       kind,
		"metadata":   metadata,
		"data":       data,
	}}
}

func resourceChangeByName(t *testing.T, changes []*ResourceChange, name string) *ResourceChange {
	t.Helper()

	for _, change := range changes {
		if change.ResourceMeta.Name == name {
			return change
		}
	}

	require.FailNowf(t, "resource change not found", "name: %s", name)

	return nil
}
