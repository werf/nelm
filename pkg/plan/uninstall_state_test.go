package plan

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/release"
)

func TestUninstallFailurePlanUsesStateWithoutReleaseBody(t *testing.T) {
	revision := release.Revision{Name: "app", Namespace: "test-ns", Version: 2}
	data := &release.RevisionData{Revision: revision, Multipart: true, Published: true, State: release.RevisionState{Status: helmreleasecommon.StatusDeployed}}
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
	assert.Equal(t, helmreleasecommon.StatusFailed, config.State.Status)
	assert.Equal(t, releaseID(revision.Namespace, revision.Name, revision.Version), config.ID())
}
