package action

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

const planArtifactTestSecretKey = "0123456789abcdef0123456789abcdef"

func TestReleaseInstall_PlanArtifactDeployTypeIsNotChecked(t *testing.T) {
	api := newProgressPhasesAPI(t)
	ctx := newStuckRevisionContext(t)
	opts := installTestValuesRelease(t, ctx, api)
	opts.PlanArtifactPath = planTestValuesRelease(t, ctx, api, opts, "")
	opts.PlanArtifactLifetime = time.Hour

	// The next revision is still 2, but its deploy type is no longer the planned upgrade.
	setTestRevisionStatus(t, api, 1, helmreleasestatus.StatusFailed)

	result, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
	require.NoError(t, err)
	assert.Equal(t, 2, result.Release.Revision)
	assert.Equal(t, helmreleasestatus.StatusDeployed, result.Release.Status)
}

func TestReleaseInstall_PlanArtifactIsExecutedAsPlanned(t *testing.T) {
	tests := []struct {
		name      string
		inMemory  bool
		secretKey string
		// An artifact file has no release labels, so the release loses them.
		wantTeamLabel string
	}{
		{name: "in memory", inMemory: true, wantTeamLabel: "two"},
		{name: "file"},
		{name: "encrypted file", secretKey: planArtifactTestSecretKey},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("WERF_SECRET_KEY", "")

			api := newProgressPhasesAPI(t)
			ctx := newStuckRevisionContext(t)
			installOpts := installTestValuesRelease(t, ctx, api)
			installOpts.ReleaseLabels = map[string]string{"team": "two"}
			installOpts.ReleaseInfoAnnotations = map[string]string{"example.com/commit": "two"}

			opts := newStuckRevisionInstallOptions(t, api)
			opts.PlanArtifactLifetime = time.Hour
			opts.SecretKey = tt.secretKey
			opts.InstallGraphPath = filepath.Join(t.TempDir(), "graph.dot")
			opts.InstallReportPath = filepath.Join(t.TempDir(), "report.json")
			opts.ReleaseLabels = map[string]string{"team": "ignored"}

			if tt.inMemory {
				artifact, err := ReleasePlanInstall(ctx, "progress-release", "progress-ns", newTestValuesPlanOptions(t, api, installOpts))
				require.NoError(t, err)

				opts.LegacyPlanArtifact = artifact
			} else {
				opts.PlanArtifactPath = planTestValuesRelease(t, ctx, api, installOpts, tt.secretKey)
			}

			// Neither the chart nor the release from the arguments is used.
			require.NoError(t, os.RemoveAll(installOpts.Chart))

			result, err := ReleaseInstall(ctx, "", "", opts)
			require.NoError(t, err)
			assert.Equal(t, &ReleaseInstallResultRelease{Name: "progress-release", Namespace: "progress-ns", Revision: 2, Status: helmreleasestatus.StatusDeployed}, result.Release)
			assert.Equal(t, []string{"ConfigMap/progress-resource"}, lo.Map(result.Resources, testResourceSpecID))

			assert.Equal(t, map[int]helmreleasestatus.Status{
				1: helmreleasestatus.StatusSuperseded, 2: helmreleasestatus.StatusDeployed,
			}, progressPhaseRevisionStatuses(t, ctx, api))
			api.state.RTransaction(func(s *progressPhasesAPIState) {
				assert.Equal(t, map[string]string{"key": "planned"}, s.configMaps["progress-resource"].Data)
			})

			stored := getTestReleaseResult(t, ctx, api, 2)
			assert.Equal(t, "planned", stored.Values["key"])
			assert.Equal(t, "two", stored.Release.Annotations["example.com/commit"])
			assert.Equal(t, tt.wantTeamLabel, stored.Release.Labels["team"])

			requireTestGraph(t, opts.InstallGraphPath)
			assert.Equal(t, []string{"update: ConfigMap/progress-resource"}, readTestReleaseReport(t, opts.InstallReportPath).CompletedOperations)
		})
	}
}

