package action

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/werf/logboek"
	"github.com/werf/nelm/v2/pkg/common"
	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	chartv2 "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	status "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/kube"
	"github.com/werf/nelm/v2/pkg/plan"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

type multipartTestRequest struct {
	accept string
	method string
	path   string
	query  string
}

type fixedRevisionLoader struct {
	data *release.RevisionData
}

func (l fixedRevisionLoader) LoadRevision(ctx context.Context, revision release.Revision, opts release.LoadRevisionOptions) (*release.RevisionData, error) {
	projection := *l.data
	projection.Revision = revision

	projection.Loaded = opts
	if !opts.Resources {
		projection.Resources = nil
	}

	return &projection, nil
}

func TestMultipartCopiedHelmHeadFailsClosed(t *testing.T) {
	const name, ns = "progress-release", "progress-ns"

	api := newProgressPhasesAPI(t)
	manifest := addReleaseConfigMap(t, api, "progress-resource", nil)
	ctx, history := newMultipartTestHistory(t, api)
	require.NoError(t, history.CreateRelease(ctx, release.NewReleaseFromAccessor(newMultipartTestRelease(t, 1, status.StatusSuperseded, manifest))))
	require.NoError(t, history.CreateRelease(ctx, release.NewReleaseFromAccessor(newMultipartTestRelease(t, 2, status.StatusDeployed, manifest))))

	// helm rollback 1 supersedes v2 and publishes v3 as a copy of the v1 head, labels included.
	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		current := s.configMaps["sh.helm.release.v1."+name+".v2"]
		currentBody := decodeMultipartTestHead(t, current)
		currentBody["info"].(map[string]any)["status"] = status.StatusSuperseded.String()
		current.Labels = maps.Clone(current.Labels)
		current.Labels["status"] = status.StatusSuperseded.String()
		current.Data = map[string]string{"release": encodeMultipartTestHead(t, currentBody)}
		s.configMaps[current.Name] = current

		source := s.configMaps["sh.helm.release.v1."+name+".v1"]
		body := decodeMultipartTestHead(t, source)
		body["version"] = 3
		body["info"] = map[string]any{"status": status.StatusDeployed.String(), "description": "Rollback to 1"}
		key := "sh.helm.release.v1." + name + ".v3"
		labels := maps.Clone(source.Labels)
		labels["version"], labels["status"] = "3", status.StatusDeployed.String()
		s.configMaps[key] = corev1.ConfigMap{
			TypeMeta:   source.TypeMeta,
			ObjectMeta: metav1.ObjectMeta{Name: key, Namespace: ns, UID: types.UID("uid-" + key), ResourceVersion: "1", Labels: labels},
			Data:       map[string]string{"release": encodeMultipartTestHead(t, body)},
		}
		s.allowApply = true
	})
	before := multipartTestObjects(api)

	_, err := ReleaseGet(ctx, name, ns, ReleaseGetOptions{KubeConnectionOptions: api.kubeOpts, OutputNoPrint: true, ReleaseStorageDriver: "configmap", Revision: 3, TempDirPath: t.TempDir()})
	require.ErrorIs(t, err, release.ErrReleaseUndecodable)

	opts := newStuckRevisionInstallOptions(t, api)
	opts.Chart = newMultipartTestChart(t, strings.Replace(manifest, `"key":"value"`, `"key":"changed"`, 1), false)
	_, err = ReleaseInstall(ctx, name, ns, opts)
	require.ErrorIs(t, err, release.ErrReleaseUndecodable)

	err = ReleaseRollback(ctx, name, ns, ReleaseRollbackOptions{Revision: 1, LegacyNoReleaseLock: true, KubeConnectionOptions: api.kubeOpts, TrackingOptions: common.TrackingOptions{NoProgressTablePrint: true, NoFinalTracking: true}, ReleaseStorageDriver: "configmap", TempDirPath: t.TempDir()})
	require.ErrorIs(t, err, release.ErrReleaseUndecodable)

	assert.Equal(t, before, multipartTestObjects(api), "a copied head must not be adopted, rescued or cleaned up")
}

