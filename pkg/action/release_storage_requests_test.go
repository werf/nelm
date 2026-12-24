package action

import (
	"context"
	"fmt"
	"net/http"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/test"
)

func TestReleaseGet_MissingMultipartArchive(t *testing.T) {
	api := newProgressPhasesAPI(t)
	ctx, history := newMultipartTestHistory(t, api)
	require.NoError(t, history.CreateRelease(ctx, test.NewRelease(ctx, t, newMultipartTestRelease(t, 1, helmreleasestatus.StatusDeployed, addReleaseConfigMap(t, api, "cm", nil)))))

	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		for name := range s.configMaps {
			if strings.HasPrefix(name, "nelm.release.v1.progress-release.v1.archive.") {
				delete(s.configMaps, name)
			}
		}
	})

	opts := ReleaseGetOptions{KubeConnectionOptions: api.kubeOpts, OutputNoPrint: true, ReleaseStorageDriver: "configmap", SkipValues: true, TempDirPath: t.TempDir()}

	result, err := ReleaseGet(ctx, "progress-release", "progress-ns", opts)
	require.NoError(t, err)
	assert.Equal(t, &ReleaseGetResultChart{Name: "progress-chart", Version: "1.0.0"}, result.Chart)
	assert.Equal(t, []string{"ConfigMap/cm"}, lo.Map(result.ResourceSpecs, testResourceSpecID))
	assert.Empty(t, result.Values)

	opts.SkipValues = false
	_, err = ReleaseGet(ctx, "progress-release", "progress-ns", opts)
	require.ErrorIs(t, err, release.ErrReleaseUndecodable)
}

func TestReleaseInstall_FailedMultipartRevision(t *testing.T) {
	api := newProgressPhasesAPI(t)
	ctx := newStuckRevisionContext(t)
	manifest := addReleaseConfigMap(t, api, "progress-resource", nil)
	addProgressPhaseRevision(t, api, 1, manifest)

	opts := newStuckRevisionInstallOptions(t, api)
	opts.Chart = newMultipartTestChart(t, strings.Replace(manifest, `"key":"value"`, `"key":"changed"`, 1), true)

	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		s.allowApply = true
		s.failConfigMapCreates = map[string]bool{"sh.helm.release.v1.progress-release.v2": true}
	})

	_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
	require.ErrorContains(t, err, "sh.helm.release.v1.progress-release.v2")
	assert.Equal(t, map[int]helmreleasestatus.Status{1: helmreleasestatus.StatusDeployed}, testHistoryStatuses(t, ctx, api), "a revision without its head is not in the history")
	assert.Empty(t, multipartTestParts(multipartTestObjects(api), 2), "the parts of the revision are cleaned up")
	api.state.RTransaction(func(s *progressPhasesAPIState) { assert.Empty(t, s.appliedConfigMaps) })

	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		s.failConfigMapCreates = nil
		s.failConfigMaps, s.failedApplyPersists = map[string]bool{"progress-resource": true}, true
	})

	_, err = ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
	require.ErrorContains(t, err, `server-side apply resource "ConfigMap/progress-resource"`)
	assert.Equal(t, map[int]helmreleasestatus.Status{
		1: helmreleasestatus.StatusDeployed, 2: helmreleasestatus.StatusFailed,
	}, testHistoryStatuses(t, ctx, api))
	assert.NotEmpty(t, multipartTestParts(multipartTestObjects(api), 2))
	assert.Equal(t, helmreleasestatus.StatusFailed, getTestReleaseResult(t, ctx, api, 2).Release.Status, "the failed revision stays readable")

	_, err = ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
	require.NoError(t, err)
	assert.Equal(t, map[int]helmreleasestatus.Status{
		1: helmreleasestatus.StatusSuperseded, 2: helmreleasestatus.StatusFailed, 3: helmreleasestatus.StatusDeployed,
	}, testHistoryStatuses(t, ctx, api))
}

