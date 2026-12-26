package plan_test

import (
	"context"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/werf/kubedog/pkg/dyntracker/statestore"
	"github.com/werf/nelm/v2/pkg/common"
	"github.com/werf/nelm/v2/pkg/kube"
	"github.com/werf/nelm/v2/pkg/kube/fake"
	"github.com/werf/nelm/v2/pkg/plan"
	"github.com/werf/nelm/v2/pkg/resource"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

const (
	readyDepReleaseName      = "test-release"
	readyDepReleaseNamespace = "test-namespace"
)

func TestReadyDependencyCrossStageDoesNotForceTracking(t *testing.T) {
	target := readyDepInstallableResource(
		readyDepConfigMapSpec("target", readyDepReleaseNamespace, nil),
		statestore.NonBlocking,
		statestore.IgnoreAndContinueDeployProcess,
	)

	dependent := readyDepInstallableResource(
		readyDepConfigMapSpec("dependent", readyDepReleaseNamespace, nil),
		statestore.WaitUntilResourceReady,
		statestore.FailWholeDeployProcessImmediately,
	)
	dependent.DeployConditions = map[common.On][]common.Stage{
		common.InstallOnInstall:  {common.StagePostInstall},
		common.InstallOnUpgrade:  {common.StagePostInstall},
		common.InstallOnRollback: {common.StagePostInstall},
	}
	dependent.ManualDependencies = []*resource.Dependency{
		{
			ResourceMatcher: &spec.ResourceMatcher{
				Names:  []string{"target"},
				Groups: []string{""},
				Kinds:  []string{"ConfigMap"},
			},
			ResourceState: common.ResourceStateReady,
		},
	}

	infos := buildReadyDepInfos(t, target, dependent, nil)

	targetInfo := findInfo(t, infos.Installable, "target")
	require.False(t, targetInfo.MustTrackReadiness,
		"a cross-stage state=ready dep must not force tracking, since no ordering edge can form")
	require.Equal(t, statestore.IgnoreAndContinueDeployProcess, targetInfo.FailMode,
		"fail mode must remain the resource's own value when not forced")
}

func TestReadyDependencyDoesNotForceCRDTarget(t *testing.T) {
	crdInfo := &plan.InstallableResourceInfo{
		ResourceMeta: &spec.ResourceMeta{
			Name:             "widgets.example.com",
			GroupVersionKind: schema.GroupVersionKind{Group: "apiextensions.k8s.io", Version: "v1", Kind: "CustomResourceDefinition"},
		},
		LocalResource: &resource.InstallableResource{},
		MustInstall:   plan.ResourceInstallTypeCreate,
		Stage:         common.StagePrePreInstall,
	}

	// A Namespace also deploys in pre-pre-install, so it shares a stage with a CRD and can carry
	// a ready dependency targeting one; the CRD must still be excluded from forced tracking.
	dependentInfo := &plan.InstallableResourceInfo{
		ResourceMeta: &spec.ResourceMeta{
			Name:             "my-namespace",
			GroupVersionKind: schema.GroupVersionKind{Version: "v1", Kind: "Namespace"},
		},
		LocalResource: &resource.InstallableResource{
			ManualDependencies: []*resource.Dependency{
				{
					ResourceMatcher: &spec.ResourceMatcher{
						Names:  []string{"widgets.example.com"},
						Groups: []string{"apiextensions.k8s.io"},
						Kinds:  []string{"CustomResourceDefinition"},
					},
					ResourceState: common.ResourceStateReady,
				},
			},
		},
		Stage: common.StagePrePreInstall,
	}

	plan.ForceReadinessTrackingForReadyDependencyTargets([]*plan.InstallableResourceInfo{crdInfo, dependentInfo})

	require.False(t, crdInfo.MustTrackReadiness,
		"a CRD target must never be forced to track even when a same-stage dependent selects it")
	require.NotEqual(t, statestore.FailWholeDeployProcessImmediately, crdInfo.FailMode)
}

func TestReadyDependencyDoesNotForceExternalDependencyTarget(t *testing.T) {
	target := readyDepInstallableResource(
		readyDepConfigMapSpec("target", readyDepReleaseNamespace, nil),
		statestore.NonBlocking,
		statestore.IgnoreAndContinueDeployProcess,
	)

	dependent := readyDepInstallableResource(
		readyDepConfigMapSpec("dependent", readyDepReleaseNamespace, nil),
		statestore.WaitUntilResourceReady,
		statestore.FailWholeDeployProcessImmediately,
	)
	dependent.ManualDependencies = []*resource.Dependency{
		{
			ResourceMatcher: &spec.ResourceMatcher{
				Names:      []string{"target"},
				Namespaces: []string{""},
				Groups:     []string{""},
				Versions:   []string{"v1"},
				Kinds:      []string{"ConfigMap"},
			},
			ResourceState: common.ResourceStateReady,
			External:      true,
			MinMatches:    common.DefaultExternalDependencyMinMatches,
			MaxMatches:    common.DefaultExternalDependencyMaxMatches,
		},
	}

	infos := buildReadyDepInfos(t, target, dependent, nil)

	targetInfo := findInfo(t, infos.Installable, "target")
	require.False(t, targetInfo.MustTrackReadiness,
		"an external ready-dependency is tracked by its own operation and must not force a same-named local resource")
	require.Equal(t, statestore.IgnoreAndContinueDeployProcess, targetInfo.FailMode,
		"the local resource must keep its chart-authored fail mode")
}

func TestReadyDependencyDoesNotForceSkipCreateAbsentTarget(t *testing.T) {
	target := readyDepInstallableResource(
		readyDepConfigMapSpec("target", readyDepReleaseNamespace, nil),
		statestore.NonBlocking,
		statestore.IgnoreAndContinueDeployProcess,
	)
	target.ResourcePolicies = []common.ResourcePolicy{common.ResourcePolicySkipCreate}
	dependent := readyDependentResource("target", "")

	infos := buildReadyDepInfos(t, target, dependent, nil)

	targetInfo := findInfo(t, infos.Installable, "target")
	require.Equal(t, plan.ResourceInstallTypeNone, targetInfo.MustInstall)
	require.Nil(t, targetInfo.GetResult, "target is absent")
	require.False(t, targetInfo.MustTrackReadiness,
		"an absent skip-create target that will never be created must not be force-tracked")
	require.Equal(t, statestore.IgnoreAndContinueDeployProcess, targetInfo.FailMode,
		"fail mode must remain the resource's own value when not forced")
}

func TestReadyDependencyDoesNotForceTrackingWhenDependentUnchanged(t *testing.T) {
	targetSpec := readyDepConfigMapSpec("target", readyDepReleaseNamespace, nil)
	target := readyDepInstallableResource(targetSpec, statestore.WaitUntilResourceReady, statestore.IgnoreAndContinueDeployProcess)

	dependentSpec := readyDepConfigMapSpec("dependent", readyDepReleaseNamespace, nil)
	dependent := readyDependentResource("target", "")

	infos := buildReadyDepInfos(t, target, dependent, func(cf *fake.ClientFactory) {
		readyDepCreateInCluster(t, cf, targetSpec)
		readyDepCreateInCluster(t, cf, dependentSpec)
	})

	targetInfo := findInfo(t, infos.Installable, "target")
	require.Equal(t, plan.ResourceInstallTypeNone, targetInfo.MustInstall, "target must be an unchanged no-op")
	require.Equal(t, plan.ResourceInstallTypeNone, findInfo(t, infos.Installable, "dependent").MustInstall, "dependent must be an unchanged no-op")
	require.False(t, targetInfo.MustTrackReadiness, "unchanged target of an unchanged dependent must not be tracked")
	require.Equal(t, statestore.IgnoreAndContinueDeployProcess, targetInfo.FailMode,
		"fail mode must remain the resource's own value when not forced")

	p, err := plan.BuildPlan(context.Background(), infos, plan.BuildPlanOptions{})
	require.NoError(t, err)
	require.False(t, plan.PlanTriggersRelease(p), "a no-op deploy must not trigger a new release revision")
}

func TestReadyDependencyDoesNotForceUnmatchedTarget(t *testing.T) {
	target := readyDepInstallableResource(
		readyDepConfigMapSpec("target", readyDepReleaseNamespace, nil),
		statestore.NonBlocking,
		statestore.IgnoreAndContinueDeployProcess,
	)
	dependent := readyDependentResource("some-other-name", "")

	infos := buildReadyDepInfos(t, target, dependent, nil)

	targetInfo := findInfo(t, infos.Installable, "target")
	require.False(t, targetInfo.MustTrackReadiness, "NonBlocking target not selected by any dep stays untracked")
	require.Equal(t, statestore.IgnoreAndContinueDeployProcess, targetInfo.FailMode,
		"fail mode must remain the resource's own value when not forced")
}

func TestReadyDependencyForcesTrackingOnChartAuthoredNonBlockingTarget(t *testing.T) {
	target := readyDepInstallableResource(
		readyDepConfigMapSpec("target", readyDepReleaseNamespace, map[string]string{
			"werf.io/track-termination-mode": "NonBlocking",
			"werf.io/fail-mode":              "IgnoreAndContinueDeployProcess",
		}),
		statestore.NonBlocking,
		statestore.IgnoreAndContinueDeployProcess,
	)
	dependent := readyDependentResource("target", "")

	infos := buildReadyDepInfos(t, target, dependent, nil)

	targetInfo := findInfo(t, infos.Installable, "target")
	require.True(t, targetInfo.MustTrackReadiness)
	require.Equal(t, statestore.FailWholeDeployProcessImmediately, targetInfo.FailMode)
}

func TestReadyDependencyForcesTrackingOnLegacyPatchedTarget(t *testing.T) {
	target := readyDepInstallableResource(
		readyDepConfigMapSpec("target", readyDepReleaseNamespace, nil),
		statestore.NonBlocking,
		statestore.IgnoreAndContinueDeployProcess,
	)
	dependent := readyDependentResource("target", "")

	infos := buildReadyDepInfos(t, target, dependent, nil)

	targetInfo := findInfo(t, infos.Installable, "target")
	require.True(t, targetInfo.MustTrackReadiness, "NonBlocking target selected by state=ready dep must be tracked")
	require.Equal(t, statestore.FailWholeDeployProcessImmediately, targetInfo.FailMode)
}

func TestReadyDependencyForcesTrackingOnUnchangedTargetAfterFailedRelease(t *testing.T) {
	targetSpec := readyDepConfigMapSpec("target", readyDepReleaseNamespace, nil)
	target := readyDepInstallableResource(targetSpec, statestore.NonBlocking, statestore.IgnoreAndContinueDeployProcess)

	dependentSpec := readyDepConfigMapSpec("dependent", readyDepReleaseNamespace, nil)
	dependent := readyDependentResource("target", "")

	cf, err := fake.NewClientFactory(context.Background())
	require.NoError(t, err)

	readyDepCreateInCluster(t, cf, targetSpec)
	readyDepCreateInCluster(t, cf, dependentSpec)

	infos, err := plan.BuildResourceInfos(
		context.Background(),
		common.DeployTypeUpgrade,
		plan.TestResources(t, common.DeployTypeUpgrade, readyDepReleaseName, readyDepReleaseNamespace, []*resource.InstallableResource{target, dependent}, nil),
		true,
		cf,
		plan.BuildResourceInfosOptions{NetworkParallelism: 10},
	)
	require.NoError(t, err)

	dependentInfo := findInfo(t, infos.Installable, "dependent")
	require.Equal(t, plan.ResourceInstallTypeNone, dependentInfo.MustInstall, "dependent must be an unchanged no-op")
	require.True(t, dependentInfo.MustTrackReadiness, "existing dependent must be tracked after a failed release")

	targetInfo := findInfo(t, infos.Installable, "target")
	require.Equal(t, plan.ResourceInstallTypeNone, targetInfo.MustInstall, "target must be an unchanged no-op")
	require.True(t, targetInfo.MustTrackReadiness, "target of a tracked dependent must be tracked")
	require.Equal(t, statestore.FailWholeDeployProcessImmediately, targetInfo.FailMode)
}

func TestReadyDependencyForcesTrackingOnUnchangedTargetOfChangedDependent(t *testing.T) {
	targetSpec := readyDepConfigMapSpec("target", readyDepReleaseNamespace, nil)
	target := readyDepInstallableResource(targetSpec, statestore.NonBlocking, statestore.IgnoreAndContinueDeployProcess)
	dependent := readyDependentResource("target", "")

	staleDependentSpec := readyDepConfigMapSpec("dependent", readyDepReleaseNamespace, nil)
	require.NoError(t, unstructured.SetNestedField(staleDependentSpec.Unstruct.Object, "stale", "data", "key"))

	infos := buildReadyDepInfos(t, target, dependent, func(cf *fake.ClientFactory) {
		readyDepCreateInCluster(t, cf, targetSpec)
		readyDepCreateInCluster(t, cf, staleDependentSpec)
	})

	targetInfo := findInfo(t, infos.Installable, "target")
	require.Equal(t, plan.ResourceInstallTypeNone, targetInfo.MustInstall, "target must be an unchanged no-op")
	require.Equal(t, plan.ResourceInstallTypeUpdate, findInfo(t, infos.Installable, "dependent").MustInstall, "dependent must be updated")
	require.True(t, targetInfo.MustTrackReadiness, "unchanged target must be tracked when a changed dependent waits for its readiness")
	require.Equal(t, statestore.FailWholeDeployProcessImmediately, targetInfo.FailMode)

	p, err := plan.BuildPlan(context.Background(), infos, plan.BuildPlanOptions{})
	require.NoError(t, err)

	trackOp := findTrackReadinessOp(t, p, "target")
	updateDependentOp, found := lo.Find(p.Operations(), func(op *plan.Operation) bool {
		cfg, ok := op.Config.(*plan.OperationConfigUpdate)

		return ok && cfg.ResourceSpec.Name == "dependent"
	})
	require.True(t, found, "update op for dependent not found")
	require.True(t, planHasEdge(t, p, trackOp.ID(), updateDependentOp.ID()),
		"target track-readiness must precede dependent update (ready-dependency edge)")
}

func TestReadyDependencyProducesEdgeAndRetainsTrackingWithNoFinalTracking(t *testing.T) {
	target := readyDepInstallableResource(
		readyDepConfigMapSpec("target", readyDepReleaseNamespace, nil),
		statestore.NonBlocking,
		statestore.IgnoreAndContinueDeployProcess,
	)
	dependent := readyDependentResource("target", "")

	infos := buildReadyDepInfos(t, target, dependent, nil)

	p, err := plan.BuildPlan(context.Background(), infos, plan.BuildPlanOptions{NoFinalTracking: true})
	require.NoError(t, err)

	trackOp := findTrackReadinessOp(t, p, "target")
	createDependentOp := findCreateOp(t, p, "dependent")
	createTargetOp := findCreateOp(t, p, "target")

	require.True(t, planHasEdge(t, p, createTargetOp.ID(), trackOp.ID()),
		"target create must precede its track-readiness op")
	require.True(t, planHasEdge(t, p, trackOp.ID(), createDependentOp.ID()),
		"target track-readiness must precede dependent create (ready-dependency edge)")

	cfg := trackOp.Config.(*plan.OperationConfigTrackReadiness)
	require.Equal(t, statestore.FailWholeDeployProcessImmediately, cfg.FailMode,
		"forced readiness op must fail the whole deploy despite IgnoreAndContinue annotation")
}

func TestReadyDependencyReleaseNamespaceSelectorProducesEdge(t *testing.T) {
	cf, err := fake.NewClientFactory(context.Background())
	require.NoError(t, err)

	targetSpec := readyDepConfigMapSpec("target", readyDepReleaseNamespace, nil)
	target, err := resource.NewInstallableResource(context.Background(), targetSpec, nil, readyDepReleaseNamespace, resource.InstallableResourceOptions{})
	require.NoError(t, err)

	dependentSpec := readyDepConfigMapSpec("dependent", readyDepReleaseNamespace, map[string]string{
		"werf.io/deploy-dependency-target": "state=ready,version=v1,kind=ConfigMap,name=target,namespace=" + readyDepReleaseNamespace,
	})
	dependent, err := resource.NewInstallableResource(context.Background(), dependentSpec, nil, readyDepReleaseNamespace, resource.InstallableResourceOptions{})
	require.NoError(t, err)

	resources := plan.TestResources(t, common.DeployTypeInitial, readyDepReleaseName, readyDepReleaseNamespace, []*resource.InstallableResource{target, dependent}, nil)
	infos, err := plan.BuildResourceInfos(context.Background(), common.DeployTypeInitial, resources, false, cf, plan.BuildResourceInfosOptions{NetworkParallelism: 10})
	require.NoError(t, err)

	p, err := plan.BuildPlan(context.Background(), infos, plan.BuildPlanOptions{NoFinalTracking: true})
	require.NoError(t, err)

	trackOp := findTrackReadinessOp(t, p, "target")
	createDependentOp := findCreateOp(t, p, "dependent")

	require.True(t, planHasEdge(t, p, trackOp.ID(), createDependentOp.ID()),
		"a namespace=<release-ns> selector must normalize to the target's empty namespace and produce the ready-dependency edge")
}

func readyDependentResource(targetName, targetNamespace string) *resource.InstallableResource {
	res := readyDepInstallableResource(
		readyDepConfigMapSpec("dependent", readyDepReleaseNamespace, nil),
		statestore.WaitUntilResourceReady,
		statestore.FailWholeDeployProcessImmediately,
	)
	res.ManualDependencies = []*resource.Dependency{
		{
			ResourceMatcher: &spec.ResourceMatcher{
				Names:      []string{targetName},
				Namespaces: []string{targetNamespace},
				Groups:     []string{""},
				Kinds:      []string{"ConfigMap"},
			},
			ResourceState: common.ResourceStateReady,
		},
	}

	return res
}

func buildReadyDepInfos(t *testing.T, target, dependent *resource.InstallableResource, prepare func(cf *fake.ClientFactory)) *plan.ResourceInfos {
	t.Helper()

	cf, err := fake.NewClientFactory(context.Background())
	require.NoError(t, err)

	if prepare != nil {
		prepare(cf)
	}

	resources := plan.TestResources(t, common.DeployTypeInitial, readyDepReleaseName, readyDepReleaseNamespace, []*resource.InstallableResource{target, dependent}, nil)
	infos, err := plan.BuildResourceInfos(context.Background(), common.DeployTypeInitial, resources, false, cf, plan.BuildResourceInfosOptions{NetworkParallelism: 10})
	require.NoError(t, err)

	return infos
}

func findCreateOp(t *testing.T, p *plan.Plan, name string) *plan.Operation {
	t.Helper()

	op, found := lo.Find(p.Operations(), func(op *plan.Operation) bool {
		cfg, ok := op.Config.(*plan.OperationConfigCreate)

		return ok && cfg.ResourceSpec.Name == name
	})
	require.Truef(t, found, "create op for %q not found", name)

	return op
}

func findInfo(t *testing.T, infos []*plan.InstallableResourceInfo, name string) *plan.InstallableResourceInfo {
	t.Helper()

	info, found := lo.Find(infos, func(i *plan.InstallableResourceInfo) bool {
		return i.Name == name
	})
	require.Truef(t, found, "info for %q not found", name)

	return info
}

func findTrackReadinessOp(t *testing.T, p *plan.Plan, name string) *plan.Operation {
	t.Helper()

	op, found := lo.Find(p.Operations(), func(op *plan.Operation) bool {
		cfg, ok := op.Config.(*plan.OperationConfigTrackReadiness)

		return ok && cfg.ResourceMeta.Name == name
	})
	require.Truef(t, found, "track-readiness op for %q not found", name)

	return op
}

func planHasEdge(t *testing.T, p *plan.Plan, fromID, toID string) bool {
	t.Helper()

	adjMap, err := p.Graph.AdjacencyMap()
	require.NoError(t, err)

	_, ok := adjMap[fromID][toID]

	return ok
}

func readyDepConfigMapSpec(name, namespace string, annotations map[string]string) *spec.ResourceSpec {
	meta := map[string]interface{}{
		"name":      name,
		"namespace": namespace,
		"annotations": map[string]interface{}{
			"meta.helm.sh/release-name":      readyDepReleaseName,
			"meta.helm.sh/release-namespace": readyDepReleaseNamespace,
		},
		"labels": map[string]interface{}{
			"app.kubernetes.io/managed-by": "Helm",
		},
	}

	anns := meta["annotations"].(map[string]interface{})
	for k, v := range annotations {
		anns[k] = v
	}

	resSpec := spec.NewResourceSpec(&unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "ConfigMap",
			"metadata":   meta,
			"data":       map[string]interface{}{"key": "value"},
		},
	}, namespace, spec.ResourceSpecOptions{})
	resSpec.Unstruct.SetNamespace(namespace)

	return resSpec
}

func readyDepCreateInCluster(t *testing.T, cf *fake.ClientFactory, resSpec *spec.ResourceSpec) {
	t.Helper()

	_, err := cf.KubeClient().Create(context.Background(), resSpec, kube.KubeClientCreateOptions{
		DefaultNamespace: readyDepReleaseNamespace,
	})
	require.NoError(t, err)
}

func readyDepInstallableResource(resSpec *spec.ResourceSpec, trackTermination statestore.TrackTerminationMode, failMode statestore.FailMode) *resource.InstallableResource {
	return &resource.InstallableResource{
		ResourceSpec:                    resSpec,
		Ownership:                       common.OwnershipRelease,
		FailMode:                        failMode,
		NoActivityTimeout:               4 * time.Minute,
		ShowLogsOnlyForNumberOfReplicas: 1,
		TrackTerminationMode:            trackTermination,
		Weight:                          lo.ToPtr(0),
		DeployConditions: map[common.On][]common.Stage{
			common.InstallOnInstall:  {common.StageInstall},
			common.InstallOnUpgrade:  {common.StageInstall},
			common.InstallOnRollback: {common.StageInstall},
		},
	}
}