func TestMultipartHelmUninstallingHeadFailsBeforeWrites(t *testing.T) {
	const name, ns = "progress-release", "progress-ns"

	operations := map[string]func(ctx context.Context, api *progressPhasesAPI, chart string) error{
		"install": func(ctx context.Context, api *progressPhasesAPI, chart string) error {
			opts := newStuckRevisionInstallOptions(t, api)
			opts.Chart = chart
			_, err := ReleaseInstall(ctx, name, ns, opts)

			return err
		},
		"rollback": func(ctx context.Context, api *progressPhasesAPI, _ string) error {
			return ReleaseRollback(ctx, name, ns, ReleaseRollbackOptions{Revision: 1, LegacyNoReleaseLock: true, KubeConnectionOptions: api.kubeOpts, TrackingOptions: common.TrackingOptions{NoProgressTablePrint: true, NoFinalTracking: true}, ReleaseStorageDriver: "configmap", TempDirPath: t.TempDir()})
		},
		"uninstall": func(ctx context.Context, api *progressPhasesAPI, _ string) error {
			return ReleaseUninstall(ctx, name, ns, ReleaseUninstallOptions{KubeConnectionOptions: api.kubeOpts, TrackingOptions: common.TrackingOptions{NoProgressTablePrint: true}, LegacyNoReleaseLock: true, ReleaseStorageDriver: "configmap", TempDirPath: t.TempDir()})
		},
	}
	for operation, run := range operations {
		t.Run(operation, func(t *testing.T) {
			api := newProgressPhasesAPI(t)
			manifest := addReleaseConfigMap(t, api, "progress-resource", nil)
			ctx, history := newMultipartTestHistory(t, api)
			require.NoError(t, history.CreateRelease(ctx, release.NewReleaseFromAccessor(newMultipartTestRelease(t, 1, status.StatusDeployed, manifest))))

			// An interrupted helm uninstall rewrites the head status and keeps the user labels.
			api.state.RWTransaction(func(s *progressPhasesAPIState) {
				key := "sh.helm.release.v1." + name + ".v1"
				head := s.configMaps[key]
				body := decodeMultipartTestHead(t, head)
				body["info"].(map[string]any)["status"] = status.StatusUninstalling.String()
				body["info"].(map[string]any)["description"] = "Deletion in progress (or silently failed)"
				head.Labels = maps.Clone(head.Labels)
				head.Labels["status"] = status.StatusUninstalling.String()
				head.Data = map[string]string{"release": encodeMultipartTestHead(t, body)}
				s.configMaps[key] = head
				s.allowApply = true
			})

			chart := newMultipartTestChart(t, strings.Replace(manifest, `"key":"value"`, `"key":"changed"`, 1), false)
			before := multipartTestObjects(api)

			require.Error(t, run(ctx, api, chart))
			assert.Equal(t, before, multipartTestObjects(api), "Helm-uninstalling multipart revision must fail before any write")
		})
	}
}

func TestMultipartInheritedHeadLabelOnOrdinaryRevision(t *testing.T) {
	const name, ns = "progress-release", "progress-ns"

	api := newProgressPhasesAPI(t)
	manifest := addReleaseConfigMap(t, api, "progress-resource", nil)
	ctx, history := newMultipartTestHistory(t, api)
	require.NoError(t, history.CreateRelease(ctx, release.NewReleaseFromAccessor(newMultipartTestRelease(t, 1, status.StatusSuperseded, manifest))))

	// helm upgrade writes an ordinary v2 that inherits the user labels of v1.
	addProgressPhaseRevisionWithStatus(t, api, 2, manifest, status.StatusDeployed)
	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		head := s.configMaps["sh.helm.release.v1."+name+".v2"]
		head.Labels["werf.io/release-role"] = "multipart-head"
		s.configMaps[head.Name] = head
		s.allowApply = true
	})
	requests := recordMultipartTestRequests(api)

	got, err := ReleaseGet(ctx, name, ns, ReleaseGetOptions{KubeConnectionOptions: api.kubeOpts, OutputNoPrint: true, ReleaseStorageDriver: "configmap", Revision: 2, TempDirPath: t.TempDir()})
	require.NoError(t, err)
	assert.Equal(t, status.StatusDeployed, got.Release.Status)

	opts := newStuckRevisionInstallOptions(t, api)
	opts.Chart = newMultipartTestChart(t, strings.Replace(manifest, `"key":"value"`, `"key":"changed"`, 1), false)
	_, err = ReleaseInstall(ctx, name, ns, opts)
	require.NoError(t, err)

	for _, request := range requests() {
		assert.NotContains(t, request.path, "nelm.release.v1."+name+".v2", "an inherited label is no evidence of parts")
	}

	assert.Equal(t, status.StatusDeployed, progressPhaseRevisionStatuses(t, ctx, api)[3])
}

