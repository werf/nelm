package action

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func TestReleaseInstall_ReportSaveFailureKeepsResult(t *testing.T) {
	api := newProgressPhasesAPI(t)
	ctx := newStuckRevisionContext(t)

	opts := installTestValuesRelease(t, ctx, api)
	opts.ValuesSet = []string{"key=changed"}
	opts.InstallReportPath = filepath.Join(t.TempDir(), "absent", "report.json")

	result, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
	require.ErrorContains(t, err, "save release install report")
	require.NotNil(t, result)
	assert.Equal(t, helmreleasestatus.StatusDeployed, result.Release.Status)
	assert.Equal(t, helmreleasestatus.StatusDeployed, progressPhaseRevisionStatuses(t, ctx, api)[2])
}

func TestReleaseInstall_ReportsAndGraph(t *testing.T) {
	t.Run("deployed", func(t *testing.T) {
		api := newProgressPhasesAPI(t)
		ctx := newStuckRevisionContext(t)

		opts := installTestValuesRelease(t, ctx, api)
		opts.ValuesSet = []string{"key=changed"}
		opts.InstallGraphPath = filepath.Join(t.TempDir(), "graph.dot")
		opts.InstallReportPath = filepath.Join(t.TempDir(), "report.json")

		result, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
		require.NoError(t, err)
		assert.Equal(t, 2, result.Release.Revision)
		assert.Equal(t, helmreleasestatus.StatusDeployed, result.Release.Status)
		assert.Equal(t, []string{"ConfigMap/progress-resource"}, lo.Map(result.Resources, testResourceSpecID))

		requireTestGraph(t, opts.InstallGraphPath)
		assert.Equal(t, ReleaseReportV3{
			APIVersion: "v3", Release: "progress-release", Namespace: "progress-ns", Revision: 2, Status: helmreleasestatus.StatusDeployed,
			CompletedOperations: []string{"update: ConfigMap/progress-resource"},
		}, readTestReleaseReport(t, opts.InstallReportPath))
	})

	t.Run("failed", func(t *testing.T) {
		api := newProgressPhasesAPI(t)
		ctx := newStuckRevisionContext(t)
		keptManifest := addReleaseConfigMap(t, api, "kept-resource", nil)
		addProgressPhaseRevision(t, api, 1, keptManifest)

		opts := newStuckRevisionInstallOptions(t, api)
		opts.Chart = newCanceledDeployChart(t, api, strings.Replace(keptManifest, `"annotations":{`, `"annotations":{"werf.io/weight":"-10",`, 1))
		opts.InstallGraphPath = filepath.Join(t.TempDir(), "graph.dot")
		opts.InstallReportPath = filepath.Join(t.TempDir(), "report.json")

		api.state.RWTransaction(func(s *progressPhasesAPIState) {
			s.failConfigMaps = map[string]bool{"kept-resource": true}
		})

		result, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
		require.Error(t, err)
		assert.Nil(t, result)

		requireTestGraph(t, opts.InstallGraphPath)
		assert.Equal(t, ReleaseReportV3{
			APIVersion: "v3", Release: "progress-release", Namespace: "progress-ns", Revision: 2, Status: helmreleasestatus.StatusFailed,
			CanceledOperations: []string{"create: ConfigMap/canceled-resource"},
			FailedOperations:   []string{"update: ConfigMap/kept-resource"},
		}, readTestReleaseReport(t, opts.InstallReportPath))
	})
}

func TestReleaseInstall_UpToDateIsSkipped(t *testing.T) {
	api := newProgressPhasesAPI(t)
	ctx := newStuckRevisionContext(t)
	opts := installTestValuesRelease(t, ctx, api)
	opts.InstallGraphPath = filepath.Join(t.TempDir(), "graph.dot")
	opts.InstallReportPath = filepath.Join(t.TempDir(), "report.json")
	opts.ReleaseLabels = map[string]string{"team": "one"}

	requests := recordMultipartTestRequests(api)

	result, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
	require.NoError(t, err)
	assert.Equal(t, 1, result.Release.Revision, "the result has the revision that stays deployed")
	assert.Equal(t, helmreleasestatus.Status("skipped"), result.Release.Status)
	assert.Equal(t, []string{"ConfigMap/progress-resource"}, lo.Map(result.Resources, testResourceSpecID))
	assert.Empty(t, testClusterWrites(requests()))

	requireTestGraph(t, opts.InstallGraphPath)
	assert.Equal(t, ReleaseReportV3{
		APIVersion: "v3", Release: "progress-release", Namespace: "progress-ns", Status: "skipped",
		Revision: 2, // The revision that would have been created.
	}, readTestReleaseReport(t, opts.InstallReportPath))
}

