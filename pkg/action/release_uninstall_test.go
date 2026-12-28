package action

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/werf/nelm/v2/pkg/common"
	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

const testConfigMapsPath = "/api/v1/namespaces/progress-ns/configmaps"

func TestReleaseUninstall_AbsentNamespace(t *testing.T) {
	for _, forbidden := range []bool{false, true} {
		t.Run(lo.Ternary(forbidden, "forbidden", "not found"), func(t *testing.T) {
			api := newProgressPhasesAPI(t)
			api.state.RWTransaction(func(s *progressPhasesAPIState) {
				s.namespaceDeleted = true
				s.trackNamespaceStatus = lo.Ternary(forbidden, http.StatusForbidden, 0)
			})

			requests := recordMultipartTestRequests(api)

			opts := newTestUninstallOptions(t, api)
			opts.DeleteReleaseNamespace = true

			err := ReleaseUninstall(newStuckRevisionContext(t), "progress-release", "progress-ns", opts)
			if forbidden {
				require.ErrorContains(t, err, "check release namespace existence")
			} else {
				require.NoError(t, err)
			}

			assert.Empty(t, testClusterWrites(requests()))
			assert.False(t, lo.ContainsBy(requests(), func(request multipartTestRequest) bool {
				return strings.HasPrefix(request.path, testConfigMapsPath)
			}), "the release storage is not read")
			assert.NoFileExists(t, opts.UninstallReportPath)
		})
	}
}

func TestReleaseUninstall_AbsentRelease(t *testing.T) {
	for _, deleteNamespace := range []bool{false, true} {
		t.Run(lo.Ternary(deleteNamespace, "delete namespace", "keep namespace"), func(t *testing.T) {
			api := newProgressPhasesAPI(t)
			addReleaseConfigMap(t, api, "cm-a", nil)

			requests := recordMultipartTestRequests(api)

			opts := newTestUninstallOptions(t, api)
			opts.DeleteReleaseNamespace = deleteNamespace
			require.NoError(t, ReleaseUninstall(newStuckRevisionContext(t), "progress-release", "progress-ns", opts))

			if deleteNamespace {
				assert.Equal(t, []string{"DELETE /api/v1/namespaces/progress-ns"}, testClusterWrites(requests()))
			} else {
				assert.Empty(t, testClusterWrites(requests()))
			}

			assert.NoFileExists(t, opts.UninstallReportPath)
		})
	}
}

func TestReleaseUninstall_CorruptRevision(t *testing.T) {
	tests := []struct {
		name    string
		corrupt int
		wantErr string
	}{
		{name: "last revision", corrupt: 3, wantErr: "they cannot be determined; check the stored revision before retrying"},
		{name: "last deployed revision", corrupt: 2, wantErr: "build last deployed only resource specs"},
		{name: "older revision", corrupt: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newProgressPhasesAPI(t)
			cmA := addReleaseConfigMap(t, api, "cm-a", nil)
			cmB := addReleaseConfigMap(t, api, "cm-b", nil)
			addProgressPhaseRevisionWithStatus(t, api, 1, cmA, helmreleasestatus.StatusSuperseded)
			addProgressPhaseRevisionWithStatus(t, api, 2, cmA, helmreleasestatus.StatusDeployed)
			addProgressPhaseRevisionWithStatus(t, api, 3, cmB, helmreleasestatus.StatusFailed)
			corruptTestRevision(t, api, tt.corrupt)

			requests := recordMultipartTestRequests(api)

			opts := newTestUninstallOptions(t, api)
			opts.DeleteReleaseNamespace = tt.wantErr != ""

			err := ReleaseUninstall(newStuckRevisionContext(t), "progress-release", "progress-ns", opts)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				require.ErrorIs(t, err, release.ErrReleaseUndecodable)
				assert.Empty(t, testClusterWrites(requests()), "neither resources, revisions nor the namespace are deleted")

				return
			}

			require.NoError(t, err)
			assert.ElementsMatch(t, []string{"cm-a", "cm-b"}, deletedResourceConfigMaps(api))
			assert.Empty(t, multipartTestObjects(api), "the corrupt revision is deleted with the others")
		})
	}
}