func TestMultipartInstallReadsPredecessorGroupsDirectly(t *testing.T) {
	const name = "progress-release"

	api := newProgressPhasesAPI(t)
	manifest := addReleaseConfigMap(t, api, "progress-resource", nil)
	ctx, history := newMultipartTestHistory(t, api)
	require.NoError(t, history.CreateRelease(ctx, release.NewReleaseFromAccessor(newMultipartTestRelease(t, 1, status.StatusDeployed, manifest))))

	opts := newStuckRevisionInstallOptions(t, api)
	opts.Chart = newMultipartTestChart(t, strings.Replace(manifest, `"key":"value"`, `"key":"changed"`, 1), false)

	api.state.RWTransaction(func(s *progressPhasesAPIState) { s.allowApply = true })
	requests := recordMultipartTestRequests(api)

	_, err := ReleaseInstall(ctx, name, "progress-ns", opts)
	require.NoError(t, err)

	reads := map[string]int{}

	groups := map[string]bool{}
	for _, request := range requests() {
		key, isStorage := strings.CutPrefix(request.path, "/api/v1/namespaces/progress-ns/configmaps/")
		if request.method != http.MethodGet {
			continue
		}

		if !isStorage {
			if strings.Contains(request.query, name) {
				assert.Contains(t, request.accept, "PartialObjectMetadata", "listing release storage must not fetch bodies: %s", request.query)
			}

			continue
		}

		assert.NotEqual(t, "nelm.release.v1."+name+".v1", key, "the format has no state object to read")

		if part, found := strings.CutPrefix(key, "nelm.release.v1."+name+".v1."); found && !strings.Contains(request.accept, "PartialObjectMetadata") {
			reads[part]++
			group, _, _ := strings.Cut(part, ".")
			groups[group] = true
		}

		if key == "sh.helm.release.v1."+name+".v1" {
			reads[key]++
		}
	}

	for path, count := range reads {
		assert.Equal(t, 1, count, path)
	}

	assert.ElementsMatch(t, []string{"resources"}, slices.Collect(maps.Keys(groups)))
}

func TestMultipartOrphanPartsAreReclaimedOnCreate(t *testing.T) {
	const name, ns = "progress-release", "progress-ns"

	api := newProgressPhasesAPI(t)
	manifest := addReleaseConfigMap(t, api, "progress-resource", nil)
	ctx, history := newMultipartTestHistory(t, api)
	require.NoError(t, history.CreateRelease(ctx, release.NewReleaseFromAccessor(newMultipartTestRelease(t, 1, status.StatusSuperseded, manifest))))
	require.NoError(t, history.CreateRelease(ctx, release.NewReleaseFromAccessor(newMultipartTestRelease(t, 2, status.StatusDeployed, manifest))))

	// Helm can remove a history record without knowing about its parts.
	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		delete(s.configMaps, "sh.helm.release.v1."+name+".v2")
		head := s.configMaps["sh.helm.release.v1."+name+".v1"]
		body := decodeMultipartTestHead(t, head)
		body["info"].(map[string]any)["status"] = status.StatusDeployed.String()
		head.Labels = maps.Clone(head.Labels)
		head.Labels["status"] = status.StatusDeployed.String()
		head.Data = map[string]string{"release": encodeMultipartTestHead(t, body)}
		s.configMaps[head.Name] = head
		s.allowApply = true
	})
	before := multipartTestObjects(api)
	require.NotEmpty(t, multipartTestParts(before, 2))

	result, err := ReleaseHistory(ctx, name, ns, ReleaseHistoryOptions{KubeConnectionOptions: api.kubeOpts, OutputNoPrint: true, ReleaseStorageDriver: "configmap", TempDirPath: t.TempDir()})
	require.NoError(t, err)
	assert.Equal(t, []int{1}, lo.Map(result.Releases, func(r *ReleaseHistoryResultRelease, _ int) int { return r.Revision }), "parts without a head are not a revision")

	got, err := ReleaseGet(ctx, name, ns, ReleaseGetOptions{KubeConnectionOptions: api.kubeOpts, OutputNoPrint: true, ReleaseStorageDriver: "configmap", TempDirPath: t.TempDir()})
	require.NoError(t, err)
	assert.Equal(t, 1, got.Release.Revision)
	assert.Equal(t, before, multipartTestObjects(api), "reads must not remove orphan parts")

	opts := newStuckRevisionInstallOptions(t, api)
	opts.Chart = newMultipartTestChart(t, strings.Replace(manifest, `"key":"value"`, `"key":"changed"`, 1), true)
	opts.ReleaseHistoryLimit = 1
	_, err = ReleaseInstall(ctx, name, ns, opts)
	require.NoError(t, err)

	after := multipartTestObjects(api)
	assert.NotEmpty(t, multipartTestParts(after, 2))

	for _, key := range multipartTestParts(before, 2) {
		assert.NotEqual(t, before[key], after[key], "orphan part %s must be replaced", key)
	}
}