func TestReleasePlanInstall_AbsentRelease(t *testing.T) {
	api := newProgressPhasesAPI(t)
	requests := recordMultipartTestRequests(api)

	artifact, err := ReleasePlanInstall(newStuckRevisionContext(t), "progress-release", "progress-ns", ReleasePlanInstallOptions{
		KubeConnectionOptions: api.kubeOpts, Chart: newTestValuesChart(t), ErrorIfChangesPlanned: true, TempDirPath: t.TempDir(),
		ReleaseInstallRuntimeOptions: newStuckRevisionInstallOptions(t, api).ReleaseInstallRuntimeOptions,
	})
	require.ErrorIs(t, err, ErrResourceChangesPlanned)
	assert.Equal(t, 1, artifact.Release.Revision)
	assert.Equal(t, []string{"create ConfigMap/progress-resource"}, testPlannedChanges(artifact))

	assert.Empty(t, testClusterWrites(requests()))
	assert.False(t, lo.ContainsBy(requests(), func(request multipartTestRequest) bool {
		return request.path == "/api/v1/namespaces/progress-ns" || request.method == http.MethodPost
	}), "the release namespace is neither read nor created")
}

func TestReleasePlanInstall_Options(t *testing.T) {
	drift := func(api *progressPhasesAPI) { driftTestResource(api, "drifted-resource") }
	driftUpdated := []string{"update ConfigMap/drifted-resource"}

	tests := []struct {
		name        string
		live        func(api *progressPhasesAPI)
		opts        func(opts *ReleasePlanInstallOptions)
		wantErr     string
		wantChanges []string
	}{
		{
			name:    "resource of another release",
			live:    adoptTestResource,
			wantErr: `annotation "meta.helm.sh/release-name=other-release" must have value "progress-release"`,
		},
		{
			name:        "resource of another release, ForceAdoption",
			live:        adoptTestResource,
			opts:        func(opts *ReleasePlanInstallOptions) { opts.ForceAdoption = true },
			wantChanges: []string{"update ConfigMap/progress-resource"},
		},
		{
			name: "drift hidden by diff patches",
			live: drift,
		},
		{
			name:        "drift hidden by diff patches, DefaultPatchesDisable",
			live:        drift,
			opts:        func(opts *ReleasePlanInstallOptions) { opts.DefaultPatchesDisable = true },
			wantChanges: driftUpdated,
		},
		{
			name:        "drift hidden by diff patches, no PatchesFiles",
			live:        drift,
			opts:        func(opts *ReleasePlanInstallOptions) { opts.PatchesFiles = nil },
			wantChanges: driftUpdated,
		},
		{
			name:        "drift hidden by diff patches, no LegacyPatches",
			live:        drift,
			opts:        func(opts *ReleasePlanInstallOptions) { opts.LegacyPatches = spec.Patches{} },
			wantChanges: driftUpdated,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newProgressPhasesAPI(t)
			ctx := newStuckRevisionContext(t)

			api.state.RWTransaction(func(s *progressPhasesAPIState) { s.allowApply = true })

			installOpts := newStuckRevisionInstallOptions(t, api)
			installOpts.Chart = newTestValuesChart(t)
			addTestChartFile(t, installOpts.Chart, "templates/drifted.yaml", testDriftedResourceTemplate)

			_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", installOpts)
			require.NoError(t, err)

			opts := ReleasePlanInstallOptions{
				KubeConnectionOptions: api.kubeOpts, Chart: installOpts.Chart, TempDirPath: t.TempDir(),
				ReleaseInstallRuntimeOptions: installOpts.ReleaseInstallRuntimeOptions,
			}
			opts.PatchesFiles, opts.LegacyPatches = addTestDiffPatches(t, installOpts.Chart)

			tt.live(api)

			if tt.opts != nil {
				tt.opts(&opts)
			}

			artifact, err := ReleasePlanInstall(ctx, "progress-release", "progress-ns", opts)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.wantChanges, testPlannedChanges(artifact))
		})
	}
}