func TestReleaseInstall_RejectsPlanArtifact(t *testing.T) {
	tests := []struct {
		name          string
		planSecretKey string
		prepare       func(t *testing.T, api *progressPhasesAPI, opts *ReleaseInstallOptions)
		wantErr       string
	}{
		{
			name: "a revision was created since the plan",
			prepare: func(t *testing.T, api *progressPhasesAPI, _ *ReleaseInstallOptions) {
				addProgressPhaseRevision(t, api, 2, "")
			},
			wantErr: "plan artifact release revision mismatch: expected 2, got 3",
		},
		{
			name: "expired",
			prepare: func(_ *testing.T, _ *progressPhasesAPI, opts *ReleaseInstallOptions) {
				opts.PlanArtifactLifetime = time.Nanosecond
			},
			wantErr: "plan artifact expired",
		},
		{
			name:          "encrypted, no secret key",
			planSecretKey: planArtifactTestSecretKey,
			wantErr:       "artifact is encrypted but no secret key provided",
		},
		{
			name:          "encrypted, another secret key",
			planSecretKey: planArtifactTestSecretKey,
			prepare: func(_ *testing.T, _ *progressPhasesAPI, opts *ReleaseInstallOptions) {
				opts.SecretKey = "fedcba9876543210fedcba9876543210"
			},
			wantErr: "decrypt artifact data",
		},
		{
			name: "unknown version",
			prepare: func(t *testing.T, _ *progressPhasesAPI, opts *ReleaseInstallOptions) {
				rewriteTestPlanArtifact(t, opts, func(artifact *PlanArtifact) { artifact.APIVersion = "v1" })
			},
			wantErr: "plan artifact v1 is not supported by the current version",
		},
		{
			name: "no installable resources",
			prepare: func(t *testing.T, _ *progressPhasesAPI, opts *ReleaseInstallOptions) {
				rewriteTestPlanArtifact(t, opts, func(artifact *PlanArtifact) { artifact.Data.InstallableResourceInfos = nil })
			},
			wantErr: "no installable resource information objects found",
		},
		{
			name: "no release",
			prepare: func(t *testing.T, _ *progressPhasesAPI, opts *ReleaseInstallOptions) {
				rewriteTestPlanArtifact(t, opts, func(artifact *PlanArtifact) { artifact.Data.Release = nil })
			},
			wantErr: "plan artifact has no release",
		},
		{
			name: "no file",
			prepare: func(t *testing.T, _ *progressPhasesAPI, opts *ReleaseInstallOptions) {
				require.NoError(t, os.Remove(opts.PlanArtifactPath))
			},
			wantErr: "open plan artifact file",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("WERF_SECRET_KEY", "")

			api := newProgressPhasesAPI(t)
			ctx := newStuckRevisionContext(t)
			installOpts := installTestValuesRelease(t, ctx, api)

			opts := newStuckRevisionInstallOptions(t, api)
			opts.PlanArtifactPath = planTestValuesRelease(t, ctx, api, installOpts, tt.planSecretKey)
			opts.PlanArtifactLifetime = time.Hour

			if tt.prepare != nil {
				tt.prepare(t, api, &opts)
			}

			requests := recordMultipartTestRequests(api)

			_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
			require.ErrorContains(t, err, tt.wantErr)
			assert.Empty(t, testClusterWrites(requests()))
		})
	}
}

// planTestValuesRelease writes the plan of a changed release installed by installTestValuesRelease
// to a file.
func planTestValuesRelease(t *testing.T, ctx context.Context, api *progressPhasesAPI, installOpts ReleaseInstallOptions, secretKey string) string {
	t.Helper()

	opts := newTestValuesPlanOptions(t, api, installOpts)
	opts.PlanArtifactPath = filepath.Join(t.TempDir(), "plan.gz")
	opts.SecretKey = secretKey

	_, err := ReleasePlanInstall(ctx, "progress-release", "progress-ns", opts)
	require.NoError(t, err)

	return opts.PlanArtifactPath
}

func newTestValuesPlanOptions(t *testing.T, api *progressPhasesAPI, installOpts ReleaseInstallOptions) ReleasePlanInstallOptions {
	t.Helper()

	opts := ReleasePlanInstallOptions{
		KubeConnectionOptions: api.kubeOpts, Chart: installOpts.Chart, TempDirPath: t.TempDir(),
		ReleaseInstallRuntimeOptions: installOpts.ReleaseInstallRuntimeOptions,
	}
	opts.ValuesSet = []string{"key=planned"}

	return opts
}

func rewriteTestPlanArtifact(t *testing.T, opts *ReleaseInstallOptions, edit func(artifact *PlanArtifact)) {
	t.Helper()

	artifact, err := ReadPlanArtifact(t.Context(), opts.PlanArtifactPath, "", "")
	require.NoError(t, err)

	edit(artifact)

	opts.PlanArtifactPath = filepath.Join(t.TempDir(), "plan.gz")
	require.NoError(t, WritePlanArtifact(t.Context(), artifact, opts.PlanArtifactPath, "", ""))
}
