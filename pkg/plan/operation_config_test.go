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

func TestUpdateReleaseIdentityAcrossRepresentations(t *testing.T) {
	revision := release.Revision{Name: "app", Namespace: "test-namespace", Version: 7}
	for _, stateOnly := range []bool{false, true} {
		t.Run(lo.Ternary(stateOnly, "state", "full"), func(t *testing.T) {
			config := &OperationConfigUpdateRelease{}

			info := &ReleaseInfo{MustFailOnFailedDeploy: true}
			if stateOnly {
				state := &release.RevisionState{Status: helmreleasecommon.StatusPendingInstall}
				config.ReleaseName, config.ReleaseNamespace, config.ReleaseRevision, config.State = revision.Name, revision.Namespace, revision.Version, state
				info.Revision, info.State = revision, state

				data, err := json.Marshal(config)
				require.NoError(t, err)

				config = &OperationConfigUpdateRelease{}
				require.NoError(t, json.Unmarshal(data, config))
				require.NotNil(t, config.State)
				assert.Equal(t, helmreleasecommon.StatusPendingInstall, config.State.Status)
			} else {
				config.Release = &release.VersionedRelease{Accessor: lo.Must(helmrel.NewAccessor(&helmrelease.Release{
					Name: revision.Name, Namespace: revision.Namespace, Version: revision.Version,
					Info: &helmrelease.Info{Status: helmreleasecommon.StatusPendingInstall},
				}))}
				data, err := json.Marshal(config)
				require.NoError(t, err)

				var fields map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(data, &fields))
				assert.NotContains(t, fields, "revision")
				assert.NotContains(t, fields, "state")

				config = &OperationConfigUpdateRelease{}
				require.NoError(t, json.Unmarshal(data, config))
				require.NotNil(t, config.Release)
				info.Release = config.Release
			}

			assert.Equal(t, releaseID(revision.Namespace, revision.Name, revision.Version), config.ID())
			assert.Equal(t, releaseIDHuman(revision.Namespace, revision.Name, revision.Version), config.IDHuman())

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
					if stateOnly {
						assert.Equal(t, helmreleasecommon.StatusFailed, failedConfig.State.Status)
						assert.Equal(t, helmreleasecommon.StatusPendingInstall, config.State.Status)
					} else {
						assert.Equal(t, string(helmreleasecommon.StatusFailed), failedConfig.Release.Accessor.Status())
						assert.Equal(t, string(helmreleasecommon.StatusPendingInstall), config.Release.Accessor.Status())
					}
				})
			}
		})
	}
}
