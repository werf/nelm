package action

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/werf/logboek"
	"github.com/werf/nelm/v2/pkg/common"
	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	chartv2 "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	status "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/kube"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func TestRollbackWithUnavailablePredecessorArchive(t *testing.T) {
	const name, ns = "progress-release", "progress-ns"

	api := newProgressPhasesAPI(t)
	manifest := addReleaseConfigMap(t, api, "progress-resource", nil)
	addProgressPhaseRevisionWithStatus(t, api, 1, manifest, status.StatusSuperseded)
	ctx := logboek.NewContext(t.Context(), logboek.NewLogger(io.Discard, io.Discard))
	kc, err := kube.NewKubeConfig(ctx, kube.KubeConfigOptions{KubeConnectionOptions: api.kubeOpts, KubeContextNamespace: ns})
	require.NoError(t, err)
	factory, err := kube.NewClientFactory(ctx, kc)
	require.NoError(t, err)
	store, err := release.NewReleaseStorage(ctx, ns, "configmap", factory, release.ReleaseStorageOptions{})
	require.NoError(t, err)
	acc, err := getTestRelease(ctx, store, ns, name, 1)
	require.NoError(t, err)
	rel, err := release.ReleaserToV1Release(acc.Releaser())
	require.NoError(t, err)

	noise := make([]byte, 1600000)
	_, err = rand.NewChaCha8([32]byte{44}).Read(noise)
	require.NoError(t, err)

	exact := json.Number("9007199254740993")
	rel.Version = 2
	rel.Config = map[string]any{"large": base64.StdEncoding.EncodeToString(noise), "exact": exact}
	rel.Chart.Values = map[string]any{"exact": exact}

	history, err := release.BuildHistory(ctx, name, store)
	require.NoError(t, err)
	require.NoError(t, history.CreateRelease(ctx, acc))

	rel.Version = 3
	rel.Info.Status = status.StatusFailed

	require.NoError(t, history.CreateRelease(ctx, acc))
	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		s.allowApply = true
		for k := range s.configMaps {
			if strings.HasPrefix(k, "nelm.release.v1.progress-release.v3.archive.") {
				delete(s.configMaps, k)
			}
		}
	})
	err = ReleaseRollback(ctx, name, ns, ReleaseRollbackOptions{Revision: 2, LegacyNoReleaseLock: true, KubeConnectionOptions: api.kubeOpts, TrackingOptions: common.TrackingOptions{NoProgressTablePrint: true, NoFinalTracking: true}, ReleaseStorageDriver: "configmap", TempDirPath: t.TempDir()})
	require.NoError(t, err)
	got, err := getTestRelease(ctx, store, ns, name, 4)
	require.NoError(t, err)
	gotRel, err := release.ReleaserToV1Release(got.Releaser())
	require.NoError(t, err)
	require.Equal(t, exact, gotRel.Config["exact"])
	require.Equal(t, exact, gotRel.Chart.Values["exact"])
	t.Run("implicit target after copied guards", func(t *testing.T) {
		api.state.RWTransaction(func(s *progressPhasesAPIState) {
			for _, v := range []int{5, 6} {
				guard := s.configMaps["sh.helm.release.v1.progress-release.v4"]
				guard.Name = fmt.Sprintf("sh.helm.release.v1.progress-release.v%d", v)
				guard.Labels = maps.Clone(guard.Labels)
				guard.Labels["version"] = fmt.Sprint(v)
				delete(guard.Labels, "werf.io/nelm-storage-state-uid")
				guard.Annotations = nil
				s.configMaps[guard.Name] = guard
			}
		})
		require.NoError(t, ReleaseRollback(ctx, name, ns, ReleaseRollbackOptions{LegacyNoReleaseLock: true, KubeConnectionOptions: api.kubeOpts, TrackingOptions: common.TrackingOptions{NoProgressTablePrint: true, NoFinalTracking: true}, ReleaseStorageDriver: "configmap", TempDirPath: t.TempDir()}))
	})
}

