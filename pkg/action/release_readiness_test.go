package action

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

// After a failed revision its resources may be not ready yet, so they are tracked even if nothing
// changes in them. The timeouts are shorter than the time a resource must stay stable to become ready,
// so the tracking always fails.
func TestReleaseActions_TrackUnchangedResourcesAfterFailedRevision(t *testing.T) {
	tests := []struct {
		name        string
		annotations map[string]string
		run         func(t *testing.T, ctx context.Context, api *progressPhasesAPI, manifest, graphPath string) error
	}{
		{
			name: "install",
			run: func(t *testing.T, ctx context.Context, api *progressPhasesAPI, manifest, graphPath string) error {
				opts := newStuckRevisionInstallOptions(t, api)
				opts.Chart = newDeleteCandidatesChart(t, manifest)
				opts.InstallGraphPath = graphPath
				opts.TrackReadinessTimeout = time.Second
				_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)

				return err
			},
		},
		{
			name: "plan",
			run: func(t *testing.T, ctx context.Context, api *progressPhasesAPI, manifest, graphPath string) error {
				_, err := ReleasePlanInstall(ctx, "progress-release", "progress-ns", ReleasePlanInstallOptions{
					KubeConnectionOptions: api.kubeOpts, Chart: newDeleteCandidatesChart(t, manifest), InstallGraphPath: graphPath, TempDirPath: t.TempDir(),
					ReleaseInstallRuntimeOptions: newStuckRevisionInstallOptions(t, api).ReleaseInstallRuntimeOptions,
				})

				return err
			},
		},
		{
			name: "rollback",
			run: func(t *testing.T, ctx context.Context, api *progressPhasesAPI, _, graphPath string) error {
				opts := newTestRollbackOptions(t, api, 1)
				opts.RollbackGraphPath = graphPath
				opts.TrackReadinessTimeout = time.Second

				return ReleaseRollback(ctx, "progress-release", "progress-ns", opts)
			},
		},
		{
			name:        "uninstall",
			annotations: map[string]string{"helm.sh/hook": "pre-delete", "helm.sh/hook-delete-policy": "hook-failed"},
			run: func(t *testing.T, ctx context.Context, api *progressPhasesAPI, _, graphPath string) error {
				opts := newTestUninstallOptions(t, api)
				opts.UninstallGraphPath = graphPath
				opts.TrackReadinessTimeout = time.Second

				return ReleaseUninstall(ctx, "progress-release", "progress-ns", opts)
			},
		},
	}

	for _, tt := range tests {
		for _, status := range []helmreleasestatus.Status{helmreleasestatus.StatusFailed, helmreleasestatus.StatusDeployed} {
			t.Run(tt.name+" after "+status.String(), func(t *testing.T) {
				api := newProgressPhasesAPI(t)
				ctx := newStuckRevisionContext(t)
				manifest := addReleaseConfigMap(t, api, "unchanged-resource", lo.Assign(map[string]string{"werf.io/track-termination-mode": "WaitUntilResourceReady"}, tt.annotations))
				addProgressPhaseRevision(t, api, 1, manifest)
				addProgressPhaseRevisionWithStatus(t, api, 2, manifest, status)

				graphPath := filepath.Join(t.TempDir(), "graph.dot")

				err := tt.run(t, ctx, api, manifest, graphPath)
				if status == helmreleasestatus.StatusFailed && tt.name != "plan" {
					require.ErrorContains(t, err, "track resource readiness")
					require.ErrorIs(t, err, context.DeadlineExceeded, "the action waits for the resource")
				} else {
					require.NoError(t, err)
				}

				assert.Equal(t, status == helmreleasestatus.StatusFailed, testGraphTracksReadiness(t, graphPath, "unchanged-resource"))
			})
		}
	}
}

func TestReleaseInstall_AutoRollbackTracksUnchangedResources(t *testing.T) {
	api := newProgressPhasesAPI(t)
	unchangedManifest := addReleaseConfigMap(t, api, "unchanged-resource", map[string]string{"werf.io/track-termination-mode": "WaitUntilResourceReady"})
	manifest := addReleaseConfigMap(t, api, "progress-resource", nil)
	addProgressPhaseRevision(t, api, 1, manifest+"\n---\n"+unchangedManifest)

	opts := newStuckRevisionInstallOptions(t, api)
	opts.Chart = newDeleteCandidatesChart(t, strings.Replace(manifest, `"key":"value"`, `"key":"changed"`, 1)+"\n---\n"+unchangedManifest)
	opts.AutoRollback = true
	opts.InstallGraphPath = filepath.Join(t.TempDir(), "install.dot")
	opts.RollbackGraphPath = filepath.Join(t.TempDir(), "rollback.dot")
	opts.TrackReadinessTimeout = time.Second

	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		s.allowApply, s.failedApplyPersists = true, true
		s.failConfigMaps = map[string]bool{"progress-resource": true}
	})

	_, err := ReleaseInstall(newStuckRevisionContext(t), "progress-release", "progress-ns", opts)
	require.ErrorContains(t, err, "execute rollback plan")
	require.ErrorContains(t, err, "track resource readiness")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.False(t, testGraphTracksReadiness(t, opts.InstallGraphPath, "unchanged-resource"))
	assert.True(t, testGraphTracksReadiness(t, opts.RollbackGraphPath, "unchanged-resource"))
}

func TestReleaseInstall_UnchangedResourceBecomesReady(t *testing.T) {
	api := newProgressPhasesAPI(t)
	ctx := newStuckRevisionContext(t)
	manifest := addReleaseConfigMap(t, api, "unchanged-resource", map[string]string{"werf.io/track-termination-mode": "WaitUntilResourceReady"})
	addProgressPhaseRevisionWithStatus(t, api, 1, manifest, helmreleasestatus.StatusFailed)

	opts := newStuckRevisionInstallOptions(t, api)
	opts.Chart = newDeleteCandidatesChart(t, manifest)
	opts.InstallGraphPath = filepath.Join(t.TempDir(), "graph.dot")
	opts.TrackReadinessTimeout = time.Minute

	_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
	require.NoError(t, err)
	assert.True(t, testGraphTracksReadiness(t, opts.InstallGraphPath, "unchanged-resource"))
	assert.Equal(t, helmreleasestatus.StatusDeployed, progressPhaseRevisionStatuses(t, ctx, api)[2])
}

func testGraphTracksReadiness(t *testing.T, graphPath, configMap string) bool {
	t.Helper()

	graph, err := os.ReadFile(graphPath)
	require.NoError(t, err)

	return regexp.MustCompile(`"track-readiness/[^"]*:` + configMap + `"`).Match(graph)
}
