package action

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/release"
)

func TestReleaseRollback_AfterFailedRevision(t *testing.T) {
	for _, revision := range []int{0, 1} {
		t.Run(map[int]string{0: "last deployed revision", 1: "explicit revision"}[revision], func(t *testing.T) {
			api := newProgressPhasesAPI(t)
			ctx := newStuckRevisionContext(t)

			installOpts := installTestValuesRelease(t, ctx, api)
			installOpts.ValuesSet = []string{"key=changed", "note=changed"}

			api.state.RWTransaction(func(s *progressPhasesAPIState) {
				s.failConfigMaps, s.failedApplyPersists = map[string]bool{"progress-resource": true}, true
			})

			_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", installOpts)
			require.Error(t, err)

			opts := newTestRollbackOptions(t, api, revision)
			require.NoError(t, ReleaseRollback(ctx, "progress-release", "progress-ns", opts))

			assert.Equal(t, map[int]helmreleasestatus.Status{
				1: helmreleasestatus.StatusSuperseded, 2: helmreleasestatus.StatusFailed, 3: helmreleasestatus.StatusDeployed,
			}, progressPhaseRevisionStatuses(t, ctx, api))
			api.state.RTransaction(func(s *progressPhasesAPIState) {
				assert.Equal(t, map[string]string{"key": "value"}, s.configMaps["progress-resource"].Data)
			})

			stored := getTestReleaseResult(t, ctx, api, 3)
			assert.Equal(t, map[string]any{"key": "value", "note": "note"}, stored.Values)
			assert.Equal(t, "note", stored.Notes)

			requireTestGraph(t, opts.RollbackGraphPath)
			assert.Equal(t, ReleaseReportV3{
				APIVersion: "v3", Release: "progress-release", Namespace: "progress-ns", Revision: 3, Status: helmreleasestatus.StatusDeployed,
				CompletedOperations: []string{"update: ConfigMap/progress-resource"},
			}, readTestReleaseReport(t, opts.RollbackReportPath))
		})
	}
}

func TestReleaseRollback_FailedApply(t *testing.T) {
	api := newProgressPhasesAPI(t)
	ctx := newStuckRevisionContext(t)

	installOpts := installTestValuesRelease(t, ctx, api)
	installOpts.ValuesSet = []string{"key=changed"}
	_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", installOpts)
	require.NoError(t, err)

	failTestApplies(api, "progress-resource")

	opts := newTestRollbackOptions(t, api, 0)
	require.ErrorContains(t, ReleaseRollback(ctx, "progress-release", "progress-ns", opts), `failed rollback of release "progress-release"`)

	assert.Equal(t, map[int]helmreleasestatus.Status{
		1: helmreleasestatus.StatusSuperseded, 2: helmreleasestatus.StatusDeployed, 3: helmreleasestatus.StatusFailed,
	}, progressPhaseRevisionStatuses(t, ctx, api))

	// Unlike the install report, the rollback report has the deployed status even after a failure.
	assert.Equal(t, ReleaseReportV3{
		APIVersion: "v3", Release: "progress-release", Namespace: "progress-ns", Revision: 3, Status: helmreleasestatus.StatusDeployed,
		FailedOperations: []string{"update: ConfigMap/progress-resource"},
	}, readTestReleaseReport(t, opts.RollbackReportPath))
}

