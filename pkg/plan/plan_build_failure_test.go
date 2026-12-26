package plan

import (
	"context"
	"sort"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/werf/nelm/v2/pkg/common"
	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/test"
)

func TestBuildFailurePlan(t *testing.T) {
	failedRelease := test.NewRelease(t.Context(), t, &helmrelease.Release{
		Name:      "test-release",
		Namespace: "test-namespace",
		Version:   1,
		Info:      &helmrelease.Info{Status: helmreleasestatus.StatusPendingInstall},
	})
	failedReleaseID := releaseID("test-namespace", "test-release", 1)

	for _, tt := range []struct {
		name               string
		failedPlanOps      []*Operation
		installableInfos   []*InstallableResourceInfo
		releaseInfos       []*ReleaseInfo
		expectedOperations []string
	}{
		{
			name:             "deletes a resource whose readiness tracking failed",
			failedPlanOps:    []*Operation{trackReadinessTestOp("a", OperationStatusFailed)},
			installableInfos: []*InstallableResourceInfo{installableInfoToDeleteOnFailedInstall("a")},
			expectedOperations: []string{
				OperationID(OperationTypeDelete, OperationVersionDelete, 0, "test-namespace::ConfigMap:a"),
				OperationID(OperationTypeTrackAbsence, OperationVersionTrackAbsence, 0, "test-namespace::ConfigMap:a"),
			},
		},
		{
			name:               "keeps a resource whose readiness tracking succeeded",
			failedPlanOps:      []*Operation{trackReadinessTestOp("a", OperationStatusCompleted)},
			installableInfos:   []*InstallableResourceInfo{installableInfoToDeleteOnFailedInstall("a")},
			expectedOperations: []string{},
		},
		{
			name:               "keeps a resource whose readiness tracking was dropped from the failed plan",
			installableInfos:   []*InstallableResourceInfo{installableInfoToDeleteOnFailedInstall("a")},
			expectedOperations: []string{},
		},
		{
			name:               "keeps a resource that must not be deleted on failed install",
			failedPlanOps:      []*Operation{trackReadinessTestOp("a", OperationStatusFailed)},
			installableInfos:   []*InstallableResourceInfo{installableInfoNamed("a", ResourceInstallTypeApply)},
			expectedOperations: []string{},
		},
		{
			name: "keeps a resource that was already deleted on successful install",
			failedPlanOps: []*Operation{
				trackReadinessTestOp("a", OperationStatusFailed),
				deleteTestOp("a", OperationStatusCompleted),
			},
			installableInfos:   []*InstallableResourceInfo{installableInfoToDeleteOnAnyOutcome("a")},
			expectedOperations: []string{},
		},
		{
			name: "deletes a resource whose delete on successful install never ran",
			failedPlanOps: []*Operation{
				trackReadinessTestOp("a", OperationStatusFailed),
				deleteTestOp("a", OperationStatusPending),
			},
			installableInfos: []*InstallableResourceInfo{installableInfoToDeleteOnAnyOutcome("a")},
			expectedOperations: []string{
				OperationID(OperationTypeDelete, OperationVersionDelete, 0, "test-namespace::ConfigMap:a"),
				OperationID(OperationTypeTrackAbsence, OperationVersionTrackAbsence, 0, "test-namespace::ConfigMap:a"),
			},
		},
		{
			name: "deletes only the resources that failed",
			failedPlanOps: []*Operation{
				trackReadinessTestOp("a", OperationStatusFailed),
				trackReadinessTestOp("b", OperationStatusCompleted),
			},
			installableInfos: []*InstallableResourceInfo{
				installableInfoToDeleteOnFailedInstall("a"),
				installableInfoToDeleteOnFailedInstall("b"),
			},
			expectedOperations: []string{
				OperationID(OperationTypeDelete, OperationVersionDelete, 0, "test-namespace::ConfigMap:a"),
				OperationID(OperationTypeTrackAbsence, OperationVersionTrackAbsence, 0, "test-namespace::ConfigMap:a"),
			},
		},
		{
			name:          "fails a release created by the failed plan",
			failedPlanOps: []*Operation{createReleaseTestOp(failedRelease, OperationStatusCompleted)},
			releaseInfos:  []*ReleaseInfo{{Release: failedRelease, MustFailOnFailedDeploy: true}},
			expectedOperations: []string{
				OperationID(OperationTypeUpdateRelease, OperationVersionUpdateRelease, 0, failedReleaseID),
			},
		},
		{
			name:          "fails a release updated by the failed plan",
			failedPlanOps: []*Operation{updateReleaseTestOp(failedRelease, OperationStatusCompleted)},
			releaseInfos:  []*ReleaseInfo{{Release: failedRelease, MustFailOnFailedDeploy: true}},
			expectedOperations: []string{
				OperationID(OperationTypeUpdateRelease, OperationVersionUpdateRelease, 0, failedReleaseID),
			},
		},
		{
			name:               "keeps a release that the failed plan never created",
			failedPlanOps:      []*Operation{createReleaseTestOp(failedRelease, OperationStatusPending)},
			releaseInfos:       []*ReleaseInfo{{Release: failedRelease, MustFailOnFailedDeploy: true}},
			expectedOperations: []string{},
		},
		{
			name:               "keeps a release that must not fail on a failed deploy",
			failedPlanOps:      []*Operation{createReleaseTestOp(failedRelease, OperationStatusCompleted)},
			releaseInfos:       []*ReleaseInfo{{Release: failedRelease}},
			expectedOperations: []string{},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			failurePlan, err := BuildFailurePlan(t.Context(), buildTestPlan(tt.failedPlanOps, nil), resourceInfosFor(failedRelease, tt.installableInfos, nil, tt.releaseInfos), BuildFailurePlanOptions{})
			require.NoError(t, err)

			assert.Equal(t, tt.expectedOperations, meaningfulOperationIDs(failurePlan))
		})
	}
}

