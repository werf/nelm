package plan

import (
	"context"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/werf/nelm/v2/pkg/common"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/kube"
	"github.com/werf/nelm/v2/pkg/kube/fake"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

// carrierConfigMapSpec is a ConfigMap spec owned by the release, as BuildResources produces.
func carrierConfigMapSpec(t *testing.T, name, namespace string, annotations map[string]string) *spec.ResourceSpec {
	t.Helper()

	unstruct := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata": map[string]interface{}{
			"name": name,
			"annotations": map[string]interface{}{
				"meta.helm.sh/release-name":      "release",
				"meta.helm.sh/release-namespace": namespace,
				"app.kubernetes.io/managed-by":   "Helm",
			},
			"labels": map[string]interface{}{
				"app.kubernetes.io/managed-by": "Helm",
			},
		},
		"data": map[string]interface{}{"key": "value"},
	}}
	for k, v := range annotations {
		unstruct.SetAnnotations(lo.Assign(unstruct.GetAnnotations(), map[string]string{k: v}))
	}

	resSpec := spec.NewResourceSpec(unstruct, namespace, spec.ResourceSpecOptions{})
	resSpec.Unstruct.SetNamespace(namespace)

	return resSpec
}

func TestResourceInfosCarryAnalysisResults(t *testing.T) {
	cf, err := fake.NewClientFactory(context.Background())
	require.NoError(t, err)

	resources, err := resource.BuildResources(context.Background(),
		common.DeployTypeInitial, testResources(t, common.DeployTypeInitial, "release", "default", nil, nil).Release,
		[]*spec.ResourceSpec{carrierConfigMapSpec(t, "old", "default", nil)},
		[]*spec.ResourceSpec{carrierConfigMapSpec(t, "cm", "default", nil)},
		nil, resource.BuildResourcesOptions{},
	)
	require.NoError(t, err)

	infos, err := BuildResourceInfos(context.Background(), common.DeployTypeInitial, resources, false, cf, BuildResourceInfosOptions{})
	require.NoError(t, err)

	assert.Same(t, resources.Release, infos.Release)
	require.Len(t, infos.Installable, 1)
	assert.Equal(t, "cm", infos.Installable[0].Name)
	assert.Equal(t, ResourceInstallTypeCreate, infos.Installable[0].MustInstall)
	require.Len(t, infos.Deletable, 1)
	assert.Equal(t, "old", infos.Deletable[0].Name)
	assert.Empty(t, infos.Releases, "release infos are attached by the caller")

	relInfos, err := BuildReleaseInfos(context.Background(), common.DeployTypeInitial, nil, infos.Release)
	require.NoError(t, err)

	infos.Releases = relInfos

	p, err := BuildPlan(context.Background(), infos, BuildPlanOptions{})
	require.NoError(t, err)
	assert.True(t, PlanTriggersRelease(p))
}

func TestBuildPlanReadsNoPredecessorArchives(t *testing.T) {
	newRel := newTestReleaseForPlan(t.Context(), t, "myrelease", "test-ns", 3, helmreleasecommon.StatusPendingUpgrade)

	// A multipart predecessor that was read without its archive: every group but the archive is
	// served, an archive read fails the test.
	loader := &resourcesOnlyLoader{}
	deployed := release.NewReleaseFromRevision(t.Context(), release.Metadata{Name: "myrelease", Namespace: "test-ns", Version: 1, Status: helmreleasecommon.StatusDeployed.String()}, loader)
	_, err := deployed.ResourceSpecs(context.Background())
	require.NoError(t, err)

	relInfos, err := BuildReleaseInfos(context.Background(), common.DeployTypeUpgrade, []*release.Release{deployed}, newRel)
	require.NoError(t, err)

	infos := resourceInfosFor(newRel, nil, nil, relInfos)

	p, err := BuildPlan(context.Background(), infos, BuildPlanOptions{})
	require.NoError(t, err)
	assert.Zero(t, loader.archiveReads, "building the plan must not read predecessor archives")

	_, err = BuildFailurePlan(t.Context(), p, infos, BuildFailurePlanOptions{})
	require.NoError(t, err)
	assert.Zero(t, loader.archiveReads, "building the failure plan must not read predecessor archives")

	_, err = CalculatePlannedChanges(infos)
	require.NoError(t, err)
	assert.Zero(t, loader.archiveReads, "calculating changes must not read predecessor archives")
}

func TestBuildResourceInfosCleansRuntimeMetadataFromCarrier(t *testing.T) {
	cf, err := fake.NewClientFactory(context.Background())
	require.NoError(t, err)

	runtimeAnnotations := map[string]string{"runtime.example.com/key": "value"}

	resources, err := resource.BuildResources(context.Background(),
		common.DeployTypeUpgrade, testResources(t, common.DeployTypeUpgrade, "release", "default", nil, nil).Release,
		[]*spec.ResourceSpec{carrierConfigMapSpec(t, "cm", "default", runtimeAnnotations)},
		[]*spec.ResourceSpec{carrierConfigMapSpec(t, "cm", "default", nil)},
		nil, resource.BuildResourcesOptions{RuntimeAnnotations: runtimeAnnotations},
	)
	require.NoError(t, err)
	require.Len(t, resources.Installable, 1)

	// The live object carries the runtime annotation the carrier records; it is applied at apply
	// time and must not count as drift.
	_, err = cf.KubeClient().Create(context.Background(), carrierConfigMapSpec(t, "cm", "default", runtimeAnnotations), kube.KubeClientCreateOptions{DefaultNamespace: "default"})
	require.NoError(t, err)

	infos, err := BuildResourceInfos(context.Background(), common.DeployTypeUpgrade, resources, false, cf, BuildResourceInfosOptions{})
	require.NoError(t, err)
	require.Len(t, infos.Installable, 1)
	assert.Equal(t, ResourceInstallTypeNone, infos.Installable[0].MustInstall, "runtime metadata of the carrier must be excluded from the diff")
}

func TestResourceInfosReleaseDrivesDeployTypeAndNamespace(t *testing.T) {
	cf, err := fake.NewClientFactory(context.Background())
	require.NoError(t, err)

	uninstalling := newTestReleaseForPlan(t.Context(), t, "release", "ns-a", 2, helmreleasecommon.StatusUninstalling)

	infos, err := BuildResourceInfos(context.Background(), common.DeployTypeUninstall, &resource.Resources{Release: uninstalling}, false, cf, BuildResourceInfosOptions{})
	require.NoError(t, err)
	assert.Same(t, uninstalling, infos.Release)

	p, err := BuildPlan(context.Background(), infos, BuildPlanOptions{})
	require.NoError(t, err)
	assert.Equal(t, "ns-a", infos.Release.Namespace(), "the namespace for dependency resolution comes from the carrier's release")
	assert.NotNil(t, p)
}