func TestReleaseRollback_NoTarget(t *testing.T) {
	tests := []struct {
		name         string
		revisions    map[int]helmreleasestatus.Status
		revision     int
		wantErr      string
		wantNotFound bool
	}{
		{
			name:    "no release",
			wantErr: `not found release "progress-release" (namespace: "progress-ns")`,
		},
		{
			name:         "pruned revision",
			revisions:    map[int]helmreleasestatus.Status{2: helmreleasestatus.StatusSuperseded, 3: helmreleasestatus.StatusDeployed},
			revision:     1,
			wantErr:      `revision 1 of release "progress-release"`,
			wantNotFound: true,
		},
		{
			name:         "only the last revision is deployed",
			revisions:    map[int]helmreleasestatus.Status{1: helmreleasestatus.StatusFailed, 2: helmreleasestatus.StatusDeployed},
			wantErr:      `no previous successfully deployed revision for release "progress-release"`,
			wantNotFound: true,
		},
		{
			name:         "nothing is deployed since the last uninstall",
			revisions:    map[int]helmreleasestatus.Status{1: helmreleasestatus.StatusDeployed, 2: helmreleasestatus.StatusUninstalled, 3: helmreleasestatus.StatusFailed},
			wantErr:      `no previous successfully deployed revision for release "progress-release"`,
			wantNotFound: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newProgressPhasesAPI(t)
			for revision, status := range tt.revisions {
				addProgressPhaseRevisionWithStatus(t, api, revision, "", status)
			}

			requests := recordMultipartTestRequests(api)

			err := ReleaseRollback(newStuckRevisionContext(t), "progress-release", "progress-ns", newTestRollbackOptions(t, api, tt.revision))
			require.ErrorContains(t, err, tt.wantErr)
			assert.Empty(t, testClusterWrites(requests()))

			if tt.wantNotFound {
				require.ErrorIs(t, err, release.ErrReleaseNotFound)
			}
		})
	}
}

func TestReleaseRollback_ReportSaveFailure(t *testing.T) {
	api := newProgressPhasesAPI(t)
	ctx := newStuckRevisionContext(t)

	installOpts := installTestValuesRelease(t, ctx, api)
	installOpts.ValuesSet = []string{"key=changed"}
	_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", installOpts)
	require.NoError(t, err)

	opts := newTestRollbackOptions(t, api, 0)
	opts.RollbackReportPath = filepath.Join(t.TempDir(), "absent", "report.json")
	require.ErrorContains(t, ReleaseRollback(ctx, "progress-release", "progress-ns", opts), `succeeded rollback of release "progress-release" (namespace: "progress-ns"), but non-critical errors encountered`)
	assert.Equal(t, helmreleasestatus.StatusDeployed, progressPhaseRevisionStatuses(t, ctx, api)[3])
}

func TestReleaseRollback_TargetPrunedByHistoryLimit(t *testing.T) {
	api := newProgressPhasesAPI(t)
	ctx := newStuckRevisionContext(t)

	installOpts := installTestValuesRelease(t, ctx, api)
	installOpts.ValuesSet = []string{"key=changed"}
	_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", installOpts)
	require.NoError(t, err)

	api.state.RWTransaction(func(s *progressPhasesAPIState) { s.updateMissingConfigMapNotFound = true })

	opts := newTestRollbackOptions(t, api, 1)
	opts.ReleaseHistoryLimit = 2
	require.NoError(t, ReleaseRollback(ctx, "progress-release", "progress-ns", opts))

	assert.Equal(t, map[int]helmreleasestatus.Status{
		2: helmreleasestatus.StatusSuperseded, 3: helmreleasestatus.StatusDeployed,
	}, progressPhaseRevisionStatuses(t, ctx, api))
	api.state.RTransaction(func(s *progressPhasesAPIState) {
		assert.Equal(t, map[string]string{"key": "value"}, s.configMaps["progress-resource"].Data)
	})
}

func TestReleaseRollback_UpToDateIsSkipped(t *testing.T) {
	api := newProgressPhasesAPI(t)
	ctx := newStuckRevisionContext(t)

	installOpts := installTestValuesRelease(t, ctx, api)
	for _, set := range [][]string{{"key=changed"}, nil} {
		installOpts.ValuesSet = set
		_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", installOpts)
		require.NoError(t, err)
	}

	requests := recordMultipartTestRequests(api)

	opts := newTestRollbackOptions(t, api, 1)
	require.NoError(t, ReleaseRollback(ctx, "progress-release", "progress-ns", opts))
	assert.Empty(t, testClusterWrites(requests()))

	requireTestGraph(t, opts.RollbackGraphPath)
	assert.Equal(t, ReleaseReportV3{
		APIVersion: "v3", Release: "progress-release", Namespace: "progress-ns", Revision: 4, Status: "skipped",
	}, readTestReleaseReport(t, opts.RollbackReportPath))
}