func TestBuildFailurePlanAfterPlanWithoutFinalTracking(t *testing.T) {
	app := realInstallableInfo("app", common.StageInstall)
	hook := realInstallableInfo("hook", common.StagePostInstall)
	hook.MustDeleteOnFailedInstall = true

	infos := resourceInfosFor(newTestReleaseForPlan(t.Context(), t, "app", "default", 1, helmreleasestatus.StatusPendingInstall), []*InstallableResourceInfo{app, hook}, nil, nil)

	failedPlan, err := BuildPlan(context.Background(), infos, BuildPlanOptions{NoFinalTracking: true})
	require.NoError(t, err)

	appTrackOp := lo.Must(failedPlan.Operation(OperationID(OperationTypeTrackReadiness, OperationVersionTrackReadiness, 0, app.ID())))
	appTrackOp.Status = OperationStatusFailed

	_, found := failedPlan.Operation(OperationID(OperationTypeTrackReadiness, OperationVersionTrackReadiness, 0, hook.ID()))
	require.False(t, found)

	failurePlan, err := BuildFailurePlan(t.Context(), failedPlan, infos, BuildFailurePlanOptions{NoFinalTracking: true})
	require.NoError(t, err)

	assert.Empty(t, meaningfulOperationIDs(failurePlan))
}

func TestUninstallPlanAndFailurePlanUseProjectedRelease(t *testing.T) {
	revision := release.Metadata{Name: "app", Namespace: "test-ns", Version: 2, Status: helmreleasestatus.StatusDeployed.String()}
	loader := &resourcesOnlyLoader{}
	stored := release.NewReleaseFromRevision(t.Context(), revision, loader)
	_, err := stored.ResourceSpecs(context.Background())
	require.NoError(t, err)

	infos, err := BuildUninstallReleaseInfos(context.Background(), []release.Metadata{revision}, stored)
	require.NoError(t, err)
	uninstall, err := BuildPlan(context.Background(), resourceInfosFor(stored, nil, nil, infos), BuildPlanOptions{})
	require.NoError(t, err)

	relID := releaseID(revision.Namespace, revision.Name, revision.Version)
	updateOpID := OperationID(OperationTypeUpdateRelease, OperationVersionUpdateRelease, 0, relID)
	deleteOpID := OperationID(OperationTypeDeleteRelease, OperationVersionDeleteRelease, 0, relID)

	predMap, err := uninstall.Graph.PredecessorMap()
	require.NoError(t, err)
	assert.Equal(t, []string{stageOperationID(common.StageInit, common.StageStartSuffix)}, lo.Keys(predMap[updateOpID]))
	assert.Equal(t, []string{stageOperationID(common.StageFinal, common.StageStartSuffix)}, lo.Keys(predMap[deleteOpID]), "the revision is deleted only after every resource stage completed")

	updateOp, found := uninstall.Operation(updateOpID)
	require.True(t, found)

	uninstallingConfig := updateOp.Config.(*OperationConfigUpdateRelease)
	assert.Equal(t, helmreleasestatus.StatusUninstalling, uninstallingConfig.Release.Status())
	assert.Equal(t, helmreleasestatus.StatusDeployed, infos[0].Release.Status())

	updateOp.Status = OperationStatusCompleted

	failure, err := BuildFailurePlan(t.Context(), uninstall, resourceInfosFor(stored, nil, nil, infos), BuildFailurePlanOptions{})
	require.NoError(t, err)
	require.Equal(t, []string{updateOpID}, meaningfulOperationIDs(failure))

	failedOp, found := failure.Operation(updateOpID)
	require.True(t, found)

	failedConfig := failedOp.Config.(*OperationConfigUpdateRelease)
	assert.Equal(t, helmreleasestatus.StatusFailed, failedConfig.Release.Status())
	assert.Equal(t, revision.Version, failedConfig.Release.Version())
	assert.Zero(t, loader.archiveReads)
}

func createReleaseTestOp(rel *release.Release, status OperationStatus) *Operation {
	return &Operation{
		Type:     OperationTypeCreateRelease,
		Version:  OperationVersionCreateRelease,
		Category: OperationCategoryRelease,
		Status:   status,
		Config:   &OperationConfigCreateRelease{Release: rel},
	}
}

func deleteTestOp(name string, status OperationStatus) *Operation {
	return &Operation{
		Type:     OperationTypeDelete,
		Version:  OperationVersionDelete,
		Category: OperationCategoryResource,
		Status:   status,
		Config:   &OperationConfigDelete{ResourceMeta: makeResourceMeta(name, "test-namespace", gvkConfigMap)},
	}
}

func meaningfulOperationIDs(p *Plan) []string {
	ids := lo.FilterMap(p.Operations(), func(op *Operation, _ int) (string, bool) {
		return op.ID(), op.Category != OperationCategoryMeta
	})

	sort.Strings(ids)

	return ids
}

func trackReadinessTestOp(name string, status OperationStatus) *Operation {
	return &Operation{
		Type:     OperationTypeTrackReadiness,
		Version:  OperationVersionTrackReadiness,
		Category: OperationCategoryTrack,
		Status:   status,
		Config:   &OperationConfigTrackReadiness{ResourceMeta: makeResourceMeta(name, "test-namespace", gvkConfigMap)},
	}
}

func updateReleaseTestOp(rel *release.Release, status OperationStatus) *Operation {
	return &Operation{
		Type:     OperationTypeUpdateRelease,
		Version:  OperationVersionUpdateRelease,
		Category: OperationCategoryRelease,
		Status:   status,
		Config:   &OperationConfigUpdateRelease{Release: rel},
	}
}
