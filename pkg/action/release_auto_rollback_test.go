package action

import (
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

func TestReleaseInstall_AutoRollbackAfterFailedApply(t *testing.T) {
	api := newProgressPhasesAPI(t)
	manifest := addReleaseConfigMap(t, api, "progress-resource", nil)
	addProgressPhaseRevision(t, api, 1, manifest)

	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		s.allowApply = true
		s.failConfigMaps = map[string]bool{"progress-resource": true}
		s.failedApplyPersists = true
	})

	chartPath := newProgressPhasesChart(t)
	require.NoError(t, os.MkdirAll(filepath.Join(chartPath, "templates"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(chartPath, "templates", "cm.yaml"), []byte(strings.Replace(manifest, `"key":"value"`, `"key":"changed"`, 1)), 0o600))

	ctx := newStuckRevisionContext(t)

	opts := newStuckRevisionInstallOptions(t, api)
	opts.Chart = chartPath
	opts.AutoRollback = true

	_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
	require.ErrorContains(t, err, `server-side apply resource "ConfigMap/progress-resource"`)

	assert.Equal(t, map[int]helmreleasestatus.Status{
		1: helmreleasestatus.StatusSuperseded,
		2: helmreleasestatus.StatusFailed,
		3: helmreleasestatus.StatusDeployed,
	}, progressPhaseRevisionStatuses(t, ctx, api))

	api.state.RTransaction(func(s *progressPhasesAPIState) {
		require.Len(t, s.appliedConfigMaps, 1)
		assert.Equal(t, "progress-resource", s.appliedConfigMaps[0].Name)
		assert.Equal(t, map[string]string{"key": "value"}, s.configMaps["progress-resource"].Data)
	})
}

func TestReleaseInstall_AutoRollbackAfterFailedRevisionCreate(t *testing.T) {
	api := newProgressPhasesAPI(t)
	ctx := newStuckRevisionContext(t)

	opts := installTestValuesRelease(t, ctx, api)
	opts.ValuesSet = []string{"key=changed"}
	opts.AutoRollback = true

	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		s.failConfigMapCreates = map[string]bool{"sh.helm.release.v1.progress-release.v2": true}
	})

	_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
	require.ErrorContains(t, err, "sh.helm.release.v1.progress-release.v2")

	assert.Equal(t, map[int]helmreleasestatus.Status{
		1: helmreleasestatus.StatusSuperseded, 3: helmreleasestatus.StatusDeployed,
	}, progressPhaseRevisionStatuses(t, ctx, api), "the rollback revision follows the revision that was not created")
	api.state.RTransaction(func(s *progressPhasesAPIState) {
		assert.Equal(t, map[string]string{"key": "value"}, s.configMaps["progress-resource"].Data)
	})
}

