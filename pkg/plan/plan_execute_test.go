package plan

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	v2release "github.com/werf/nelm/v2/pkg/helm/intern/release/v2"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	status "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	v1release "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/release"
)

func TestReadinessTrackerOptionsIgnoreLogs(t *testing.T) {
	for _, tt := range []struct {
		name             string
		opConfigIgnore   bool
		noPodLogs        bool
		expectIgnoreLogs bool
	}{
		{name: "logs enabled", opConfigIgnore: false, noPodLogs: false, expectIgnoreLogs: false},
		{name: "no-pod-logs at execution", opConfigIgnore: false, noPodLogs: true, expectIgnoreLogs: true},
		{name: "ignored in plan", opConfigIgnore: true, noPodLogs: false, expectIgnoreLogs: true},
		{name: "ignored in plan and at execution", opConfigIgnore: true, noPodLogs: true, expectIgnoreLogs: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			opConfig := &OperationConfigTrackReadiness{
				IgnoreLogs:              tt.opConfigIgnore,
				IgnoreLogsForContainers: []string{"sidecar"},
				SaveEvents:              true,
			}

			opts := readinessTrackerOptions(opConfig, time.Minute, tt.noPodLogs)

			assert.Equal(t, tt.expectIgnoreLogs, opts.IgnoreLogs)
			assert.Equal(t, tt.opConfigIgnore, opConfig.IgnoreLogs)
			assert.Equal(t, time.Minute, opts.Timeout)
			assert.Equal(t, []string{"sidecar"}, opts.IgnoreLogsForContainers)
			assert.True(t, opts.SaveEvents)
		})
	}
}

func TestV2PlanUpdatesOnlyPersistedState(t *testing.T) {
	ctx := t.Context()
	store, err := release.NewReleaseStorage(ctx, "ns", "memory", nil, release.ReleaseStorageOptions{})
	require.NoError(t, err)
	history, err := release.BuildHistory(ctx, "app", struct{ release.ReleaseStorager }{ReleaseStorager: store})
	require.NoError(t, err)

	persisted := &v1release.Release{Name: "app", Namespace: "ns", Version: 1, Info: &v1release.Info{Status: status.StatusPendingUpgrade}, Config: map[string]any{"exact": json.Number("9007199254740993")}}
	acc, err := helmrel.NewAccessor(persisted)
	require.NoError(t, err)
	require.NoError(t, history.CreateRelease(ctx, acc))

	persisted.Manifest = "changed after Create"

	require.NoError(t, store.Update(ctx, acc))

	planned := &v2release.Release{Name: "app", Namespace: "ns", Version: 1, Info: &v2release.Info{Status: status.StatusFailed, Description: "plan failed", LastDeployed: time.Unix(123, 0).UTC()}, Config: map[string]any{"unused": func() {}}}
	full, err := helmrel.NewAccessor(planned)
	require.NoError(t, err)

	op := &Operation{Config: &OperationConfigUpdateRelease{Release: &release.VersionedRelease{Accessor: full}, KeepDeployedTimestamps: true}}
	require.NoError(t, execOpUpdateRelease(ctx, op, history))
	got, err := history.Release(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, persisted.Manifest, got.Manifest())
	require.Equal(t, persisted.Config, got.Config())
	info := got.Releaser().(*v1release.Release).Info
	require.Equal(t, planned.Info.Status, info.Status)
	require.Equal(t, planned.Info.Description, info.Description)
	require.True(t, planned.Info.LastDeployed.Equal(info.LastDeployed))
}