// The history has a superseded revision 1, a deployed revision 2 and a failed revision 3.
func TestReleaseStorageRequests(t *testing.T) {
	tests := []struct {
		name          string
		run           func(t *testing.T, ctx context.Context, api *progressPhasesAPI, chartPath string) error
		wantOrdinary  []string
		wantMultipart []string
	}{
		{
			name: "install",
			run: func(t *testing.T, ctx context.Context, api *progressPhasesAPI, chartPath string) error {
				opts := newStuckRevisionInstallOptions(t, api)
				opts.Chart = chartPath
				_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)

				return err
			},
			wantOrdinary: []string{
				"create", "get v2", "get v3", "list metadata x2", "update v2", "update v4",
			},
			wantMultipart: []string{
				"create", "get v2", "get v2 resources", "get v3", "get v3 resources", "list metadata x2", "update v2", "update v4",
			},
		},
		{
			name: "successful install with auto-rollback",
			run: func(t *testing.T, ctx context.Context, api *progressPhasesAPI, chartPath string) error {
				opts := newStuckRevisionInstallOptions(t, api)
				opts.Chart = chartPath
				opts.AutoRollback = true
				_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)

				return err
			},
			wantOrdinary: []string{
				"create", "get v2", "get v3", "list metadata x2", "update v2", "update v4",
			},
			wantMultipart: []string{
				"create", "get v2", "get v2 archive", "get v2 resources", "get v3", "get v3 resources", "list metadata x2", "update v2", "update v4",
			},
		},
		{
			name: "failed install with auto-rollback",
			run: func(t *testing.T, ctx context.Context, api *progressPhasesAPI, chartPath string) error {
				api.state.RWTransaction(func(s *progressPhasesAPIState) {
					s.failConfigMaps, s.failedApplyPersists = map[string]bool{"progress-resource": true}, true
				})

				opts := newStuckRevisionInstallOptions(t, api)
				opts.Chart = chartPath
				opts.AutoRollback = true
				_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
				require.ErrorContains(t, err, `server-side apply resource "ConfigMap/progress-resource"`)

				return nil
			},
			wantOrdinary: []string{
				"create x2", "get v2", "get v3", "list metadata x3", "update v2", "update v4", "update v5",
			},
			wantMultipart: []string{
				"create x5", "get v2", "get v2 archive", "get v2 resources", "get v3", "get v3 resources", "list metadata x3", "update v2", "update v4", "update v5 x2",
			},
		},
		{
			name: "plan without export",
			run: func(t *testing.T, ctx context.Context, api *progressPhasesAPI, chartPath string) error {
				_, err := ReleasePlanInstall(ctx, "progress-release", "progress-ns", ReleasePlanInstallOptions{
					KubeConnectionOptions: api.kubeOpts, Chart: chartPath, SkipPlanArtifact: true, TempDirPath: t.TempDir(),
					ReleaseInstallRuntimeOptions: newStuckRevisionInstallOptions(t, api).ReleaseInstallRuntimeOptions,
				})

				return err
			},
			wantOrdinary: []string{
				"get v2", "get v3", "list metadata",
			},
			wantMultipart: []string{
				"get v2", "get v2 resources", "get v3", "get v3 resources", "list metadata",
			},
		},
		{
			name: "plan with export",
			run: func(t *testing.T, ctx context.Context, api *progressPhasesAPI, chartPath string) error {
				_, err := ReleasePlanInstall(ctx, "progress-release", "progress-ns", ReleasePlanInstallOptions{
					KubeConnectionOptions: api.kubeOpts, Chart: chartPath, PlanArtifactPath: filepath.Join(t.TempDir(), "plan.gz"), TempDirPath: t.TempDir(),
					ReleaseInstallRuntimeOptions: newStuckRevisionInstallOptions(t, api).ReleaseInstallRuntimeOptions,
				})

				return err
			},
			wantOrdinary: []string{
				"get v2", "get v3", "list metadata",
			},
			wantMultipart: []string{
				"get v2", "get v2 archive", "get v2 resources", "get v3", "get v3 resources", "list metadata",
			},
		},
		{
			name: "rollback to the last deployed revision",
			run: func(t *testing.T, ctx context.Context, api *progressPhasesAPI, _ string) error {
				return ReleaseRollback(ctx, "progress-release", "progress-ns", newTestRollbackOptions(t, api, 0))
			},
			wantOrdinary: []string{
				"create", "get v2", "get v3", "list metadata x2", "update v2", "update v4",
			},
			wantMultipart: []string{
				"create x4", "get v2", "get v2 archive", "get v2 resources", "get v3", "get v3 resources", "list metadata x2", "update v2", "update v4 x2",
			},
		},
		{
			name: "rollback to another revision",
			run: func(t *testing.T, ctx context.Context, api *progressPhasesAPI, _ string) error {
				return ReleaseRollback(ctx, "progress-release", "progress-ns", newTestRollbackOptions(t, api, 1))
			},
			wantOrdinary: []string{
				"create", "get v1", "get v2", "get v3", "list metadata x2", "update v2", "update v4",
			},
			wantMultipart: []string{
				"create x4", "get v1", "get v1 archive", "get v1 resources", "get v2", "get v2 resources", "get v3", "get v3 resources", "list metadata x2", "update v2", "update v4 x2",
			},
		},
		{
			name: "get with values",
			run: func(t *testing.T, ctx context.Context, api *progressPhasesAPI, _ string) error {
				_, err := ReleaseGet(ctx, "progress-release", "progress-ns", ReleaseGetOptions{
					KubeConnectionOptions: api.kubeOpts, OutputNoPrint: true, ReleaseStorageDriver: "configmap", Revision: 1, TempDirPath: t.TempDir(),
				})

				return err
			},
			wantOrdinary: []string{
				"get v1",
			},
			wantMultipart: []string{
				"get v1", "get v1 archive", "get v1 resources",
			},
		},
		{
			name: "get without values",
			run: func(t *testing.T, ctx context.Context, api *progressPhasesAPI, _ string) error {
				_, err := ReleaseGet(ctx, "progress-release", "progress-ns", ReleaseGetOptions{
					KubeConnectionOptions: api.kubeOpts, OutputNoPrint: true, ReleaseStorageDriver: "configmap", SkipValues: true, TempDirPath: t.TempDir(),
				})

				return err
			},
			wantOrdinary: []string{
				"get v3", "list metadata",
			},
			wantMultipart: []string{
				"get v3", "get v3 resources", "list metadata",
			},
		},
		{
			name: "uninstall",
			run: func(t *testing.T, ctx context.Context, api *progressPhasesAPI, _ string) error {
				return ReleaseUninstall(ctx, "progress-release", "progress-ns", newTestUninstallOptions(t, api))
			},
			wantOrdinary: []string{
				"delete v1", "delete v2", "delete v3", "get v1 metadata", "get v2", "get v2 metadata", "get v3", "get v3 metadata", "list metadata x5", "update v3",
			},
			// The heads of multipart revisions are read again to delete their parts.
			wantMultipart: []string{
				"delete v1", "delete v1 archive", "delete v1 resources", "delete v2", "delete v2 archive", "delete v2 resources", "delete v3", "delete v3 archive", "delete v3 resources", "get v1", "get v1 metadata", "get v2 metadata", "get v2 resources", "get v2 x2", "get v3 metadata", "get v3 resources", "get v3 x2", "list metadata x5", "update v3",
			},
		},
	}

	for _, tt := range tests {
		for _, multipart := range []bool{false, true} {
			t.Run(tt.name+lo.Ternary(multipart, "/multipart", "/ordinary"), func(t *testing.T) {
				api := newProgressPhasesAPI(t)
				manifest := addReleaseConfigMap(t, api, "progress-resource", nil)
				ctx, history := newMultipartTestHistory(t, api)

				for i, status := range []helmreleasestatus.Status{helmreleasestatus.StatusSuperseded, helmreleasestatus.StatusDeployed, helmreleasestatus.StatusFailed} {
					rel := newMultipartTestRelease(t, i+1, status, manifest)
					if !multipart {
						rel.Chart.Files = nil
					}

					require.NoError(t, history.CreateRelease(ctx, test.NewRelease(ctx, t, rel)))
				}

				api.state.RWTransaction(func(s *progressPhasesAPIState) { s.allowApply = true })

				chartPath := newMultipartTestChart(t, strings.Replace(manifest, `"key":"value"`, `"key":"changed"`, 1), false)
				requests := recordMultipartTestRequests(api)
				require.NoError(t, tt.run(t, ctx, api, chartPath))

				assert.Equal(t, lo.Ternary(multipart, tt.wantMultipart, tt.wantOrdinary), testReleaseStorageRequests(requests()))
			})
		}
	}
}

