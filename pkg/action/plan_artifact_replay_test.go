package action

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/werf/nelm/v2/pkg/common"
	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

const planArtifactTestSecretKey = "0123456789abcdef0123456789abcdef"

// The artifacts were written by the code of commit 0bfff1b44, for the revision and the resources that
// addTestPlanArtifactRelease adds.
func TestReleaseInstall_BasePlanArtifact(t *testing.T) {
	for _, tt := range []struct {
		file      string
		secretKey string
	}{
		{file: "v2-upgrade-0bfff1b44.gz"},
		{file: "v2-upgrade-encrypted-0bfff1b44.gz", secretKey: planArtifactTestSecretKey},
	} {
		t.Run(tt.file, func(t *testing.T) {
			t.Setenv("KUBEDOG_DISABLE_EVENTS", "")
			t.Setenv("WERF_SECRET_KEY", "")

			artifactPath := filepath.Join("testdata", "plan-artifact", tt.file)
			requireTestPlanArtifactKept(t, artifactPath, tt.secretKey)

			api := newProgressPhasesAPI(t)
			ctx := newStuckRevisionContext(t)
			addTestPlanArtifactRelease(t, api)

			opts := newStuckRevisionInstallOptions(t, api)
			opts.ReleaseStorageDriver = ""
			opts.PlanArtifactPath = artifactPath
			opts.PlanArtifactLifetime = 100 * 365 * 24 * time.Hour
			opts.SecretKey = tt.secretKey
			opts.TrackReadinessTimeout = time.Minute

			requests := recordMultipartTestRequests(api)

			result, err := ReleaseInstall(ctx, "", "", opts)
			require.NoError(t, err)
			assert.Equal(t, &ReleaseInstallResultRelease{Name: "progress-release", Namespace: "progress-ns", Revision: 2, Status: helmreleasestatus.StatusDeployed}, result.Release)

			// Only the readiness tracking of tracked-resource watches the events.
			assert.True(t, lo.ContainsBy(requests(), func(request multipartTestRequest) bool {
				return request.path == "/api/v1/namespaces/progress-ns/events" && strings.Contains(request.query, "watch=true")
			}))

			writes := testClusterWrites(requests())
			require.Len(t, writes, 11)
			assert.Equal(t, []string{
				"POST " + testConfigMapsPath,
				"DELETE " + testConfigMapsPath + "/old-resource",
				"PATCH " + testConfigMapsPath + "/hook",
				"DELETE " + testConfigMapsPath + "/hook",
				"PATCH " + testConfigMapsPath + "/progress-resource",
				"PATCH " + testConfigMapsPath + "/tracked-resource",
				"DELETE " + testConfigMapsPath + "/recreated-resource",
				"PATCH " + testConfigMapsPath + "/recreated-resource",
				"PATCH " + testConfigMapsPath + "/late-resource",
			}, writes[:9])
			assert.ElementsMatch(t, []string{
				"PUT " + testConfigMapsPath + "/sh.helm.release.v1.progress-release.v1",
				"PUT " + testConfigMapsPath + "/sh.helm.release.v1.progress-release.v2",
			}, writes[9:])

			assert.Equal(t, map[int]helmreleasestatus.Status{
				1: helmreleasestatus.StatusSuperseded, 2: helmreleasestatus.StatusDeployed,
			}, progressPhaseRevisionStatuses(t, ctx, api))

			stored := getTestReleaseResult(t, ctx, api, 2)
			assert.Equal(t, map[string]any{"key": "planned", "note": "note"}, stored.Values)
			assert.Equal(t, "note", stored.Notes)
			assert.Equal(t, "planned", stored.Release.Annotations["example.com/commit"])

			api.state.RTransaction(func(s *progressPhasesAPIState) {
				cm := s.configMaps["progress-resource"]
				assert.Equal(t, map[string]string{"key": "planned"}, cm.Data)
				assert.Equal(t, "planned", cm.Annotations["example.com/stored"])
				assert.Equal(t, "planned", cm.Annotations["example.com/runtime"])
			})
		})
	}
}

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

// requireTestPlanArtifactKept checks that nothing in the artifact is lost when it is read.
func requireTestPlanArtifactKept(t *testing.T, artifactPath, secretKey string) {
	t.Helper()

	file, err := os.Open(artifactPath)
	require.NoError(t, err)

	defer file.Close()

	reader, err := gzip.NewReader(file)
	require.NoError(t, err)

	var written any
	require.NoError(t, json.NewDecoder(reader).Decode(&written))

	artifact, err := ReadPlanArtifact(t.Context(), artifactPath, secretKey, "")
	require.NoError(t, err)
	assert.Equal(t, secretKey != "", artifact.Encrypted)
	assert.Equal(t, common.DeployTypeUpgrade, artifact.DeployType)
	requireTestJSONKept(t, written, decodeTestJSON(t, mustJSON(t, artifact)), "artifact")

	if secretKey == "" {
		requireTestJSONKept(t, decodeTestJSON(t, artifact.DataRaw), decodeTestJSON(t, mustJSON(t, artifact.Data)), "data")
	}
}

func addTestPlanArtifactRelease(t *testing.T, api *progressPhasesAPI) {
	t.Helper()

	api.state.RWTransaction(func(s *progressPhasesAPIState) { s.allowApply = true })

	addProgressPhaseRevision(t, api, 1, addReleaseConfigMap(t, api, "progress-resource", nil)+"\n---\n"+addReleaseConfigMap(t, api, "old-resource", nil)+
		"\n---\n"+addReleaseConfigMap(t, api, "recreated-resource", nil))
}

func decodeTestJSON(t *testing.T, data string) any {
	t.Helper()

	var value any
	require.NoError(t, json.Unmarshal([]byte(data), &value))

	return value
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

// requireTestJSONKept checks that nothing written is lost or renamed when it is read, but new fields
// are allowed.
func requireTestJSONKept(t *testing.T, written, read any, path string) {
	t.Helper()

	switch written := written.(type) {
	case map[string]any:
		require.IsType(t, written, read, path)

		for key, value := range written {
			require.Contains(t, read, key, path)
			requireTestJSONKept(t, value, read.(map[string]any)[key], path+"."+key)
		}
	case []any:
		require.IsType(t, written, read, path)
		require.Len(t, read, len(written), path)

		for i, value := range written {
			requireTestJSONKept(t, value, read.([]any)[i], fmt.Sprintf("%s[%d]", path, i))
		}
	default:
		require.Equal(t, written, read, path)
	}
}

func rewriteTestPlanArtifact(t *testing.T, opts *ReleaseInstallOptions, edit func(artifact *PlanArtifact)) {
	t.Helper()

	artifact, err := ReadPlanArtifact(t.Context(), opts.PlanArtifactPath, "", "")
	require.NoError(t, err)

	edit(artifact)

	opts.PlanArtifactPath = filepath.Join(t.TempDir(), "plan.gz")
	require.NoError(t, WritePlanArtifact(t.Context(), artifact, opts.PlanArtifactPath, "", ""))
}