func TestMultipartPlanReadsPredecessorArchiveOnlyForArtifact(t *testing.T) {
	const name = "progress-release"

	for _, saveArtifact := range []bool{false, true} {
		t.Run("artifact "+strconv.FormatBool(saveArtifact), func(t *testing.T) {
			api := newProgressPhasesAPI(t)
			manifest := addReleaseConfigMap(t, api, "progress-resource", nil)
			ctx, history := newMultipartTestHistory(t, api)
			require.NoError(t, history.CreateRelease(ctx, release.NewReleaseFromAccessor(newMultipartTestRelease(t, 1, status.StatusDeployed, manifest))))

			opts := ReleasePlanInstallOptions{
				KubeConnectionOptions:        api.kubeOpts,
				Chart:                        newMultipartTestChart(t, strings.Replace(manifest, `"key":"value"`, `"key":"changed"`, 1), false),
				ReleaseInstallRuntimeOptions: common.ReleaseInstallRuntimeOptions{ReleaseStorageDriver: "configmap"},
				SkipPlanArtifact:             !saveArtifact,
				TempDirPath:                  t.TempDir(),
			}
			if saveArtifact {
				opts.PlanArtifactPath = filepath.Join(t.TempDir(), "plan.gz")
			}

			requests := recordMultipartTestRequests(api)

			_, err := ReleasePlanInstall(ctx, name, "progress-ns", opts)
			require.NoError(t, err)

			reads := map[string]int{}
			groups := map[string]bool{}

			for _, request := range requests() {
				part, found := strings.CutPrefix(request.path, "/api/v1/namespaces/progress-ns/configmaps/nelm.release.v1."+name+".v1.")
				if !found || request.method != http.MethodGet || strings.Contains(request.accept, "PartialObjectMetadata") {
					continue
				}

				reads[part]++
				group, _, _ := strings.Cut(part, ".")
				groups[group] = true
			}

			for part, count := range reads {
				assert.Equal(t, 1, count, part)
			}

			if !saveArtifact {
				assert.ElementsMatch(t, []string{"resources"}, slices.Collect(maps.Keys(groups)))

				return
			}

			assert.ElementsMatch(t, []string{"resources", "archive"}, slices.Collect(maps.Keys(groups)))

			saved, err := ReadPlanArtifact(ctx, opts.PlanArtifactPath, "", t.TempDir())
			require.NoError(t, err)

			info, found := lo.Find(saved.Data.ReleaseInfos, func(info *plan.ReleaseInfo) bool { return info.Revision.Version == 1 })
			require.True(t, found)

			op, found := lo.Find(saved.Data.Plan.Operations(), func(op *plan.Operation) bool {
				config, ok := op.Config.(*plan.OperationConfigUpdateRelease)

				return ok && config.Release.Version() == 1
			})
			require.True(t, found)

			for want, rel := range map[status.Status]*release.Release{
				status.StatusDeployed:   info.Release,
				status.StatusSuperseded: op.Config.(*plan.OperationConfigUpdateRelease).Release,
			} {
				assert.Equal(t, want, rel.Status())

				chrt, err := rel.Chart(ctx)
				require.NoError(t, err)
				assert.True(t, lo.ContainsBy(chrt.Files(), func(file *chartcommon.File) bool { return file.Name == "archive.bin" }), "the saved revision %s keeps its chart", want)
			}
		})
	}
}

