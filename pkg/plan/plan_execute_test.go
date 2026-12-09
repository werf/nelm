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

func TestExecUpdateReleaseOfMissingRevision(t *testing.T) {
	for _, tt := range []struct {
		name    string
		config  string
		wantErr bool
	}{
		{name: "supersede saved without ignoreNotFound", config: `{"release":{"version":"v2","release":{"name":"app","namespace":"ns","version":2,"info":{"status":"superseded"}}}}`},
		{name: "failed with ignoreNotFound", config: `{"ignoreNotFound":true,"release":{"version":"v1","release":{"name":"app","namespace":"ns","version":2,"info":{"status":"failed"}}}}`},
		{name: "failed", config: `{"release":{"version":"v1","release":{"name":"app","namespace":"ns","version":2,"info":{"status":"failed"}}}}`, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			op := &Operation{}
			require.NoError(t, json.Unmarshal([]byte(`{"type":"update-release","version":1,"category":"release","config":`+tt.config+`}`), op))

			err := execOpUpdateRelease(t.Context(), op, newFrozenUpdateReleaseHistory(t))
			if tt.wantErr {
				require.ErrorIs(t, err, release.ErrReleaseNotFound)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestExecUpdateReleaseWithoutRelease(t *testing.T) {
	op := &Operation{Config: &OperationConfigUpdateRelease{IgnoreNotFound: true}}
	require.NotPanics(t, func() {
		require.ErrorContains(t, execOpUpdateRelease(t.Context(), op, newFrozenUpdateReleaseHistory(t)), "release is required")
	})
}

func TestExecuteFrozenUpdateReleasePlan(t *testing.T) {
	const releasePayload = `{"name":"app","namespace":"ns","version":1,"manifest":"planned manifest","info":{"status":"failed","description":"from release","first_deployed":"2001-01-01T00:00:00Z","last_deployed":"2002-01-01T00:00:00Z","deleted":"2003-01-01T00:00:00Z","notes":"planned notes","annotations":{"owner":"planned"}}}`

	for _, tt := range []struct {
		name       string
		config     string
		keepDates  bool
		wantStatus status.Status
	}{
		{
			name:       "v1 release",
			config:     `{"keepDeployedTimestamps":true,"release":{"version":"v1","release":` + releasePayload + `}}`,
			keepDates:  true,
			wantStatus: status.StatusFailed,
		},
		{
			name:       "v2 release",
			config:     `{"keepDeployedTimestamps":true,"release":{"version":"v2","release":` + releasePayload + `}}`,
			keepDates:  true,
			wantStatus: status.StatusFailed,
		},
		{
			name:       "new deployed timestamps",
			config:     `{"release":{"version":"v1","release":{"name":"app","namespace":"ns","version":1,"info":{"status":"deployed"}}}}`,
			wantStatus: status.StatusDeployed,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			history := newFrozenUpdateReleaseHistory(t)

			p := NewPlan()
			require.NoError(t, json.Unmarshal([]byte(`{"operations":[{"type":"update-release","version":1,"category":"release","iteration":0,"status":"","config":`+tt.config+`}],"edges":[]}`), p))

			before, err := history.Release(ctx, 1)
			require.NoError(t, err)

			beforeInfo := before.Releaser().(*v1release.Release).Info

			require.NoError(t, ExecutePlan(ctx, "ns", p, nil, nil, nil, history, nil, ExecutePlanOptions{}))

			got, err := history.Release(ctx, 1)
			require.NoError(t, err)

			rel := got.Releaser().(*v1release.Release)
			assert.Equal(t, "persisted manifest", rel.Manifest)
			assert.Equal(t, "persisted notes", rel.Info.Notes)
			assert.Equal(t, "persisted", rel.Info.Annotations["owner"])
			assert.Equal(t, tt.wantStatus, rel.Info.Status)
			assert.Equal(t, "persisted", rel.Info.Description)
			assert.True(t, time.Unix(50, 0).Equal(rel.Info.Deleted), "deleted: %s", rel.Info.Deleted)

			if tt.keepDates {
				assert.True(t, beforeInfo.FirstDeployed.Equal(rel.Info.FirstDeployed), "first deployed: %s", rel.Info.FirstDeployed)
				assert.True(t, beforeInfo.LastDeployed.Equal(rel.Info.LastDeployed), "last deployed: %s", rel.Info.LastDeployed)
			} else {
				assert.True(t, rel.Info.FirstDeployed.Equal(rel.Info.LastDeployed), "first deployed %s, last deployed %s", rel.Info.FirstDeployed, rel.Info.LastDeployed)
				assert.True(t, rel.Info.LastDeployed.After(beforeInfo.LastDeployed), "last deployed %s, stored %s", rel.Info.LastDeployed, beforeInfo.LastDeployed)
			}
		})
	}
}

func TestInvalidSavedUpdateReleasePlan(t *testing.T) {
	for _, tt := range []struct {
		name          string
		config        string
		wantDecodeErr string
	}{
		{name: "no release", config: `{}`, wantDecodeErr: "release is required"},
		{name: "only state", config: `{"releaseName":"app","releaseNamespace":"ns","releaseRevision":1,"state":{"status":"failed"}}`, wantDecodeErr: "release is required"},
		{name: "no release info", config: `{"ignoreNotFound":true,"release":{"version":"v1","release":{"name":"app","namespace":"ns","version":1}}}`},
		{name: "no v2 release info", config: `{"ignoreNotFound":true,"release":{"version":"v2","release":{"name":"app","namespace":"ns","version":1}}}`},
		{name: "no release info of missing revision", config: `{"release":{"version":"v1","release":{"name":"app","namespace":"ns","version":2}}}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			history := newFrozenUpdateReleaseHistory(t)

			p := NewPlan()
			require.NotPanics(t, func() {
				err := json.Unmarshal([]byte(`{"operations":[{"type":"update-release","version":1,"category":"release","iteration":0,"status":"","config":`+tt.config+`}],"edges":[]}`), p)
				if tt.wantDecodeErr != "" {
					require.ErrorContains(t, err, tt.wantDecodeErr)

					return
				}

				require.NoError(t, err)
				require.Error(t, ExecutePlan(ctx, "ns", p, nil, nil, nil, history, nil, ExecutePlanOptions{}))
			})

			got, err := history.Release(ctx, 1)
			require.NoError(t, err)
			assert.Equal(t, string(status.StatusPendingUpgrade), got.Status())
		})
	}
}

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
	history, err := release.BuildHistory(ctx, "app", store, release.BuildHistoryOptions{})
	require.NoError(t, err)

	persisted := &v1release.Release{Name: "app", Namespace: "ns", Version: 1, Manifest: "persisted manifest", Info: &v1release.Info{Status: status.StatusPendingUpgrade, Description: "persisted", LastDeployed: time.Unix(20, 0).UTC()}, Config: map[string]any{"exact": json.Number("9007199254740993")}}
	acc, err := helmrel.NewAccessor(persisted)
	require.NoError(t, err)
	require.NoError(t, history.CreateRelease(ctx, acc))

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
	require.Equal(t, persisted.Info.Description, info.Description)
	require.True(t, persisted.Info.LastDeployed.Equal(info.LastDeployed))
}