func TestMultipartRescueRollbackReadsSourceGroupsOnce(t *testing.T) {
	const name, ns = "progress-release", "progress-ns"

	for _, tailStatus := range []status.Status{status.StatusDeployed, status.StatusFailed} {
		t.Run(tailStatus.String(), func(t *testing.T) {
			api := newProgressPhasesAPI(t)
			manifest := addReleaseConfigMap(t, api, "progress-resource", nil)
			addProgressPhaseRevisionWithStatus(t, api, 2, manifest, status.StatusPendingRollback)
			addProgressPhaseRevisionWithStatus(t, api, 3, manifest, tailStatus)
			ctx := logboek.NewContext(t.Context(), logboek.NewLogger(io.Discard, io.Discard))
			kc, err := kube.NewKubeConfig(ctx, kube.KubeConfigOptions{KubeConnectionOptions: api.kubeOpts, KubeContextNamespace: ns})
			require.NoError(t, err)
			factory, err := kube.NewClientFactory(ctx, kc)
			require.NoError(t, err)
			store, err := release.NewReleaseStorage(ctx, ns, "configmap", factory, release.ReleaseStorageOptions{})
			require.NoError(t, err)
			acc, err := getTestRelease(ctx, store, ns, name, 2)
			require.NoError(t, err)
			rel, err := release.ReleaserToV1Release(acc.Releaser())
			require.NoError(t, err)

			noise := make([]byte, 1600000)
			_, err = rand.NewChaCha8([32]byte{44}).Read(noise)
			require.NoError(t, err)

			exact := json.Number("9007199254740993")
			rel.Version = 1
			rel.Info.Status = status.StatusDeployed
			rel.Config = map[string]any{"large": base64.StdEncoding.EncodeToString(noise), "exact": exact}
			rel.Chart.Values = map[string]any{"exact": exact}

			history, err := release.BuildHistory(ctx, name, store)
			require.NoError(t, err)
			require.NoError(t, history.CreateRelease(ctx, acc))
			_, err = history.HandleFailedHelmOperations(ctx, release.HandleFailedHelmOperationsOptions{ReadOnly: true})
			require.ErrorContains(t, err, "roll back explicitly to revision 1")

			api.state.RWTransaction(func(s *progressPhasesAPIState) {
				s.allowApply = true
				s.requests = nil
			})
			require.NoError(t, ReleaseRollback(ctx, name, ns, ReleaseRollbackOptions{Revision: 1, LegacyNoReleaseLock: true, KubeConnectionOptions: api.kubeOpts, TrackingOptions: common.TrackingOptions{NoProgressTablePrint: true, NoFinalTracking: true}, ReleaseStorageDriver: "configmap", TempDirPath: t.TempDir()}))

			var requests []string
			api.state.RTransaction(func(s *progressPhasesAPIState) { requests = slices.Clone(s.requests) })

			reads := map[string]int{}

			groups := map[string]bool{}
			for _, request := range requests {
				part, match := strings.CutPrefix(request, "GET /api/v1/namespaces/"+ns+"/configmaps/nelm.release.v1."+name+".v1.")
				if match && strings.Contains(part, ".part-") {
					reads[part]++
					group, _, _ := strings.Cut(part, ".")
					groups[group] = true
				}
			}

			assert.ElementsMatch(t, []string{"archive", "config", "defaults", "resources"}, slices.Collect(maps.Keys(groups)))

			for path, count := range reads {
				assert.Equal(t, 1, count, path)
			}

			got, err := getTestRelease(ctx, store, ns, name, 4)
			require.NoError(t, err)
			restored, err := release.ReleaserToV1Release(got.Releaser())
			require.NoError(t, err)
			assert.Equal(t, exact, restored.Config["exact"])
			assert.Equal(t, exact, restored.Chart.Values["exact"])
		})
	}
}

func TestReleaseInstall_AutoRollbackRestoresPrunedMultipartRevision(t *testing.T) {
	const name, ns = "progress-release", "progress-ns"

	api := newProgressPhasesAPI(t)
	manifest := addReleaseConfigMap(t, api, "progress-resource", nil)
	ctx := newStuckRevisionContext(t)

	kc, err := kube.NewKubeConfig(ctx, kube.KubeConfigOptions{KubeConnectionOptions: api.kubeOpts, KubeContextNamespace: ns})
	require.NoError(t, err)
	factory, err := kube.NewClientFactory(ctx, kc)
	require.NoError(t, err)
	store, err := release.NewReleaseStorage(ctx, ns, "configmap", factory, release.ReleaseStorageOptions{})
	require.NoError(t, err)

	archiveFile := make([]byte, 1600000)
	_, err = rand.NewChaCha8([32]byte{44}).Read(archiveFile)
	require.NoError(t, err)
	predecessor, err := helmrel.NewAccessor(&helmrelease.Release{
		Name:      name,
		Namespace: ns,
		Version:   1,
		Info:      &helmrelease.Info{Status: status.StatusSuperseded},
		Chart: &chartv2.Chart{
			Metadata: &chartv2.Metadata{APIVersion: chartv2.APIVersionV2, Name: "progress-chart", Version: "1.0.0"},
			Files:    []*chartcommon.File{{Name: "archive.bin", Data: archiveFile}},
		},
		Config:   map[string]any{"rollback": "predecessor"},
		Manifest: manifest,
	})
	require.NoError(t, err)
	history, err := release.BuildHistory(ctx, name, store)
	require.NoError(t, err)
	require.NoError(t, history.CreateRelease(ctx, predecessor))
	revisions := history.Revisions()
	require.Len(t, revisions, 1)
	require.True(t, revisions[0].Multipart)

	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		s.allowApply = true
		s.failConfigMaps = map[string]bool{"progress-resource": true}
		s.failedApplyPersists = true
	})

	chartPath := newProgressPhasesChart(t)
	require.NoError(t, os.MkdirAll(filepath.Join(chartPath, "templates"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(chartPath, "templates", "cm.yaml"), []byte(strings.Replace(manifest, `"key":"value"`, `"key":"changed"`, 1)), 0o600))

	opts := newStuckRevisionInstallOptions(t, api)
	opts.Chart = chartPath
	opts.AutoRollback = true
	opts.ReleaseHistoryLimit = 1

	_, err = ReleaseInstall(ctx, name, ns, opts)
	require.ErrorContains(t, err, `server-side apply resource "ConfigMap/progress-resource"`)

	assert.Equal(t, map[int]status.Status{3: status.StatusDeployed}, progressPhaseRevisionStatuses(t, ctx, api))
	rolledBack, err := getTestRelease(ctx, store, ns, name, 3)
	require.NoError(t, err)
	stored, err := release.ReleaserToV1Release(rolledBack.Releaser())
	require.NoError(t, err)
	assert.Equal(t, predecessor.Config(), stored.Config)
	require.Len(t, stored.Chart.Files, 1)
	assert.Equal(t, "archive.bin", stored.Chart.Files[0].Name)
	assert.True(t, slices.Equal(archiveFile, stored.Chart.Files[0].Data), "the rollback keeps the predecessor's chart archive")
	api.state.RTransaction(func(s *progressPhasesAPIState) {
		assert.NotContains(t, s.configMaps, "nelm.release.v1.progress-release.v1.state")
		assert.Equal(t, map[string]string{"key": "value"}, s.configMaps["progress-resource"].Data)
	})
}

