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
		name      string
		config    string
		keepDates bool
	}{
		{
			name:      "v1 release",
			config:    `{"keepDeployedTimestamps":true,"release":{"version":"v1","release":` + releasePayload + `}}`,
			keepDates: true,
		},
		{
			name:      "v2 release",
			config:    `{"keepDeployedTimestamps":true,"release":{"version":"v2","release":` + releasePayload + `}}`,
			keepDates: true,
		},
		{
			name:   "new deployed timestamps",
			config: `{"release":{"version":"v1","release":` + releasePayload + `}}`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			history := newFrozenUpdateReleaseHistory(t)

			p := NewPlan()
			require.NoError(t, json.Unmarshal([]byte(`{"operations":[{"type":"update-release","version":1,"category":"release","iteration":0,"status":"","config":`+tt.config+`}],"edges":[]}`), p))

			started := time.Now()

			require.NoError(t, ExecutePlan(ctx, "ns", p, nil, nil, nil, history, nil, ExecutePlanOptions{}))

			got, err := history.Release(ctx, 1)
			require.NoError(t, err)

			rel := got.Releaser().(*v1release.Release)
			assert.Equal(t, "planned manifest", rel.Manifest)
			assert.Equal(t, "planned notes", rel.Info.Notes)
			assert.Equal(t, "planned", rel.Info.Annotations["owner"])
			assert.Equal(t, status.StatusFailed, rel.Info.Status)
			assert.Equal(t, "from release", rel.Info.Description)
			assert.Equal(t, "2003-01-01T00:00:00Z", rel.Info.Deleted.Format(time.RFC3339))

			if tt.keepDates {
				assert.Equal(t, "2001-01-01T00:00:00Z", rel.Info.FirstDeployed.Format(time.RFC3339))
				assert.Equal(t, "2002-01-01T00:00:00Z", rel.Info.LastDeployed.Format(time.RFC3339))
			} else {
				assert.True(t, rel.Info.FirstDeployed.Equal(rel.Info.LastDeployed), "first deployed %s, last deployed %s", rel.Info.FirstDeployed, rel.Info.LastDeployed)
				assert.WithinRange(t, rel.Info.LastDeployed, started, time.Now())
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
		{name: "no release info", config: `{"ignoreNotFound":true,"release":{"version":"v1","release":{"name":"app","namespace":"ns","version":1}}}`, wantDecodeErr: "info with a status is required"},
		{name: "no v2 release info", config: `{"ignoreNotFound":true,"release":{"version":"v2","release":{"name":"app","namespace":"ns","version":1}}}`, wantDecodeErr: "info with a status is required"},
		{name: "no release info of missing revision", config: `{"release":{"version":"v1","release":{"name":"app","namespace":"ns","version":2}}}`, wantDecodeErr: "info with a status is required"},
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

func TestUpdateReleaseRejectsUnserializableV2Release(t *testing.T) {
	ctx := t.Context()
	history := newFrozenUpdateReleaseHistory(t)
	planned := &v2release.Release{Name: "app", Namespace: "ns", Version: 1, Info: &v2release.Info{Status: status.StatusFailed}, Config: map[string]any{"invalid": func() {}}}
	acc, err := helmrel.NewAccessor(planned)
	require.NoError(t, err)

	op := &Operation{Config: &OperationConfigUpdateRelease{Release: release.NewLazyRelease(acc), KeepDeployedTimestamps: true}}
	require.ErrorContains(t, execOpUpdateRelease(ctx, op, history), "unsupported type")

	got, err := history.Release(ctx, 1)
	require.NoError(t, err)
	assert.Equal(t, status.StatusPendingUpgrade.String(), got.Status())
	assert.Equal(t, "persisted manifest", got.Manifest())
}
