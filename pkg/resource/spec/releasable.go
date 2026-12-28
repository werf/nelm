package spec

import (
	"context"
	"encoding/base64"
	"fmt"
	"maps"
	"sort"

	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/werf/kubedog/pkg/dyntracker/statestore"
	"github.com/werf/nelm/v2/pkg/common"
	helmchart "github.com/werf/nelm/v2/pkg/helm/pkg/chart"
	"github.com/werf/nelm/v2/pkg/werfdata"
)

type BuildReleasableResourceSpecsOptions struct {
	// Chart is the chart the specs are rendered from: its .werf-data has annotations and labels.
	// Leave empty for the specs of a stored revision, which already have them.
	Chart            helmchart.Accessor
	ExtraAnnotations map[string]string
	ExtraLabels      map[string]string
	// RenderPatches are the compiled render rules, as ResolvePatches returns them.
	RenderPatches []*CompiledPatch
}

// BuildHelmCompatibleTrackingResourceSpecs returns copies of the specs on which tracking blocks the
// deployment only for hook Jobs and Pods, as Helm does.
func BuildHelmCompatibleTrackingResourceSpecs(ctx context.Context, releaseNamespace string, resources []*ResourceSpec) []*ResourceSpec {
	var result []*ResourceSpec
	for _, res := range resources {
		unstruct := res.Unstruct.DeepCopy()

		SetHelmCompatibleTracking(unstruct)

		result = append(result, NewResourceSpec(unstruct, releaseNamespace, ResourceSpecOptions{
			FilePath: res.FilePath,
			StoreAs:  res.StoreAs,
		}))
	}

	return result
}

// BuildReleasableResourceSpecs turns rendered specs into the ones that are stored in the release
// and deployed: Lists are expanded, render patches, annotations and labels are applied, Secret
// stringData is moved to data, and the specs are sorted. The caller's annotations and labels win
// over the chart's per key. The given specs are not modified.
func BuildReleasableResourceSpecs(ctx context.Context, releaseNamespace string, resources []*ResourceSpec, opts BuildReleasableResourceSpecsOptions) ([]*ResourceSpec, error) {
	werfData, err := werfdata.FromChartWithLegacyMetadata(opts.Chart)
	if err != nil {
		return nil, fmt.Errorf("get chart annotations and labels: %w", err)
	}

	expanded, err := expandResourceLists(releaseNamespace, resources)
	if err != nil {
		return nil, fmt.Errorf("expand resource lists: %w", err)
	}

	patched, err := BuildRenderPatchedResourceSpecs(ctx, releaseNamespace, expanded, opts.RenderPatches)
	if err != nil {
		return nil, fmt.Errorf("build render patched resource specs: %w", err)
	}

	annotations := lo.Assign(werfData.Metadata.ExtraAnnotations, opts.ExtraAnnotations)
	labels := lo.Assign(werfData.Metadata.ExtraLabels, opts.ExtraLabels)

	var releasable []*ResourceSpec
	for _, res := range patched {
		unstruct := res.Unstruct.DeepCopy()

		SetAnnotationsAndLabels(unstruct, annotations, labels)

		if err := moveSecretStringDataToData(unstruct); err != nil {
			return nil, fmt.Errorf("move stringData of resource %q to data: %w", res.IDHuman(), err)
		}

		releasable = append(releasable, NewResourceSpec(unstruct, releaseNamespace, ResourceSpecOptions{
			FilePath: res.FilePath,
			StoreAs:  res.StoreAs,
		}))
	}

	sort.SliceStable(releasable, func(i, j int) bool {
		return ResourceSpecSortHandler(releasable[i], releasable[j])
	})

	return releasable, nil
}

// SetHelmCompatibleTracking makes the tracking of obj non-blocking, unless it is a hook Job or Pod.
//
// TODO: get rid of it when patching is implemented or when Kubedog compaitiblity with Helm charts improved
func SetHelmCompatibleTracking(obj *unstructured.Unstructured) {
	existing := obj.GetAnnotations()

	if lo.HasKey(existing, "helm.sh/hook") && (obj.GetKind() == "Job" || obj.GetKind() == "Pod") {
		return
	}

	annotations := map[string]string{}
	if !lo.HasKey(existing, common.AnnotationKeyHumanFailMode) {
		annotations[common.AnnotationKeyHumanFailMode] = string(statestore.IgnoreAndContinueDeployProcess)
	}

	if !lo.HasKey(existing, common.AnnotationKeyHumanTrackTerminationMode) {
		annotations[common.AnnotationKeyHumanTrackTerminationMode] = string(statestore.NonBlocking)
	}

	SetAnnotationsAndLabels(obj, annotations, nil)
}

func SetAnnotationsAndLabels(obj *unstructured.Unstructured, annotations, labels map[string]string) {
	if len(annotations) > 0 {
		annos := obj.GetAnnotations()
		if annos == nil {
			annos = map[string]string{}
		}

		maps.Copy(annos, annotations)
		obj.SetAnnotations(annos)
	}

	if len(labels) > 0 {
		lbls := obj.GetLabels()
		if lbls == nil {
			lbls = map[string]string{}
		}

		maps.Copy(lbls, labels)
		obj.SetLabels(lbls)
	}
}

// A List is expanded one level only, and its items are stored as the List itself would be.
func expandResourceLists(releaseNamespace string, resources []*ResourceSpec) ([]*ResourceSpec, error) {
	var result []*ResourceSpec
	for _, res := range resources {
		if !res.Unstruct.IsList() {
			result = append(result, res)
			continue
		}

		if err := res.Unstruct.EachListItem(func(item runtime.Object) error {
			result = append(result, NewResourceSpec(item.(*unstructured.Unstructured), releaseNamespace, ResourceSpecOptions{
				FilePath: res.FilePath,
				StoreAs:  res.StoreAs,
			}))

			return nil
		}); err != nil {
			return nil, fmt.Errorf("iterate over items of list %q: %w", res.IDHuman(), err)
		}
	}

	return result, nil
}

// A Secret with data or stringData that are not string maps is left as it is, to be rejected by the
// cluster.
func moveSecretStringDataToData(obj *unstructured.Unstructured) error {
	if obj.GroupVersionKind().GroupKind() != (schema.GroupKind{Group: "", Kind: "Secret"}) {
		return nil
	}

	content := obj.UnstructuredContent()

	data, found, err := unstructured.NestedStringMap(content, "data")
	if err != nil {
		return nil
	}

	if !found || data == nil {
		data = map[string]string{}
	}

	stringData, found, err := unstructured.NestedStringMap(content, "stringData")
	if err != nil {
		return nil
	}

	if !found || stringData == nil {
		return nil
	}

	for key, val := range stringData {
		data[key] = base64.StdEncoding.EncodeToString([]byte(val))
	}

	if err := unstructured.SetNestedStringMap(content, data, "data"); err != nil {
		return fmt.Errorf("write .data: %w", err)
	}

	unstructured.RemoveNestedField(content, "stringData")

	return nil
}