func TestSavedPatchesPreserveScopeOrderAndDisable(t *testing.T) {
	for _, disable := range []bool{false, true} {
		t.Run(map[bool]string{false: "enabled", true: "disabled"}[disable], func(t *testing.T) {
			ctx := context.Background()
			resources := &release.RevisionResources{Patches: []release.RevisionPatchFile{
				{ChartScope: "app/charts/sub", Data: []byte("diffPatches:\n- patch: '.data.value += \"S\"'\n")},
				{ChartScope: "app", Data: []byte("diffPatches:\n- patch: '.data.value += \"R\"'\n")},
			}}
			file := filepath.Join(t.TempDir(), "patches.yaml")
			require.NoError(t, os.WriteFile(file, []byte("diffPatches:\n- patch: '.data.value += \"P\"'\n"), 0o600))
			patches, err := resolveSavedDiffPatches(ctx, resources, disable, []string{file}, spec.Patches{
				Diff: []spec.Patch{{Patch: `.data.value += "L"`}},
			})
			require.NoError(t, err)

			for _, chartScope := range []string{"app", "app/charts/sub"} {
				obj := &unstructured.Unstructured{
					Object: map[string]any{
						"apiVersion": "v1",
						"kind":       "ConfigMap",
						"metadata":   map[string]any{"name": "app"},
						"data":       map[string]any{"value": ""},
					},
				}
				meta := spec.NewResourceMetaFromUnstructured(obj, "ns", chartScope+"/templates/app.yaml")
				result, err := spec.ApplyPatches(ctx, patches.Diff, meta, "ns", obj, spec.ApplyPatchesOptions{})
				require.NoError(t, err)

				expected := "RPL"
				if chartScope == "app/charts/sub" {
					expected = "SRPL"
				}

				if disable {
					expected = "PL"
				}

				assert.Equal(t, expected, result.Object["data"].(map[string]any)["value"])
			}
		})
	}
}

func TestUninstallReportIncludesFinalCleanup(t *testing.T) {
	for _, expected := range []status.Status{status.StatusUninstalled, status.StatusFailed} {
		t.Run(string(expected), func(t *testing.T) {
			api := newProgressPhasesAPI(t)
			manifest := addReleaseConfigMap(t, api, "cm", nil)
			addProgressPhaseRevisionWithStatus(t, api, 1, manifest, status.StatusDeployed)

			if expected == status.StatusFailed {
				api.state.RWTransaction(func(s *progressPhasesAPIState) {
					s.forbiddenListSelector = "name=progress-release,owner=helm,werf.io/nelm-storage-placeholder"
				})
			}

			reportPath := filepath.Join(t.TempDir(), "report.json")

			err := ReleaseUninstall(newChartRenderInstallContext(t), "progress-release", "progress-ns", ReleaseUninstallOptions{
				KubeConnectionOptions: api.kubeOpts,
				TrackingOptions:       common.TrackingOptions{NoProgressTablePrint: true},
				LegacyNoReleaseLock:   true,
				ReleaseStorageDriver:  "configmap",
				UninstallReportPath:   reportPath,
				TempDirPath:           t.TempDir(),
			})
			if expected == status.StatusFailed {
				require.ErrorContains(t, err, "clean up release storage")
			} else {
				require.NoError(t, err)
			}

			body, err := os.ReadFile(reportPath)
			require.NoError(t, err)

			var report ReleaseReportV3
			require.NoError(t, json.Unmarshal(body, &report))
			require.Equal(t, expected, report.Status)
			require.NotEmpty(t, report.CompletedOperations)
			require.Empty(t, report.FailedOperations)
		})
	}
}
