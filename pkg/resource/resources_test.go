package resource_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/werf/nelm/v2/pkg/common"
	"github.com/werf/nelm/v2/pkg/resource"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func TestBuildResourcesCarrier(t *testing.T) {
	onlyInLastDeployed := resourceSpecForCarrier(t, "only-in-last-deployed", nil)
	prev := []*spec.ResourceSpec{resourceSpecForCarrier(t, "kept", nil), resourceSpecForCarrier(t, "removed", nil)}
	newSpecs := []*spec.ResourceSpec{resourceSpecForCarrier(t, "kept", nil), resourceSpecForCarrier(t, "added", nil)}

	runtimeLabels := map[string]string{"runtime.example.com/label": "value"}
	runtimeAnnotations := map[string]string{"runtime.example.com/annotation": "value"}

	rel := testRelease(t, common.DeployTypeUpgrade)

	resources, err := resource.BuildResources(t.Context(), common.DeployTypeUpgrade, rel, prev, newSpecs, resource.BuildResourcesOptions{
		DeleteOnlyResSpecs: []*spec.ResourceSpec{onlyInLastDeployed},
		RuntimeLabels:      runtimeLabels,
		RuntimeAnnotations: runtimeAnnotations,
	})
	require.NoError(t, err)

	assert.Same(t, rel, resources.Release)

	// Every spec of both releases is analyzed as installable: the previous ones to be updated or
	// found unchanged, the new ones to be created.
	require.Len(t, resources.Installable, 2)
	assert.ElementsMatch(t, []string{"added", "kept"}, resourceNames(resources.Installable))

	// Every resource of the previous release is a deletion candidate, together with the delete-only
	// ones of the last deployed revision; the ones still present in the new release are sorted out
	// later, by their identities in the cluster.
	require.Len(t, resources.Deletable, 3)
	assert.ElementsMatch(t, []string{"kept", "only-in-last-deployed", "removed"}, deletableNames(resources.Deletable))

	assert.Equal(t, runtimeLabels, resources.RuntimeLabels)
	assert.Equal(t, runtimeAnnotations, resources.RuntimeAnnotations)

	for _, instRes := range resources.Installable {
		assert.Equal(t, "value", instRes.Unstruct.GetLabels()["runtime.example.com/label"], "runtime labels are applied to the runtime copies")
		assert.Equal(t, "value", instRes.Unstruct.GetAnnotations()["runtime.example.com/annotation"], "runtime annotations are applied to the runtime copies")
	}
}

func TestBuildResourcesCarrierUninstallKeepsInstallOnDeleteHooksOnly(t *testing.T) {
	prev := []*spec.ResourceSpec{
		resourceSpecForCarrier(t, "plain", nil),
		resourceSpecForCarrier(t, "install-on-delete", map[string]string{"werf.io/deploy-on": "delete"}),
	}

	resources, err := resource.BuildResources(t.Context(), common.DeployTypeUninstall, testRelease(t, common.DeployTypeUninstall), prev, nil, resource.BuildResourcesOptions{})
	require.NoError(t, err)

	// On uninstall the install-on-delete resource is applied as a hook and is deleted afterwards
	// by its own tracking, so it is not a plain deletable.
	require.Len(t, resources.Installable, 1)
	assert.Equal(t, "install-on-delete", resources.Installable[0].Name)
	require.Len(t, resources.Deletable, 1)
	assert.Equal(t, "plain", resources.Deletable[0].Name)
}

func TestBuildResourcesHelmCompatibleTracking(t *testing.T) {
	prev := []*spec.ResourceSpec{resourceSpecForCarrier(t, "install-on-delete", map[string]string{"werf.io/deploy-on": "delete"})}

	for _, enabled := range []bool{false, true} {
		resources, err := resource.BuildResources(t.Context(), common.DeployTypeUninstall, testRelease(t, common.DeployTypeUninstall), prev, nil, resource.BuildResourcesOptions{
			LegacyHelmCompatibleTracking: enabled,
		})
		require.NoError(t, err)
		require.Len(t, resources.Installable, 1)

		annotations := resources.Installable[0].Unstruct.GetAnnotations()
		assert.Equal(t, enabled, annotations[common.AnnotationKeyHumanTrackTerminationMode] != "")
		assert.Equal(t, enabled, annotations[common.AnnotationKeyHumanFailMode] != "")
		assert.NotContains(t, prev[0].Unstruct.GetAnnotations(), common.AnnotationKeyHumanFailMode, "tracking is applied to copies")
	}
}

func deletableNames(deletable []*resource.DeletableResource) []string {
	names := make([]string, 0, len(deletable))
	for _, res := range deletable {
		names = append(names, res.Name)
	}

	return names
}

func resourceNames(installable []*resource.InstallableResource) []string {
	names := make([]string, 0, len(installable))
	for _, res := range installable {
		names = append(names, res.Name)
	}

	return names
}

func resourceSpecForCarrier(t *testing.T, name string, annotations map[string]string) *spec.ResourceSpec {
	t.Helper()

	metadata := map[string]interface{}{"name": name}
	if len(annotations) > 0 {
		metadata["annotations"] = make(map[string]interface{}, len(annotations))
		for k, v := range annotations {
			metadata["annotations"].(map[string]interface{})[k] = v
		}
	}

	return spec.NewResourceSpec(&unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata":   metadata,
		"data":       map[string]interface{}{"key": "value"},
	}}, testReleaseNamespace, spec.ResourceSpecOptions{})
}