func TestReleasePlanInstall_Outcomes(t *testing.T) {
	tests := []struct {
		name        string
		prepare     func(t *testing.T, api *progressPhasesAPI, opts *ReleasePlanInstallOptions)
		wantErr     error
		wantChanges []string
		wantLog     string
	}{
		{
			name:    "up to date",
			wantLog: `No changes planned for release "progress-release" (namespace: "progress-ns")`,
		},
		{
			name: "release labels don't make the release outdated",
			prepare: func(_ *testing.T, _ *progressPhasesAPI, opts *ReleasePlanInstallOptions) {
				opts.ReleaseLabels = map[string]string{"team": "one"}
			},
			wantLog: `No changes planned for release "progress-release" (namespace: "progress-ns")`,
		},
		{
			name: "only notes changed",
			prepare: func(t *testing.T, _ *progressPhasesAPI, opts *ReleasePlanInstallOptions) {
				addTestChartFile(t, opts.Chart, "templates/NOTES.txt", "changed")
			},
			wantErr: ErrReleaseInstallPlanned,
			wantLog: "because the release notes changed",
		},
		{
			name: "only values changed",
			prepare: func(_ *testing.T, _ *progressPhasesAPI, opts *ReleasePlanInstallOptions) {
				opts.ValuesSet = []string{"unused=changed"}
			},
			wantErr: ErrReleaseInstallPlanned,
			wantLog: "because the release values changed",
		},
		{
			name: "last revision failed",
			prepare: func(t *testing.T, api *progressPhasesAPI, _ *ReleasePlanInstallOptions) {
				setTestRevisionStatus(t, api, 1, helmreleasestatus.StatusFailed)
			},
			wantErr: ErrReleaseInstallPlanned,
			wantLog: "because the previously deployed release was not successful",
		},
		{
			name: "resource changed",
			prepare: func(_ *testing.T, _ *progressPhasesAPI, opts *ReleasePlanInstallOptions) {
				opts.ValuesSet = []string{"key=changed"}
			},
			wantErr:     ErrResourceChangesPlanned,
			wantChanges: []string{"update ConfigMap/progress-resource"},
			wantLog:     "Planned changes summary",
		},
		{
			name: "live resource drifted",
			prepare: func(_ *testing.T, api *progressPhasesAPI, _ *ReleasePlanInstallOptions) {
				api.state.RWTransaction(func(s *progressPhasesAPIState) {
					cm := s.configMaps["progress-resource"]
					cm.Data = map[string]string{"key": "drifted"}
					s.configMaps[cm.Name] = cm
				})
			},
			wantErr:     ErrResourceChangesPlanned,
			wantChanges: []string{"update ConfigMap/progress-resource"},
			wantLog:     "Planned changes summary",
		},
	}

	for _, tt := range tests {
		for _, errorIfChanges := range []bool{true, false} {
			t.Run(tt.name+lo.Ternary(errorIfChanges, "", " without error"), func(t *testing.T) {
				api := newProgressPhasesAPI(t)
				ctx := newStuckRevisionContext(t)
				installOpts := installTestValuesRelease(t, ctx, api)

				opts := ReleasePlanInstallOptions{
					KubeConnectionOptions: api.kubeOpts, Chart: installOpts.Chart, ErrorIfChangesPlanned: errorIfChanges,
					InstallGraphPath: filepath.Join(t.TempDir(), "graph.dot"), TempDirPath: t.TempDir(),
					ReleaseInstallRuntimeOptions: installOpts.ReleaseInstallRuntimeOptions,
				}
				if tt.prepare != nil {
					tt.prepare(t, api, &opts)
				}

				logs := recordLogs(t)
				requests := recordMultipartTestRequests(api)

				artifact, err := ReleasePlanInstall(ctx, "progress-release", "progress-ns", opts)
				if errorIfChanges {
					require.ErrorIs(t, err, tt.wantErr)
				} else {
					require.NoError(t, err)
				}

				require.NotNil(t, artifact, "the artifact is returned with the error too")
				assert.Equal(t, 2, artifact.Release.Revision)
				assert.Equal(t, tt.wantChanges, testPlannedChanges(artifact))
				assert.Contains(t, strings.Join(logs.lines, "\n"), tt.wantLog)
				assert.Empty(t, testClusterWrites(requests()))
				requireTestGraph(t, opts.InstallGraphPath)
			})
		}
	}
}

func TestReleasePlanInstall_SkipPlanArtifact(t *testing.T) {
	for _, save := range []bool{false, true} {
		t.Run(lo.Ternary(save, "with artifact file", "without artifact file"), func(t *testing.T) {
			api := newProgressPhasesAPI(t)
			opts := ReleasePlanInstallOptions{
				KubeConnectionOptions: api.kubeOpts, Chart: newTestValuesChart(t), ErrorIfChangesPlanned: true, SkipPlanArtifact: true, TempDirPath: t.TempDir(),
				ReleaseInstallRuntimeOptions: newStuckRevisionInstallOptions(t, api).ReleaseInstallRuntimeOptions,
			}

			if save {
				opts.PlanArtifactPath = filepath.Join(t.TempDir(), "plan.gz")
			}

			artifact, err := ReleasePlanInstall(newStuckRevisionContext(t), "progress-release", "progress-ns", opts)
			require.ErrorIs(t, err, ErrResourceChangesPlanned)

			if save {
				assert.NotNil(t, artifact)
				assert.FileExists(t, opts.PlanArtifactPath)
			} else {
				assert.Nil(t, artifact)
			}
		})
	}
}

func testPlannedChanges(artifact *PlanArtifact) []string {
	var changes []string
	for _, change := range artifact.Data.Changes {
		changes = append(changes, change.Type+" "+change.ResourceMeta.IDHuman())
	}

	return changes
}
