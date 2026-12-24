package action

import (
	"path/filepath"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource/spec"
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

func TestReleaseRollback_Options(t *testing.T) {
	updated := []string{"update: ConfigMap/progress-resource"}

	tests := []struct {
		name          string
		live          func(api *progressPhasesAPI)
		opts          func(opts *ReleaseRollbackOptions)
		wantErr       string
		wantCompleted []string
		wantPatches   int
		wantPatched   string
	}{
		{
			name:    "resource of another release",
			live:    adoptTestResource,
			wantErr: `annotation "meta.helm.sh/release-name=other-release" must have value "progress-release"`,
		},
		{
			name:          "resource of another release, ForceAdoption",
			live:          adoptTestResource,
			opts:          func(opts *ReleaseRollbackOptions) { opts.ForceAdoption = true },
			wantCompleted: updated,
		},
		{
			name:        "manual changes",
			live:        editTestResourceManually,
			wantPatches: 1,
		},
		{
			name: "manual changes, NoRemoveManualChanges",
			live: editTestResourceManually,
			opts: func(opts *ReleaseRollbackOptions) { opts.NoRemoveManualChanges = true },
		},
		{
			name:        "client-side apply of Helm",
			live:        applyTestResourceClientSide,
			wantPatches: 1,
			wantPatched: `"f:previous"`,
		},
		{
			name: "drift hidden by diff patches",
			live: func(api *progressPhasesAPI) { driftTestResource(api, "progress-resource") },
		},
		{
			name:          "drift hidden by diff patches, DefaultPatchesDisable",
			live:          func(api *progressPhasesAPI) { driftTestResource(api, "progress-resource") },
			opts:          func(opts *ReleaseRollbackOptions) { opts.DefaultPatchesDisable = true },
			wantCompleted: updated,
		},
		{
			name:          "drift hidden by diff patches, no PatchesFiles",
			live:          func(api *progressPhasesAPI) { driftTestResource(api, "progress-resource") },
			opts:          func(opts *ReleaseRollbackOptions) { opts.PatchesFiles = nil },
			wantCompleted: updated,
		},
		{
			name:          "drift hidden by diff patches, no LegacyPatches",
			live:          func(api *progressPhasesAPI) { driftTestResource(api, "progress-resource") },
			opts:          func(opts *ReleaseRollbackOptions) { opts.LegacyPatches = spec.Patches{} },
			wantCompleted: updated,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newProgressPhasesAPI(t)
			ctx := newStuckRevisionContext(t)

			api.state.RWTransaction(func(s *progressPhasesAPIState) { s.allowApply = true })

			opts := newTestRollbackOptions(t, api, 1)

			installOpts := newStuckRevisionInstallOptions(t, api)
			installOpts.Chart = newTestValuesChart(t)
			opts.PatchesFiles, opts.LegacyPatches = addTestDiffPatches(t, installOpts.Chart)

			// Only the notes of the revisions differ, so the rollback itself changes no resources.
			for _, set := range [][]string{nil, {"note=changed"}} {
				installOpts.ValuesSet = set
				_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", installOpts)
				require.NoError(t, err)
			}

			tt.live(api)

			if tt.opts != nil {
				tt.opts(&opts)
			}

			requests := recordMultipartTestRequests(api)

			err := ReleaseRollback(ctx, "progress-release", "progress-ns", opts)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.Empty(t, testClusterWrites(requests()))

				return
			}

			require.NoError(t, err)
			assert.Equal(t, helmreleasestatus.StatusDeployed, progressPhaseRevisionStatuses(t, ctx, api)[3])
			assert.Equal(t, tt.wantCompleted, readTestReleaseReport(t, opts.RollbackReportPath).CompletedOperations)
			api.state.RTransaction(func(s *progressPhasesAPIState) {
				require.Len(t, s.mergePatches, tt.wantPatches)

				if tt.wantPatched != "" {
					assert.Contains(t, s.mergePatches[0], tt.wantPatched)
				}
			})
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

func adoptTestResource(api *progressPhasesAPI) {
	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		cm := s.configMaps["progress-resource"]
		cm.Annotations = lo.Assign(cm.Annotations, map[string]string{"meta.helm.sh/release-name": "other-release"})
		s.configMaps[cm.Name] = cm
	})
}

// applyTestResourceClientSide makes the ConfigMap look applied by Helm 3. The fields of the previous
// manifest are known only from its dry-run apply.
func applyTestResourceClientSide(api *progressPhasesAPI) {
	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		cm := s.configMaps["progress-resource"]
		cm.ManagedFields = []metav1.ManagedFieldsEntry{newTestManagedFields("helm", metav1.ManagedFieldsOperationUpdate, `{"f:data":{"f:key":{}}}`)}
		s.configMaps[cm.Name] = cm
		s.dryRunManagedFields = map[string][]metav1.ManagedFieldsEntry{
			cm.Name: {newTestManagedFields("helm", metav1.ManagedFieldsOperationApply, `{"f:data":{"f:previous":{}}}`)},
		}
	})
}

func editTestResourceManually(api *progressPhasesAPI) {
	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		cm := s.configMaps["progress-resource"]
		cm.ManagedFields = []metav1.ManagedFieldsEntry{newTestManagedFields("kubectl-edit", metav1.ManagedFieldsOperationUpdate, `{"f:data":{"f:key":{}}}`)}
		s.configMaps[cm.Name] = cm
	})
}