func TestMultipartRevisionStoresOnlyHelmHeadAndParts(t *testing.T) {
	const name, ns = "progress-release", "progress-ns"

	api := newProgressPhasesAPI(t)
	manifest := addReleaseConfigMap(t, api, "progress-resource", nil)
	ctx, history := newMultipartTestHistory(t, api)
	require.NoError(t, history.CreateRelease(ctx, release.NewReleaseFromAccessor(newMultipartTestRelease(t, 1, status.StatusDeployed, manifest))))

	api.state.RTransaction(func(s *progressPhasesAPIState) {
		assert.NotContains(t, s.configMaps, "nelm.release.v1."+name+".v1", "the format has no separate state object")

		head, found := s.configMaps["sh.helm.release.v1."+name+".v1"]
		require.True(t, found)
		assert.Equal(t, "multipart-head", head.Labels["werf.io/release-role"])
		assert.Equal(t, "helm", head.Labels["owner"])
		assert.Equal(t, "deployed", head.Labels["status"])

		body := decodeMultipartTestHead(t, head)
		assert.NotEqual(t, manifest, body["manifest"], "the head carries a diagnostic manifest instead of the payload")
		chart := body["chart"].(map[string]any)
		assert.NotContains(t, chart["metadata"], "annotations", "Nelm metadata lives in the release file")
		assert.Equal(t, "This release uses Nelm multipart storage. Manage it with Nelm.", body["info"].(map[string]any)["description"], "Helm sees the diagnostic description")

		files := chart["files"].([]any)
		require.Len(t, files, 1)
		assert.Equal(t, ".nelm/release.json", files[0].(map[string]any)["name"])
		data, err := base64.StdEncoding.DecodeString(files[0].(map[string]any)["data"].(string))
		require.NoError(t, err)

		var file map[string]any

		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		require.NoError(t, decoder.Decode(&file))
		assert.ElementsMatch(t, []string{"formatVersion", "name", "namespace", "revision", "groups", "description"}, slices.Collect(maps.Keys(file)))
		assert.Equal(t, "v1", file["formatVersion"])
		assert.Equal(t, name, file["name"])
		assert.Equal(t, ns, file["namespace"])
		assert.Equal(t, json.Number("1"), file["revision"])
		assert.Equal(t, "Install complete", file["description"])
		assert.ElementsMatch(t, []string{"archive", "resources"}, slices.Collect(maps.Keys(file["groups"].(map[string]any))))

		groups := map[string]bool{}
		for key, cm := range s.configMaps {
			if cm.Labels["owner"] != "nelm" {
				continue
			}

			group := cm.Labels["werf.io/release-group"]
			groups[group] = true

			assert.Equal(t, "part", cm.Labels["werf.io/release-role"], key)
			assert.Equal(t, name, cm.Labels["name"], key)
			assert.Equal(t, "1", cm.Labels["version"], key)
			assert.True(t, strings.HasPrefix(key, "nelm.release.v1."+name+".v1."+group+".part-"), key)
		}

		assert.ElementsMatch(t, []string{"archive", "resources"}, slices.Collect(maps.Keys(groups)))
	})

	revisions, err := history.Revisions(ctx)
	require.NoError(t, err)
	require.Len(t, revisions, 1)
	data, err := history.LoadRevision(ctx, revisions[0], release.LoadRevisionOptions{})
	require.NoError(t, err)
	assert.Equal(t, "Install complete", data.Description, "Nelm reads the real description")
}