func TestReleaseUninstall_DiffPatches(t *testing.T) {
	tests := []struct {
		name          string
		opts          func(opts *ReleaseUninstallOptions)
		wantCompleted []string
	}{
		{
			name: "all",
			opts: func(_ *ReleaseUninstallOptions) {},
		},
		{
			name:          "DefaultPatchesDisable",
			opts:          func(opts *ReleaseUninstallOptions) { opts.DefaultPatchesDisable = true },
			wantCompleted: []string{"update: ConfigMap/hook"},
		},
		{
			name:          "no PatchesFiles",
			opts:          func(opts *ReleaseUninstallOptions) { opts.PatchesFiles = nil },
			wantCompleted: []string{"update: ConfigMap/hook"},
		},
		{
			name:          "no LegacyPatches",
			opts:          func(opts *ReleaseUninstallOptions) { opts.LegacyPatches = spec.Patches{} },
			wantCompleted: []string{"update: ConfigMap/hook"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newProgressPhasesAPI(t)
			ctx := newStuckRevisionContext(t)

			api.state.RWTransaction(func(s *progressPhasesAPIState) { s.allowApply = true })

			installOpts := newStuckRevisionInstallOptions(t, api)
			hook := addReleaseConfigMap(t, api, "hook", map[string]string{"helm.sh/hook": "pre-delete", "helm.sh/hook-delete-policy": "hook-failed"})
			installOpts.Chart = newDeleteCandidatesChart(t, strings.Replace(hook, `"key":"value"`, `"chart":"value","file":"value","option":"value"`, 1))

			opts := newTestUninstallOptions(t, api)
			opts.PatchesFiles, opts.LegacyPatches = addTestDiffPatches(t, installOpts.Chart)
			tt.opts(&opts)

			_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", installOpts)
			require.NoError(t, err)

			driftTestResource(api, "hook")

			require.NoError(t, ReleaseUninstall(ctx, "progress-release", "progress-ns", opts))
			assert.Equal(t, tt.wantCompleted, readTestReleaseReport(t, opts.UninstallReportPath).CompletedOperations)
		})
	}
}

func TestReleaseUninstall_FailedHook(t *testing.T) {
	api := newProgressPhasesAPI(t)
	ctx := newStuckRevisionContext(t)
	cmA := addReleaseConfigMap(t, api, "cm-a", nil)
	hook := addReleaseConfigMap(t, api, "hook", map[string]string{"helm.sh/hook": "pre-delete", "helm.sh/hook-delete-policy": "hook-failed"})
	addProgressPhaseRevision(t, api, 1, cmA+"\n---\n"+hook)
	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		s.allowApply, s.failedApplyPersists = true, true
		s.failConfigMaps = map[string]bool{"hook": true}
		delete(s.configMaps, "hook")
	})

	opts := newTestUninstallOptions(t, api)
	opts.DeleteReleaseNamespace = true
	require.ErrorContains(t, ReleaseUninstall(ctx, "progress-release", "progress-ns", opts), `uninstall failed for release "progress-release"`)

	assert.Equal(t, map[int]helmreleasestatus.Status{1: helmreleasestatus.StatusFailed}, progressPhaseRevisionStatuses(t, ctx, api))
	api.state.RTransaction(func(s *progressPhasesAPIState) {
		assert.Contains(t, s.configMaps, "cm-a")
		assert.False(t, s.namespaceDeleted)
	})
	assert.Equal(t, ReleaseReportV3{
		APIVersion: "v3", Release: "progress-release", Namespace: "progress-ns", Revision: 1, Status: helmreleasestatus.StatusFailed,
		CanceledOperations: []string{"delete: ConfigMap/cm-a"},
		FailedOperations:   []string{"create: ConfigMap/hook"},
	}, readTestReleaseReport(t, opts.UninstallReportPath))

	require.NoError(t, ReleaseUninstall(ctx, "progress-release", "progress-ns", newTestUninstallOptions(t, api)), "the uninstall can be retried")
	api.state.RTransaction(func(s *progressPhasesAPIState) { assert.NotContains(t, s.configMaps, "cm-a") })
}

