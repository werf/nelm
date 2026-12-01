package plan

import (
	"context"
	"sort"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/werf/nelm/v2/pkg/common"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/release"
)

func TestBuildFailurePlan(t *testing.T) {
	failedRelease := &release.VersionedRelease{
		Accessor: lo.Must(helmrel.NewAccessor(&helmrelease.Release{
			Name:      "test-release",
			Namespace: "test-namespace",
			Version:   1,
			Info:      &helmrelease.Info{Status: helmreleasestatus.StatusPendingInstall},
		})),
	}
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
			failurePlan, err := BuildFailurePlan(buildTestPlan(tt.failedPlanOps, nil), tt.installableInfos, tt.releaseInfos, BuildFailurePlanOptions{})
			require.NoError(t, err)

			assert.Equal(t, tt.expectedOperations, meaningfulOperationIDs(failurePlan))
		})
	}
}

func TestBuildFailurePlanAfterPlanWithoutFinalTracking(t *testing.T) {
	app := realInstallableInfo("app", common.StageInstall)
	hook := realInstallableInfo("hook", common.StagePostInstall)
	hook.MustDeleteOnFailedInstall = true

	failedPlan, err := BuildPlan(context.Background(), []*InstallableResourceInfo{app, hook}, nil, nil, "default", BuildPlanOptions{NoFinalTracking: true})
	require.NoError(t, err)

	appTrackOp := lo.Must(failedPlan.Operation(OperationID(OperationTypeTrackReadiness, OperationVersionTrackReadiness, 0, app.ID())))
	appTrackOp.Status = OperationStatusFailed

	_, found := failedPlan.Operation(OperationID(OperationTypeTrackReadiness, OperationVersionTrackReadiness, 0, hook.ID()))
	require.False(t, found)

	failurePlan, err := BuildFailurePlan(failedPlan, []*InstallableResourceInfo{app, hook}, nil, BuildFailurePlanOptions{NoFinalTracking: true})
	require.NoError(t, err)

	assert.Empty(t, meaningfulOperationIDs(failurePlan))
}

func createReleaseTestOp(rel *release.VersionedRelease, status OperationStatus) *Operation {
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

func updateReleaseTestOp(rel *release.VersionedRelease, status OperationStatus) *Operation {
	return &Operation{
		Type:     OperationTypeUpdateRelease,
		Version:  OperationVersionUpdateRelease,
		Category: OperationCategoryRelease,
		Status:   status,
		Config:   &OperationConfigUpdateRelease{Release: rel},
	}
}

func TestUninstallFailurePlanUsesStateWithoutReleaseBody(t *testing.T) {
	revision := release.Revision{Name: "app", Namespace: "test-ns", Version: 2}
	data := &release.RevisionData{Revision: revision, Multipart: true, Published: true, State: release.RevisionState{Status: helmreleasestatus.StatusDeployed}}
	infos, err := BuildUninstallReleaseInfos(context.Background(), []release.Revision{revision}, data)
	require.NoError(t, err)
	uninstall, err := BuildPlan(context.Background(), nil, nil, infos, revision.Namespace, BuildPlanOptions{})
	require.NoError(t, err)

	for _, op := range uninstall.Operations() {
		if op.Type == OperationTypeUpdateRelease {
			op.Status = OperationStatusCompleted
		}
	}

	var failure *Plan
	require.NotPanics(t, func() { failure, err = BuildFailurePlan(uninstall, nil, infos, BuildFailurePlanOptions{}) })
	require.NoError(t, err)

	var updates []*Operation
	for _, op := range failure.Operations() {
		if op.Type == OperationTypeUpdateRelease {
			updates = append(updates, op)
		}
	}

	require.Len(t, updates, 1)
	config := updates[0].Config.(*OperationConfigUpdateRelease)
	assert.Nil(t, config.Release)
	require.NotNil(t, config.State)
	assert.Equal(t, helmreleasestatus.StatusFailed, config.State.Status)
	assert.Equal(t, releaseID(revision.Namespace, revision.Name, revision.Version), config.ID())
}
