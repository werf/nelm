package plan

import (
	"context"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/werf/nelm/v2/pkg/common"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/release"
)

func TestBuildPlan_DeleteReleaseUsesRevisionWithoutReleaseBody(t *testing.T) {
	info := &ReleaseInfo{
		Must: ReleaseTypeDelete,
		Revision: release.Metadata{
			Name:      "myrelease",
			Namespace: "test-ns",
			Status:    helmreleasecommon.StatusSuperseded.String(),
			Version:   2,
		},
	}
	require.Nil(t, info.Release, "a delete info must plan without a release body")

	infos := resourceInfosFor(newTestReleaseForPlan(t.Context(), t, "myrelease", "test-ns", 3, helmreleasecommon.StatusPendingUpgrade), nil, nil, []*ReleaseInfo{info})

	builtPlan, err := BuildPlan(context.Background(), infos, BuildPlanOptions{})
	require.NoError(t, err)

	deleteConfigs := lo.FilterMap(builtPlan.Operations(), func(op *Operation, _ int) (*OperationConfigDeleteRelease, bool) {
		cfg, ok := op.Config.(*OperationConfigDeleteRelease)

		return cfg, ok
	})
	require.Len(t, deleteConfigs, 1)

	assert.Equal(t, "myrelease", deleteConfigs[0].ReleaseName)
	assert.Equal(t, "test-ns", deleteConfigs[0].ReleaseNamespace)
	assert.Equal(t, 2, deleteConfigs[0].ReleaseRevision)
}

func TestBuildPlan_FailsStuckPendingRevisionOnlyInFinalStage(t *testing.T) {
	newRel := newTestReleaseForPlan(t.Context(), t, "myrelease", "test-ns", 3, helmreleasecommon.StatusPendingUpgrade)

	relInfos, err := BuildReleaseInfos(context.Background(), common.DeployTypeUpgrade, []*release.Release{
		newTestReleaseForPlan(t.Context(), t, "myrelease", "test-ns", 1, helmreleasecommon.StatusDeployed),
		newTestReleaseForPlan(t.Context(), t, "myrelease", "test-ns", 2, helmreleasecommon.StatusPendingUpgrade),
	}, newRel)
	require.NoError(t, err)

	infos := resourceInfosFor(newRel, nil, nil, relInfos)

	builtPlan, err := BuildPlan(context.Background(), infos, BuildPlanOptions{})
	require.NoError(t, err)

	failOpID := OperationID(OperationTypeUpdateRelease, OperationVersionUpdateRelease, 0, releaseID("test-ns", "myrelease", 2))
	failOp, found := builtPlan.Operation(failOpID)
	require.True(t, found)

	cfg, ok := failOp.Config.(*OperationConfigUpdateRelease)
	require.True(t, ok)
	assert.Equal(t, helmreleasecommon.StatusFailed, cfg.Release.Status())
	assert.Equal(t, 2, cfg.Release.Version())
	assert.True(t, cfg.IgnoreNotFound, "the history limit may prune the stuck revision when the new one is created")
	assert.True(t, cfg.KeepDeployedTimestamps, "the stuck revision was never deployed by this deploy")

	predMap, err := builtPlan.Graph.PredecessorMap()
	require.NoError(t, err)
	assert.Equal(t, []string{stageOperationID(common.StageFinal, common.StageStartSuffix)}, lo.Keys(predMap[failOpID]), "the stuck revision is marked failed only after every resource stage completed")

	failurePlan, err := BuildFailurePlan(t.Context(), builtPlan, infos, BuildFailurePlanOptions{})
	require.NoError(t, err)

	_, found = failurePlan.Operation(failOpID)
	assert.False(t, found, "a failed deploy must leave the stuck revision as is")
}