func TestMultipartRollbackAfterOrdinaryHelmRevisionsReadsSourceGroupsOnce(t *testing.T) {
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

			history, err := release.BuildHistory(ctx, name, store, release.BuildHistoryOptions{})
			require.NoError(t, err)
			require.NoError(t, history.CreateRelease(ctx, release.NewReleaseFromAccessor(acc)))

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

			assert.ElementsMatch(t, []string{"archive", "resources"}, slices.Collect(maps.Keys(groups)))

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
	history, err := release.BuildHistory(ctx, name, store, release.BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)
	require.NoError(t, history.CreateRelease(ctx, release.NewReleaseFromAccessor(predecessor)))
	revisions, err := history.Revisions(ctx)
	require.NoError(t, err)
	require.Len(t, revisions, 1)
	require.NotEmpty(t, multipartTestParts(multipartTestObjects(api), 1))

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
		for key, cm := range s.configMaps {
			assert.False(t, cm.Labels["name"] == name && cm.Labels["version"] == "1", "pruned revision 1 left %s", key)
		}

		assert.Equal(t, map[string]string{"key": "value"}, s.configMaps["progress-resource"].Data)
	})
}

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

	history, err := release.BuildHistory(ctx, name, store, release.BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)
	require.NoError(t, history.CreateRelease(ctx, release.NewReleaseFromAccessor(acc)))

	rel.Version = 3
	rel.Info.Status = status.StatusFailed

	require.NoError(t, history.CreateRelease(ctx, release.NewReleaseFromAccessor(acc)))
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
}

func TestSavedPatchesPreserveScopeOrderAndDisable(t *testing.T) {
	for _, disable := range []bool{false, true} {
		t.Run(map[bool]string{false: "enabled", true: "disabled"}[disable], func(t *testing.T) {
			ctx := context.Background()
			data := &release.RevisionData{
				Chart:     &release.ReleaseSummaryChart{Name: "app"},
				Resources: &release.RevisionResources{Patches: []byte("diffPatches:\n- patch: '.data.value += \"R\"'\n")},
			}
			stored := release.NewReleaseFromRevision(release.Revision{Name: "app", Namespace: "ns", Version: 1}, fixedRevisionLoader{data: data})
			file := filepath.Join(t.TempDir(), "patches.yaml")
			require.NoError(t, os.WriteFile(file, []byte("diffPatches:\n- patch: '.data.value += \"P\"'\n"), 0o600))
			patches, err := resolveSavedDiffPatches(ctx, stored, disable, []string{file}, spec.Patches{
				Diff: []spec.Patch{{Patch: `.data.value += "L"`}},
			})
			require.NoError(t, err)

			for _, chartScope := range []string{"app", "app/charts/sub", "other"} {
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
				if disable || chartScope == "other" {
					expected = "PL"
				}

				assert.Equal(t, expected, result.Object["data"].(map[string]any)["value"])
			}
		})
	}
}

func TestSelectLastReleases(t *testing.T) {
	api := newProgressPhasesAPI(t)
	manifest := addReleaseConfigMap(t, api, "progress-resource", nil)
	ctx, history := newMultipartTestHistory(t, api)

	last, deployed, err := selectLastReleases(ctx, history)
	require.NoError(t, err)
	assert.Nil(t, last)
	assert.Nil(t, deployed)

	require.NoError(t, history.CreateRelease(ctx, release.NewReleaseFromAccessor(newMultipartTestRelease(t, 1, status.StatusDeployed, manifest))))

	last, deployed, err = selectLastReleases(ctx, history)
	require.NoError(t, err)
	require.NotNil(t, last)
	assert.Equal(t, 1, last.Version())
	assert.Same(t, last, deployed, "the same revision is one value, so its groups are read once")

	require.NoError(t, history.CreateRelease(ctx, release.NewReleaseFromAccessor(newMultipartTestRelease(t, 2, status.StatusFailed, manifest))))

	last, deployed, err = selectLastReleases(ctx, history)
	require.NoError(t, err)
	assert.Equal(t, 2, last.Version())
	assert.Equal(t, status.StatusFailed, last.Status())
	require.NotNil(t, deployed)
	assert.Equal(t, 1, deployed.Version())
}