func testHistoryStatuses(t *testing.T, ctx context.Context, api *progressPhasesAPI) map[int]helmreleasestatus.Status {
	t.Helper()

	result, err := ReleaseHistory(ctx, "progress-release", "progress-ns", ReleaseHistoryOptions{
		KubeConnectionOptions: api.kubeOpts, OutputNoPrint: true, ReleaseStorageDriver: "configmap", TempDirPath: t.TempDir(),
	})
	require.NoError(t, err)

	return lo.SliceToMap(result.Releases, func(rel *ReleaseHistoryResultRelease) (int, helmreleasestatus.Status) {
		return rel.Revision, rel.Status
	})
}

// testReleaseStorageRequests returns the requests to the release storage. "v1" is the head of a
// multipart revision or the whole ordinary one, "v1 archive" and "v1 resources" are the other parts of
// a multipart revision. The requests repeated for one object, and all creations, are counted.
func testReleaseStorageRequests(requests []multipartTestRequest) []string {
	verbs := map[string]string{http.MethodDelete: "delete", http.MethodGet: "get", http.MethodPost: "create", http.MethodPut: "update"}
	objectCounts, counts := map[string]int{}, map[string]int{}

	for _, request := range requests {
		object, verb := path.Base(request.path), verbs[request.method]

		var name string
		if head, found := strings.CutPrefix(object, "sh.helm.release.v1.progress-release."); found {
			name = verb + " " + head
		} else if part, found := strings.CutPrefix(object, "nelm.release.v1.progress-release."); found {
			segments := strings.Split(part, ".")
			name = verb + " " + segments[0] + " " + segments[1]
		} else if object == "configmaps" {
			name = lo.Ternary(verb == "get", "list", verb)
		} else {
			continue
		}

		if strings.Contains(request.accept, "PartialObjectMetadata") {
			name += " metadata"
		}

		objectCounts[name+object]++
		counts[name] = max(counts[name], objectCounts[name+object])
	}

	result := lo.MapToSlice(counts, func(name string, count int) string {
		return name + lo.Ternary(count > 1, fmt.Sprintf(" x%d", count), "")
	})
	slices.Sort(result)

	return result
}