func TestBuildPlan_SupersedeIgnoresRevisionPrunedByHistoryLimit(t *testing.T) {
	newRel := newTestReleaseForPlan(t.Context(), t, "myrelease", "test-ns", 3, helmreleasecommon.StatusPendingUpgrade)

	relInfos, err := BuildReleaseInfos(context.Background(), common.DeployTypeUpgrade, []*release.Release{
		newTestReleaseForPlan(t.Context(), t, "myrelease", "test-ns", 1, helmreleasecommon.StatusDeployed),
		newTestReleaseForPlan(t.Context(), t, "myrelease", "test-ns", 2, helmreleasecommon.StatusDeployed),
	}, newRel)
	require.NoError(t, err)

	infos := resourceInfosFor(newRel, nil, nil, relInfos)

	builtPlan, err := BuildPlan(context.Background(), infos, BuildPlanOptions{})
	require.NoError(t, err)

	for _, version := range []int{1, 2} {
		supersedeOp, found := builtPlan.Operation(OperationID(OperationTypeUpdateRelease, OperationVersionUpdateRelease, 0, releaseID("test-ns", "myrelease", version)))
		require.True(t, found)

		cfg, ok := supersedeOp.Config.(*OperationConfigUpdateRelease)
		require.True(t, ok)
		assert.Equal(t, helmreleasecommon.StatusSuperseded, cfg.Release.Status())
		assert.True(t, cfg.IgnoreNotFound, "the history limit may prune the revision when the new one is created")
	}
}

func TestBuildReleaseInfos_FailsStuckPendingRevisions(t *testing.T) {
	for _, tt := range []struct {
		deployType common.DeployType
		newMust    ReleaseType
	}{
		{deployType: common.DeployTypeInstall, newMust: ReleaseTypeInstall},
		{deployType: common.DeployTypeUpgrade, newMust: ReleaseTypeUpgrade},
		{deployType: common.DeployTypeRollback, newMust: ReleaseTypeRollback},
	} {
		t.Run(string(tt.deployType), func(t *testing.T) {
			prevReleases := []*release.Release{
				newTestReleaseForPlan(t.Context(), t, "myrelease", "test-ns", 1, helmreleasecommon.StatusSuperseded),
				newTestReleaseForPlan(t.Context(), t, "myrelease", "test-ns", 2, helmreleasecommon.StatusPendingInstall),
				newTestReleaseForPlan(t.Context(), t, "myrelease", "test-ns", 3, helmreleasecommon.StatusFailed),
				newTestReleaseForPlan(t.Context(), t, "myrelease", "test-ns", 4, helmreleasecommon.StatusDeployed),
				newTestReleaseForPlan(t.Context(), t, "myrelease", "test-ns", 5, helmreleasecommon.StatusPendingUpgrade),
				newTestReleaseForPlan(t.Context(), t, "myrelease", "test-ns", 6, helmreleasecommon.StatusUninstalled),
				newTestReleaseForPlan(t.Context(), t, "myrelease", "test-ns", 7, helmreleasecommon.StatusPendingRollback),
			}
			newRel := newTestReleaseForPlan(t.Context(), t, "myrelease", "test-ns", 8, helmreleasecommon.StatusPendingUpgrade)

			infos, err := BuildReleaseInfos(context.Background(), tt.deployType, prevReleases, newRel)
			require.NoError(t, err)

			type versionMust struct {
				Must    ReleaseType
				Version int
			}

			assert.Equal(t, []versionMust{
				{Must: tt.newMust, Version: 8},
				{Must: ReleaseTypeFail, Version: 2},
				{Must: ReleaseTypeSupersede, Version: 4},
				{Must: ReleaseTypeFail, Version: 5},
				{Must: ReleaseTypeFail, Version: 7},
			}, lo.Map(infos, func(info *ReleaseInfo, _ int) versionMust {
				return versionMust{Must: info.Must, Version: info.Revision.Version}
			}))

			for _, info := range infos[1:] {
				assert.False(t, info.MustFailOnFailedDeploy, "a failed deploy must not touch revision %d", info.Revision.Version)
			}
		})
	}
}