// The failed install doesn't reach the late resource, so its live state is the same for the rollback.
func TestReleaseInstall_AutoRollbackAnalyzesLateResource(t *testing.T) {
	tests := []struct {
		name          string
		annotations   map[string]string
		managedFields []metav1.ManagedFieldsEntry
		opts          func(opts *ReleaseInstallOptions)
		wantPatched   string
	}{
		{
			name:        "resource of another release, ForceAdoption",
			annotations: map[string]string{"meta.helm.sh/release-name": "other-release"},
			opts:        func(opts *ReleaseInstallOptions) { opts.ForceAdoption = true },
		},
		{
			name:          "manual changes, NoRemoveManualChanges",
			managedFields: []metav1.ManagedFieldsEntry{newTestManagedFields("kubectl-edit", metav1.ManagedFieldsOperationUpdate, `{"f:data":{"f:key":{}}}`)},
			opts:          func(opts *ReleaseInstallOptions) { opts.NoRemoveManualChanges = true },
		},
		{
			name:          "client-side apply of Helm",
			managedFields: []metav1.ManagedFieldsEntry{newTestManagedFields("helm", metav1.ManagedFieldsOperationUpdate, `{"f:data":{"f:key":{}}}`)},
			wantPatched:   `"f:previous"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newProgressPhasesAPI(t)
			ctx := newStuckRevisionContext(t)
			manifest := addReleaseConfigMap(t, api, "progress-resource", nil)
			lateManifest := addReleaseConfigMap(t, api, "late-resource", map[string]string{"werf.io/weight": "10"})
			addProgressPhaseRevision(t, api, 1, manifest+"\n---\n"+lateManifest)

			api.state.RWTransaction(func(s *progressPhasesAPIState) {
				s.allowApply = true

				// The install skips this error, so the managed fields are left for the rollback to fix.
				s.mergePatchErrs = map[string]metav1.Status{"late-resource": {
					TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}, Status: metav1.StatusFailure, Code: http.StatusInternalServerError,
					Reason: metav1.StatusReasonInternalError, Message: `failed calling webhook "example.com": connection refused`,
				}}

				cm := s.configMaps["late-resource"]
				cm.Annotations = lo.Assign(cm.Annotations, tt.annotations)
				cm.ManagedFields = tt.managedFields
				s.configMaps[cm.Name] = cm
			})

			var installPatches int

			api.onRequest = func(r *http.Request) {
				if r.Method != http.MethodPatch || r.URL.Query().Get("dryRun") != "" || path.Base(r.URL.Path) != "progress-resource" {
					return
				}

				api.state.RWTransaction(func(s *progressPhasesAPIState) {
					if s.failedApplyPersists {
						return
					}

					s.failConfigMaps, s.failedApplyPersists = map[string]bool{"progress-resource": true}, true
					installPatches = len(s.mergePatches)

					if tt.wantPatched != "" {
						s.dryRunManagedFields = map[string][]metav1.ManagedFieldsEntry{
							"late-resource": {newTestManagedFields("helm", metav1.ManagedFieldsOperationApply, `{"f:data":{"f:previous":{}}}`)},
						}
					}
				})
			}

			opts := newStuckRevisionInstallOptions(t, api)
			opts.Chart = newDeleteCandidatesChart(t, strings.Replace(manifest, `"key":"value"`, `"key":"changed"`, 1)+"\n---\n"+lateManifest)
			opts.AutoRollback = true

			if tt.opts != nil {
				tt.opts(&opts)
			}

			_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
			require.ErrorContains(t, err, `server-side apply resource "ConfigMap/progress-resource"`)
			assert.Equal(t, helmreleasestatus.StatusDeployed, progressPhaseRevisionStatuses(t, ctx, api)[3])

			api.state.RTransaction(func(s *progressPhasesAPIState) {
				if tt.wantPatched == "" {
					assert.Empty(t, s.mergePatches)

					return
				}

				rollbackPatches := s.mergePatches[installPatches:]
				require.Len(t, rollbackPatches, 1)
				assert.Contains(t, rollbackPatches[0], tt.wantPatched)
			})
		})
	}
}

func TestReleaseInstall_AutoRollbackFailedApply(t *testing.T) {
	api := newProgressPhasesAPI(t)
	ctx := newStuckRevisionContext(t)

	opts := installTestValuesRelease(t, ctx, api)
	opts.ValuesSet = []string{"key=changed"}
	opts.AutoRollback = true
	opts.InstallReportPath = filepath.Join(t.TempDir(), "report.json")
	opts.RollbackGraphPath = filepath.Join(t.TempDir(), "graph.dot")

	failTestApplies(api, "progress-resource")

	_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
	require.ErrorContains(t, err, "execute release install plan")
	require.ErrorContains(t, err, "execute rollback plan")

	assert.Equal(t, map[int]helmreleasestatus.Status{
		1: helmreleasestatus.StatusDeployed, 2: helmreleasestatus.StatusFailed, 3: helmreleasestatus.StatusFailed,
	}, progressPhaseRevisionStatuses(t, ctx, api))

	requireTestGraph(t, opts.RollbackGraphPath)
	assert.Equal(t, ReleaseReportV3{
		APIVersion: "v3", Release: "progress-release", Namespace: "progress-ns", Revision: 2, Status: helmreleasestatus.StatusFailed,
		FailedOperations: []string{"update: ConfigMap/progress-resource", "update: ConfigMap/progress-resource"},
	}, readTestReleaseReport(t, opts.InstallReportPath), "the report has the operations of both plans")
}

func TestReleaseInstall_AutoRollbackIgnoresDriftByDiffPatches(t *testing.T) {
	api := newProgressPhasesAPI(t)
	ctx := newStuckRevisionContext(t)

	api.state.RWTransaction(func(s *progressPhasesAPIState) { s.allowApply = true })

	opts := newStuckRevisionInstallOptions(t, api)
	opts.Chart = newTestValuesChart(t)
	addTestChartFile(t, opts.Chart, "templates/drifted.yaml", testDriftedResourceTemplate)
	opts.PatchesFiles, opts.LegacyPatches = addTestDiffPatches(t, opts.Chart)

	_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
	require.NoError(t, err)

	driftTestResource(api, "drifted-resource")

	opts.ValuesSet = []string{"key=changed"}
	opts.AutoRollback = true
	opts.InstallReportPath = filepath.Join(t.TempDir(), "report.json")

	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		s.failConfigMaps, s.failedApplyPersists = map[string]bool{"progress-resource": true}, true
	})

	_, err = ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
	require.Error(t, err)
	require.Equal(t, helmreleasestatus.StatusDeployed, progressPhaseRevisionStatuses(t, ctx, api)[3])

	report := readTestReleaseReport(t, opts.InstallReportPath)
	assert.Equal(t, []string{"update: ConfigMap/progress-resource"}, report.CompletedOperations, "the drifted resource is not updated by the rollback")
}

func TestReleaseInstall_AutoRollbackSkipsRevisionDeletedDuringDeploy(t *testing.T) {
	api := newProgressPhasesAPI(t)
	ctx := newStuckRevisionContext(t)
	manifest := addReleaseConfigMap(t, api, "progress-resource", nil)
	addProgressPhaseRevision(t, api, 1, manifest)
	addProgressPhaseRevision(t, api, 2, manifest)

	api.onRequest = cancelOnRequest(func() {
		api.state.RWTransaction(func(s *progressPhasesAPIState) {
			s.failConfigMaps = map[string]bool{"canceled-resource": true}
			delete(s.configMaps, "sh.helm.release.v1.progress-release.v1")
		})
	}, http.MethodPatch)

	opts := newStuckRevisionInstallOptions(t, api)
	opts.Chart = newCanceledDeployChart(t, api, manifest)
	opts.AutoRollback = true

	_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
	require.ErrorContains(t, err, `resource "ConfigMap/canceled-resource"`)

	assert.Equal(t, map[int]helmreleasestatus.Status{
		2: helmreleasestatus.StatusSuperseded, 3: helmreleasestatus.StatusFailed, 4: helmreleasestatus.StatusDeployed,
	}, progressPhaseRevisionStatuses(t, ctx, api))
}

func TestReleaseInstall_AutoRollbackWithHistoryLimit(t *testing.T) {
	tests := []struct {
		name         string
		targetStatus helmreleasestatus.Status
		wantStatuses map[int]helmreleasestatus.Status
	}{
		{
			name:         "deployed target is kept",
			targetStatus: helmreleasestatus.StatusDeployed,
			wantStatuses: map[int]helmreleasestatus.Status{1: helmreleasestatus.StatusSuperseded, 3: helmreleasestatus.StatusDeployed},
		},
		{
			name:         "superseded target is pruned",
			targetStatus: helmreleasestatus.StatusSuperseded,
			wantStatuses: map[int]helmreleasestatus.Status{3: helmreleasestatus.StatusDeployed},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newProgressPhasesAPI(t)
			ctx := newStuckRevisionContext(t)

			opts := installTestValuesRelease(t, ctx, api)
			opts.ValuesSet = []string{"key=changed", "note=changed"}
			opts.AutoRollback = true
			opts.ReleaseHistoryLimit = 1

			setTestRevisionStatus(t, api, 1, tt.targetStatus)
			api.state.RWTransaction(func(s *progressPhasesAPIState) {
				s.failConfigMaps, s.failedApplyPersists = map[string]bool{"progress-resource": true}, true
				s.updateMissingConfigMapNotFound = true
			})

			_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
			require.ErrorContains(t, err, `server-side apply resource "ConfigMap/progress-resource"`)

			assert.Equal(t, tt.wantStatuses, progressPhaseRevisionStatuses(t, ctx, api))

			stored := getTestReleaseResult(t, ctx, api, 3)
			assert.Equal(t, map[string]any{"key": "value", "note": "note"}, stored.Values)
			assert.Equal(t, "note", stored.Notes)
			api.state.RTransaction(func(s *progressPhasesAPIState) {
				assert.Equal(t, map[string]string{"key": "value"}, s.configMaps["progress-resource"].Data)
			})
		})
	}
}

func TestReleaseInstall_AutoRollbackWithoutDeployedRevision(t *testing.T) {
	api := newProgressPhasesAPI(t)
	ctx := newStuckRevisionContext(t)
	addProgressPhaseRevisionWithStatus(t, api, 1, "", helmreleasestatus.StatusFailed)

	opts := newStuckRevisionInstallOptions(t, api)
	opts.Chart = newStuckRevisionFailingChart(t, api)
	opts.AutoRollback = true

	_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
	require.Error(t, err)

	assert.Equal(t, map[int]helmreleasestatus.Status{
		1: helmreleasestatus.StatusFailed, 2: helmreleasestatus.StatusFailed,
	}, progressPhaseRevisionStatuses(t, ctx, api))
}

// Auto-rollback gives the resources and the release the metadata from the options of the failed
// install. Release rollback keeps the resource metadata and the release labels of the target revision,
// but not its release annotations.
func TestReleaseRollbackMetadata_AutoAndManual(t *testing.T) {
	for _, auto := range []bool{true, false} {
		t.Run(lo.Ternary(auto, "auto", "manual"), func(t *testing.T) {
			api := newProgressPhasesAPI(t)
			ctx := newStuckRevisionContext(t)

			api.state.RWTransaction(func(s *progressPhasesAPIState) { s.allowApply = true })

			opts := newStuckRevisionInstallOptions(t, api)
			opts.Chart = newTestValuesChart(t)
			opts.ReleaseLabels = map[string]string{"target": "one", "team": "one"}
			opts.ReleaseInfoAnnotations = map[string]string{"example.com/target": "one"}
			opts.ExtraAnnotations = map[string]string{"example.com/version": "one"}

			_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
			require.NoError(t, err)

			opts.ValuesSet = []string{"key=changed"}
			opts.ReleaseLabels = map[string]string{"team": "two"}
			opts.ReleaseInfoAnnotations = map[string]string{"example.com/failed": "two"}
			opts.ExtraAnnotations = map[string]string{"example.com/version": "two", "example.com/failed": "two"}
			opts.ExtraRuntimeAnnotations = map[string]string{"example.com/runtime": "two"}
			opts.AutoRollback = auto

			api.state.RWTransaction(func(s *progressPhasesAPIState) {
				s.failConfigMaps, s.failedApplyPersists = map[string]bool{"progress-resource": true}, true
			})

			_, err = ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
			require.Error(t, err)

			if !auto {
				rollbackOpts := newTestRollbackOptions(t, api, 1)
				rollbackOpts.ReleaseLabels = opts.ReleaseLabels
				rollbackOpts.ReleaseInfoAnnotations = opts.ReleaseInfoAnnotations
				rollbackOpts.ExtraRuntimeAnnotations = opts.ExtraRuntimeAnnotations
				require.NoError(t, ReleaseRollback(ctx, "progress-release", "progress-ns", rollbackOpts))
			}

			stored := getTestReleaseResult(t, ctx, api, 3)
			require.Equal(t, helmreleasestatus.StatusDeployed, stored.Release.Status)
			assert.Equal(t, "two", stored.Release.Labels["team"])
			assert.Equal(t, lo.Ternary(auto, "", "one"), stored.Release.Labels["target"])
			assert.Equal(t, "two", stored.Release.Annotations["example.com/failed"])
			assert.NotContains(t, stored.Release.Annotations, "example.com/target")

			require.Len(t, stored.ResourceSpecs, 1)

			api.state.RTransaction(func(s *progressPhasesAPIState) {
				for source, annotations := range map[string]map[string]string{
					"stored": stored.ResourceSpecs[0].Unstruct.GetAnnotations(), "live": s.configMaps["progress-resource"].Annotations,
				} {
					assert.Equal(t, lo.Ternary(auto, "two", "one"), annotations["example.com/version"], source)
					assert.Equal(t, lo.Ternary(auto, "two", ""), annotations["example.com/failed"], source)
					assert.Equal(t, lo.Ternary(source == "live", "two", ""), annotations["example.com/runtime"], source)
				}
			})
		})
	}
}

func TestReleaseRollback_DeletesNewResourcesOfFailedRevision(t *testing.T) {
	for _, auto := range []bool{true, false} {
		t.Run(lo.Ternary(auto, "auto", "manual"), func(t *testing.T) {
			api := newProgressPhasesAPI(t)
			ctx := newStuckRevisionContext(t)

			opts := installTestValuesRelease(t, ctx, api)
			opts.ValuesSet = []string{"key=changed"}
			opts.AutoRollback = auto
			addTestChartFile(t, opts.Chart, "templates/new.yaml", `apiVersion: v1
kind: ConfigMap
metadata:
  name: new-resource
  annotations:
    werf.io/track-termination-mode: NonBlocking
    werf.io/weight: "-10"
`)

			api.state.RWTransaction(func(s *progressPhasesAPIState) {
				s.failConfigMaps, s.failedApplyPersists = map[string]bool{"progress-resource": true}, true
			})

			_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
			require.Error(t, err)

			if !auto {
				assert.Empty(t, deletedResourceConfigMaps(api), "the failed revision keeps its new resources")
				require.NoError(t, ReleaseRollback(ctx, "progress-release", "progress-ns", newTestRollbackOptions(t, api, 1)))
			}

			assert.Equal(t, []string{"new-resource"}, deletedResourceConfigMaps(api))
			assert.Equal(t, helmreleasestatus.StatusDeployed, progressPhaseRevisionStatuses(t, ctx, api)[3])
		})
	}
}