func TestReleaseUninstall_HooksOrder(t *testing.T) {
	api := newProgressPhasesAPI(t)
	manifests := []string{
		addReleaseConfigMap(t, api, "cm-a", nil),
		addReleaseConfigMap(t, api, "post", map[string]string{"helm.sh/hook": "post-delete"}),
		addReleaseConfigMap(t, api, "pre-late", map[string]string{"helm.sh/hook": "pre-delete", "helm.sh/hook-weight": "5"}),
		addReleaseConfigMap(t, api, "pre-early", map[string]string{"helm.sh/hook": "pre-delete", "helm.sh/hook-weight": "-5", "helm.sh/hook-delete-policy": "hook-succeeded"}),
		addReleaseConfigMap(t, api, "install-only", map[string]string{"helm.sh/hook": "pre-install"}),
	}
	addProgressPhaseRevision(t, api, 1, strings.Join(manifests, "\n---\n"))
	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		s.allowApply = true
		for _, hook := range []string{"post", "pre-late", "pre-early", "install-only"} {
			delete(s.configMaps, hook)
		}
	})

	requests := recordMultipartTestRequests(api)

	opts := newTestUninstallOptions(t, api)
	require.NoError(t, ReleaseUninstall(newStuckRevisionContext(t), "progress-release", "progress-ns", opts))

	assert.Equal(t, []string{
		"PUT " + testConfigMapsPath + "/sh.helm.release.v1.progress-release.v1",
		"PATCH " + testConfigMapsPath + "/pre-early",
		"PATCH " + testConfigMapsPath + "/pre-late",
		"DELETE " + testConfigMapsPath + "/pre-early",
		"DELETE " + testConfigMapsPath + "/cm-a",
		"PATCH " + testConfigMapsPath + "/post",
		"DELETE " + testConfigMapsPath + "/sh.helm.release.v1.progress-release.v1",
	}, testClusterWrites(requests()))

	requireTestGraph(t, opts.UninstallGraphPath)
	assert.Equal(t, ReleaseReportV3{
		APIVersion: "v3", Release: "progress-release", Namespace: "progress-ns", Revision: 1, Status: helmreleasestatus.StatusUninstalled,
		CompletedOperations: []string{"create: ConfigMap/post", "create: ConfigMap/pre-early", "create: ConfigMap/pre-late", "delete: ConfigMap/cm-a", "delete: ConfigMap/pre-early"},
	}, readTestReleaseReport(t, opts.UninstallReportPath))
}

func TestReleaseUninstall_InterruptedFirstRevision(t *testing.T) {
	api := newProgressPhasesAPI(t)
	ctx := newStuckRevisionContext(t)

	installOpts := newStuckRevisionInstallOptions(t, api)
	installOpts.Chart = newMultipartTestChart(t, addReleaseConfigMap(t, api, "cm-a", nil), true)

	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		s.failConfigMaps = map[string]bool{"sh.helm.release.v1.progress-release.v1": true}
	})

	_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", installOpts)
	require.Error(t, err)
	require.NotEmpty(t, multipartTestParts(multipartTestObjects(api), 1))
	require.Contains(t, multipartTestObjects(api), "sh.helm.release.v1.progress-release.v1")

	require.NoError(t, ReleaseUninstall(ctx, "progress-release", "progress-ns", newTestUninstallOptions(t, api)))
	assert.Equal(t, []string{"cm-a"}, lo.Keys(multipartTestObjects(api)), "only the leftovers of the revision are deleted")
}

func TestReleaseUninstall_LegacyHelmCompatibleTracking(t *testing.T) {
	api := newProgressPhasesAPI(t)
	addProgressPhaseRevision(t, api, 1, addReleaseConfigMap(t, api, "hook", map[string]string{"helm.sh/hook": "post-delete"}))
	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		s.allowApply = true
		delete(s.configMaps, "hook")
	})

	opts := newTestUninstallOptions(t, api)
	opts.LegacyHelmCompatibleTracking = true
	require.NoError(t, ReleaseUninstall(newStuckRevisionContext(t), "progress-release", "progress-ns", opts))

	api.state.RTransaction(func(s *progressPhasesAPIState) {
		require.Len(t, s.appliedConfigMaps, 1)
		assert.Contains(t, s.appliedConfigMaps[0].Annotations, common.AnnotationKeyHumanFailMode)
	})
}

func TestReleaseUninstall_ReportSaveFailure(t *testing.T) {
	api := newProgressPhasesAPI(t)
	addProgressPhaseRevision(t, api, 1, addReleaseConfigMap(t, api, "cm-a", nil))

	opts := newTestUninstallOptions(t, api)
	opts.UninstallReportPath = filepath.Join(t.TempDir(), "absent", "report.json")
	opts.DeleteReleaseNamespace = true

	err := ReleaseUninstall(newStuckRevisionContext(t), "progress-release", "progress-ns", opts)
	require.ErrorContains(t, err, `uninstall succeeded for release "progress-release" (namespace: "progress-ns"), but non-critical errors encountered`)
	require.ErrorContains(t, err, "save release delete report")

	api.state.RTransaction(func(s *progressPhasesAPIState) {
		assert.Empty(t, s.configMaps)
		assert.False(t, s.namespaceDeleted, "the namespace is kept after a report error")
	})
}