func TestUninstallReportIncludesFinalCleanup(t *testing.T) {
	for _, expected := range []status.Status{status.StatusUninstalled, status.StatusFailed} {
		t.Run(string(expected), func(t *testing.T) {
			api := newProgressPhasesAPI(t)
			manifest := addReleaseConfigMap(t, api, "cm", nil)
			addProgressPhaseRevisionWithStatus(t, api, 1, manifest, status.StatusDeployed)

			if expected == status.StatusFailed {
				api.state.RWTransaction(func(s *progressPhasesAPIState) {
					s.forbiddenListSelector = "name=progress-release,owner=helm,werf.io/release-placeholder"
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

func decodeMultipartTestHead(t *testing.T, head corev1.ConfigMap) map[string]any {
	t.Helper()

	body, err := base64.StdEncoding.DecodeString(head.Data["release"])
	require.NoError(t, err)

	if bytes.HasPrefix(body, []byte{0x1f, 0x8b}) {
		reader, err := gzip.NewReader(bytes.NewReader(body))
		require.NoError(t, err)
		body, err = io.ReadAll(reader)
		require.NoError(t, err)
	}

	var rls map[string]any

	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	require.NoError(t, decoder.Decode(&rls))

	return rls
}

func encodeMultipartTestHead(t *testing.T, rls map[string]any) string {
	t.Helper()

	body, err := json.Marshal(rls)
	require.NoError(t, err)

	return base64.StdEncoding.EncodeToString(body)
}

func multipartTestObjects(api *progressPhasesAPI) map[string]corev1.ConfigMap {
	var objects map[string]corev1.ConfigMap
	api.state.RTransaction(func(s *progressPhasesAPIState) { objects = maps.Clone(s.configMaps) })

	return objects
}

func multipartTestParts(objects map[string]corev1.ConfigMap, version int) []string {
	var parts []string
	for key, cm := range objects {
		if cm.Labels["owner"] == "nelm" && cm.Labels["version"] == strconv.Itoa(version) {
			parts = append(parts, key)
		}
	}

	return parts
}

func newMultipartTestChart(t *testing.T, manifest string, large bool) string {
	t.Helper()

	chartPath := newProgressPhasesChart(t)
	require.NoError(t, os.MkdirAll(filepath.Join(chartPath, "templates"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(chartPath, "templates", "cm.yaml"), []byte(manifest), 0o600))

	if large {
		payload := make([]byte, 1600000)
		_, err := rand.NewChaCha8([32]byte{99}).Read(payload)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(chartPath, "payload.bin"), payload, 0o600))
	}

	return chartPath
}

func newMultipartTestHistory(t *testing.T, api *progressPhasesAPI) (context.Context, *release.History) {
	t.Helper()

	ctx := newStuckRevisionContext(t)
	kc, err := kube.NewKubeConfig(ctx, kube.KubeConfigOptions{KubeConnectionOptions: api.kubeOpts, KubeContextNamespace: "progress-ns"})
	require.NoError(t, err)
	factory, err := kube.NewClientFactory(ctx, kc)
	require.NoError(t, err)
	store, err := release.NewReleaseStorage(ctx, "progress-ns", "configmap", factory, release.ReleaseStorageOptions{})
	require.NoError(t, err)
	history, err := release.BuildHistory(ctx, "progress-release", store, release.BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)

	return ctx, history
}

func newMultipartTestRelease(t *testing.T, version int, revisionStatus status.Status, manifest string) helmrel.Accessor {
	t.Helper()

	archiveFile := make([]byte, 1600000)
	_, err := rand.NewChaCha8([32]byte([]byte(fmt.Sprintf("%032d", version)))).Read(archiveFile)
	require.NoError(t, err)
	accessor, err := helmrel.NewAccessor(&helmrelease.Release{
		Name:      "progress-release",
		Namespace: "progress-ns",
		Version:   version,
		Info:      &helmrelease.Info{Status: revisionStatus, Description: "Install complete"},
		Chart: &chartv2.Chart{
			Metadata: &chartv2.Metadata{APIVersion: chartv2.APIVersionV2, Name: "progress-chart", Version: "1.0.0"},
			Files:    []*chartcommon.File{{Name: "archive.bin", Data: archiveFile}},
		},
		Config:   map[string]any{"revision": version},
		Manifest: manifest,
	})
	require.NoError(t, err)

	return accessor
}

func recordMultipartTestRequests(api *progressPhasesAPI) func() []multipartTestRequest {
	var (
		mu       sync.Mutex
		requests []multipartTestRequest
	)

	api.onRequest = func(r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		requests = append(requests, multipartTestRequest{accept: r.Header.Get("Accept"), method: r.Method, path: r.URL.Path, query: r.URL.RawQuery})
	}

	return func() []multipartTestRequest {
		mu.Lock()
		defer mu.Unlock()

		return slices.Clone(requests)
	}
}
