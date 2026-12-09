package plan

import (
	"encoding/json"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/release"
)

func TestUpdateReleaseConfigRoundTripAndFailurePlan(t *testing.T) {
	revision := release.Revision{Name: "app", Namespace: "test-namespace", Version: 7}
	config := &OperationConfigUpdateRelease{Release: &release.VersionedRelease{Accessor: lo.Must(helmrel.NewAccessor(&helmrelease.Release{
		Name: revision.Name, Namespace: revision.Namespace, Version: revision.Version,
		Info: &helmrelease.Info{Status: helmreleasecommon.StatusPendingInstall},
	}))}}

	data, err := json.Marshal(config)
	require.NoError(t, err)

	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &fields))
	assert.Equal(t, []string{"release"}, lo.Keys(fields))

	config = &OperationConfigUpdateRelease{}
	require.NoError(t, json.Unmarshal(data, config))
	require.NotNil(t, config.Release)

	assert.Equal(t, releaseID(revision.Namespace, revision.Name, revision.Version), config.ID())
	assert.Equal(t, releaseIDHuman(revision.Namespace, revision.Name, revision.Version), config.IDHuman())

	info := &ReleaseInfo{MustFailOnFailedDeploy: true, Release: config.Release, Revision: revision}

	for _, status := range []OperationStatus{OperationStatusCompleted, OperationStatusPending} {
		t.Run(string(status), func(t *testing.T) {
			op := &Operation{Type: OperationTypeUpdateRelease, Version: OperationVersionUpdateRelease, Category: OperationCategoryRelease, Status: status, Config: config}
			failurePlan, err := BuildFailurePlan(buildTestPlan([]*Operation{op}, nil), nil, []*ReleaseInfo{info}, BuildFailurePlanOptions{})
			require.NoError(t, err)

			if status != OperationStatusCompleted {
				assert.Empty(t, meaningfulOperationIDs(failurePlan))

				return
			}

			require.Equal(t, []string{op.ID()}, meaningfulOperationIDs(failurePlan))
			failedOp, found := failurePlan.Operation(op.ID())
			require.True(t, found)

			failedConfig := failedOp.Config.(*OperationConfigUpdateRelease)
			assert.Equal(t, string(helmreleasecommon.StatusFailed), failedConfig.Release.Accessor.Status())
			assert.Equal(t, string(helmreleasecommon.StatusPendingInstall), config.Release.Accessor.Status())
		})
	}
}