func TestBuildReleaseInfos_FillsRevisionAndKeepsDeployedOnlySupersedes(t *testing.T) {
	prevReleases := []*release.Release{
		newTestReleaseForPlan(t.Context(), t, "myrelease", "test-ns", 1, helmreleasecommon.StatusSuperseded),
		newTestReleaseForPlan(t.Context(), t, "myrelease", "test-ns", 2, helmreleasecommon.StatusDeployed),
	}
	newRel := newTestReleaseForPlan(t.Context(), t, "myrelease", "test-ns", 3, helmreleasecommon.StatusPendingUpgrade)

	infos, err := BuildReleaseInfos(context.Background(), common.DeployTypeUpgrade, prevReleases, newRel)
	require.NoError(t, err)
	require.Len(t, infos, 2, "only the deployed previous revision is superseded")

	assert.Equal(t, ReleaseTypeUpgrade, infos[0].Must)
	assert.Equal(t, release.Metadata{
		Name:      "myrelease",
		Namespace: "test-ns",
		Status:    helmreleasecommon.StatusPendingUpgrade.String(),
		Version:   3,
	}, infos[0].Revision)
	require.NotNil(t, infos[0].Release)

	assert.Equal(t, ReleaseTypeSupersede, infos[1].Must)

	assert.Equal(t, release.Metadata{
		Name:      "myrelease",
		Namespace: "test-ns",
		Status:    helmreleasecommon.StatusDeployed.String(),
		Version:   2,
	}, infos[1].Revision)
	require.NotNil(t, infos[1].Release)
}

func TestBuildUninstallReleaseInfos_RejectsMissingOrMismatchedData(t *testing.T) {
	revisions := []release.Metadata{{Name: "myrelease", Namespace: "test-ns", Version: 1}, {Name: "myrelease", Namespace: "test-ns", Version: 2}}
	_, err := BuildUninstallReleaseInfos(context.Background(), revisions, nil)
	require.Error(t, err)

	mismatch := revisions[1]
	mismatch.Namespace = "other"
	_, err = BuildUninstallReleaseInfos(context.Background(), revisions, newTestReleaseForPlan(t.Context(), t, mismatch.Name, mismatch.Namespace, mismatch.Version, helmreleasecommon.StatusDeployed))
	require.ErrorContains(t, err, "identity does not match history")

	_, err = BuildUninstallReleaseInfos(context.Background(), revisions, newTestReleaseForPlan(t.Context(), t, "myrelease", "test-ns", 1, helmreleasecommon.StatusDeployed))
	require.ErrorContains(t, err, "revision 1 does not match the last revision 2")
}

func TestBuildUninstallReleaseInfos_UsesProjectedReleaseForLastRevision(t *testing.T) {
	revisions := []release.Metadata{{Name: "myrelease", Namespace: "test-ns", Version: 1}, {Name: "myrelease", Namespace: "test-ns", Version: 2}, {Name: "myrelease", Namespace: "test-ns", Version: 3}}
	revisions[2].Status = helmreleasecommon.StatusDeployed.String()
	loader := &resourcesOnlyLoader{}
	infos, err := BuildUninstallReleaseInfos(context.Background(), revisions, release.NewReleaseFromRevision(context.Background(), revisions[2], loader))
	require.NoError(t, err)
	require.Len(t, infos, 3)

	assert.Equal(t, ReleaseTypeDelete, infos[0].Must)
	assert.Nil(t, infos[0].Release, "delete op needs no release")
	assert.Equal(t, ReleaseTypeDelete, infos[1].Must)
	assert.Nil(t, infos[1].Release, "delete op needs no release")

	assert.Equal(t, ReleaseTypeUninstall, infos[2].Must)
	assert.True(t, infos[2].MustFailOnFailedDeploy)
	assert.Equal(t, revisions[2], infos[2].Revision)
	require.NotNil(t, infos[2].Release)
	assert.Equal(t, revisions[2].Version, infos[2].Release.Version())
	assert.Equal(t, helmreleasecommon.StatusDeployed, infos[2].Release.Status())
	assert.Zero(t, loader.archiveReads)
}
