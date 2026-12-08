package action

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/version"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/metadata"

	"github.com/werf/logboek"
	"github.com/werf/nelm/v2/pkg/common"
	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/kube"
	"github.com/werf/nelm/v2/pkg/legacy/progrep"
	"github.com/werf/nelm/v2/pkg/plan"
	"github.com/werf/nelm/v2/pkg/resource"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

var (
	_ kube.ClientFactorier = (*createNamespaceClientFactory)(nil)
	_ kube.KubeClienter    = (*createNamespaceKubeClient)(nil)
)

type createNamespaceClientFactory struct {
	kubeClient kube.KubeClienter
}

func (f *createNamespaceClientFactory) Discovery() discovery.CachedDiscoveryInterface {
	panic("not implemented")
}

func (f *createNamespaceClientFactory) Dynamic() dynamic.Interface {
	panic("not implemented")
}

func (f *createNamespaceClientFactory) KubeClient() kube.KubeClienter {
	return f.kubeClient
}

func (f *createNamespaceClientFactory) KubeConfig() *kube.KubeConfig {
	panic("not implemented")
}

func (f *createNamespaceClientFactory) Mapper() apimeta.ResettableRESTMapper {
	panic("not implemented")
}

func (f *createNamespaceClientFactory) Metadata() metadata.Interface {
	panic("not implemented")
}

func (f *createNamespaceClientFactory) Static() kubernetes.Interface {
	panic("not implemented")
}

type createNamespaceCall struct {
	dryRun bool
	kind   string
}

type createNamespaceKubeClient struct {
	calls       []createNamespaceCall
	cmApplyErr  error
	nsApplyErr  error
	nsCreateErr error
}

func (c *createNamespaceKubeClient) Apply(ctx context.Context, resSpec *spec.ResourceSpec, opts kube.KubeClientApplyOptions) (*unstructured.Unstructured, error) {
	kind := resSpec.GroupVersionKind.Kind
	c.calls = append(c.calls, createNamespaceCall{dryRun: opts.DryRun, kind: kind})

	switch kind {
	case "ConfigMap":
		return nil, c.cmApplyErr
	case "Namespace":
		return nil, c.nsApplyErr
	default:
		panic("unexpected apply kind: " + kind)
	}
}

func (c *createNamespaceKubeClient) Create(ctx context.Context, resSpec *spec.ResourceSpec, opts kube.KubeClientCreateOptions) (*unstructured.Unstructured, error) {
	c.calls = append(c.calls, createNamespaceCall{dryRun: false, kind: resSpec.GroupVersionKind.Kind})

	return nil, c.nsCreateErr
}

func (c *createNamespaceKubeClient) Delete(ctx context.Context, meta *spec.ResourceMeta, opts kube.KubeClientDeleteOptions) error {
	panic("not implemented")
}

func (c *createNamespaceKubeClient) GVKToGVR(ctx context.Context, gvk schema.GroupVersionKind) (schema.GroupVersionResource, bool, error) {
	panic("not implemented")
}

func (c *createNamespaceKubeClient) Get(ctx context.Context, meta *spec.ResourceMeta, opts kube.KubeClientGetOptions) (*unstructured.Unstructured, error) {
	panic("not implemented")
}

func (c *createNamespaceKubeClient) MergePatch(ctx context.Context, meta *spec.ResourceMeta, patch []byte, opts kube.KubeClientMergePatchOptions) (*unstructured.Unstructured, error) {
	panic("not implemented")
}

func (c *createNamespaceKubeClient) Namespaced(ctx context.Context, gvk schema.GroupVersionKind) (bool, error) {
	panic("not implemented")
}

func (c *createNamespaceKubeClient) ResetAndRetryOnUnknownGVR(ctx context.Context, fn func() error) error {
	panic("not implemented")
}

func (c *createNamespaceKubeClient) ResetDiscoveryCache(ctx context.Context) error {
	panic("not implemented")
}

func (c *createNamespaceKubeClient) ServerVersion(ctx context.Context) (*version.Info, error) {
	panic("not implemented")
}

func TestApplyReleaseInstallOptionsDefaults_AllowsProgressReportWithoutAutoRollback(t *testing.T) {
	opts := ReleaseInstallOptions{
		LegacyProgressReportCh: make(chan progrep.ProgressReport, 1),
		TempDirPath:            t.TempDir(),
	}

	_, err := applyReleaseInstallOptionsDefaults(opts, t.TempDir(), t.TempDir())
	require.NoError(t, err)
}

func TestApplyReleaseInstallOptionsDefaults_RejectsAutoRollbackWithProgressReport(t *testing.T) {
	opts := ReleaseInstallOptions{
		AutoRollback:           true,
		LegacyProgressReportCh: make(chan progrep.ProgressReport, 1),
		TempDirPath:            t.TempDir(),
	}

	_, err := applyReleaseInstallOptionsDefaults(opts, t.TempDir(), t.TempDir())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "auto rollback")
}

func TestCreateReleaseNamespaceBothProbesForbiddenAggregates(t *testing.T) {
	cmErr := newForbiddenErr("configmaps", "werf-synchronization")
	nsErr := newForbiddenErr("namespaces", "my-namespace")
	kubeClient := &createNamespaceKubeClient{cmApplyErr: cmErr, nsApplyErr: nsErr}
	clientFactory := &createNamespaceClientFactory{kubeClient: kubeClient}

	err := createReleaseNamespace(context.Background(), clientFactory, "my-namespace")
	require.Error(t, err)
	require.ErrorIs(t, err, cmErr)
	require.ErrorIs(t, err, nsErr)
	assert.Contains(t, err.Error(), "can't apply ConfigMap for locking, and can't apply release namespace")

	require.Len(t, kubeClient.calls, 2)
	assert.Equal(t, createNamespaceCall{dryRun: true, kind: "ConfigMap"}, kubeClient.calls[0])
	assert.Equal(t, createNamespaceCall{dryRun: true, kind: "Namespace"}, kubeClient.calls[1])
}

func TestCreateReleaseNamespaceConfigMapForbiddenNamespaceNotFoundAggregates(t *testing.T) {
	cmErr := newForbiddenErr("configmaps", "werf-synchronization")
	nsErr := newNotFoundErr("namespaces", "my-namespace")
	kubeClient := &createNamespaceKubeClient{cmApplyErr: cmErr, nsApplyErr: nsErr}
	clientFactory := &createNamespaceClientFactory{kubeClient: kubeClient}

	err := createReleaseNamespace(context.Background(), clientFactory, "my-namespace")
	require.Error(t, err)
	require.ErrorIs(t, err, cmErr)
	require.ErrorIs(t, err, nsErr)

	require.Len(t, kubeClient.calls, 2)
}

func TestCreateReleaseNamespaceConfigMapForbiddenThenNamespaceCreated(t *testing.T) {
	kubeClient := &createNamespaceKubeClient{
		cmApplyErr: newForbiddenErr("configmaps", "werf-synchronization"),
	}
	clientFactory := &createNamespaceClientFactory{kubeClient: kubeClient}

	err := createReleaseNamespace(context.Background(), clientFactory, "my-namespace")
	require.NoError(t, err)

	require.Len(t, kubeClient.calls, 3)
	assert.Equal(t, createNamespaceCall{dryRun: true, kind: "ConfigMap"}, kubeClient.calls[0])
	assert.Equal(t, createNamespaceCall{dryRun: true, kind: "Namespace"}, kubeClient.calls[1])
	assert.Equal(t, createNamespaceCall{dryRun: false, kind: "Namespace"}, kubeClient.calls[2])
}

func TestCreateReleaseNamespaceConfigMapNotFoundThenNamespaceCreated(t *testing.T) {
	kubeClient := &createNamespaceKubeClient{
		cmApplyErr: newNotFoundErr("configmaps", "werf-synchronization"),
	}
	clientFactory := &createNamespaceClientFactory{kubeClient: kubeClient}

	err := createReleaseNamespace(context.Background(), clientFactory, "my-namespace")
	require.NoError(t, err)

	require.Len(t, kubeClient.calls, 3)
	assert.Equal(t, createNamespaceCall{dryRun: true, kind: "ConfigMap"}, kubeClient.calls[0])
	assert.Equal(t, createNamespaceCall{dryRun: true, kind: "Namespace"}, kubeClient.calls[1])
	assert.Equal(t, createNamespaceCall{dryRun: false, kind: "Namespace"}, kubeClient.calls[2])
}

func TestCreateReleaseNamespaceConfigMapOtherErrorPropagates(t *testing.T) {
	cmErr := errors.New("connection refused")
	kubeClient := &createNamespaceKubeClient{cmApplyErr: cmErr}
	clientFactory := &createNamespaceClientFactory{kubeClient: kubeClient}

	err := createReleaseNamespace(context.Background(), clientFactory, "my-namespace")
	require.Error(t, err)
	require.ErrorIs(t, err, cmErr)

	require.Len(t, kubeClient.calls, 1)
	assert.Equal(t, "ConfigMap", kubeClient.calls[0].kind)
}

func TestCreateReleaseNamespaceConfigMapProbeSucceeds(t *testing.T) {
	kubeClient := &createNamespaceKubeClient{}
	clientFactory := &createNamespaceClientFactory{kubeClient: kubeClient}

	err := createReleaseNamespace(context.Background(), clientFactory, "my-namespace")
	require.NoError(t, err)

	require.Len(t, kubeClient.calls, 1)
	assert.Equal(t, "ConfigMap", kubeClient.calls[0].kind)
	assert.True(t, kubeClient.calls[0].dryRun)
}

func TestCreateReleaseNamespaceNamespaceProbeOtherErrorPropagates(t *testing.T) {
	nsErr := errors.New("connection refused")
	kubeClient := &createNamespaceKubeClient{
		cmApplyErr: newForbiddenErr("configmaps", "werf-synchronization"),
		nsApplyErr: nsErr,
	}
	clientFactory := &createNamespaceClientFactory{kubeClient: kubeClient}

	err := createReleaseNamespace(context.Background(), clientFactory, "my-namespace")
	require.Error(t, err)
	require.ErrorIs(t, err, nsErr)
	assert.Contains(t, err.Error(), "dry-run apply release namespace")

	require.Len(t, kubeClient.calls, 2)
}

func TestCreateReleaseNamespaceRealCreateFailurePropagates(t *testing.T) {
	createErr := errors.New("quota exceeded")
	kubeClient := &createNamespaceKubeClient{
		cmApplyErr:  newForbiddenErr("configmaps", "werf-synchronization"),
		nsCreateErr: createErr,
	}
	clientFactory := &createNamespaceClientFactory{kubeClient: kubeClient}

	err := createReleaseNamespace(context.Background(), clientFactory, "my-namespace")
	require.Error(t, err)
	require.ErrorIs(t, err, createErr)
	assert.Contains(t, err.Error(), "create release namespace")

	require.Len(t, kubeClient.calls, 3)
	assert.Equal(t, createNamespaceCall{dryRun: false, kind: "Namespace"}, kubeClient.calls[2])
}

func TestNewReleaseInstallResultDeduplicatesMultiStageResources(t *testing.T) {
	hookInfo := newTestInstallableResourceInfo("batch/v1", "Job", "myhook", "mynamespace", "mynamespace", "mychart/templates/hook.yaml", common.StoreAsHook, map[string]string{
		"helm.sh/hook": "pre-install,post-install",
	})
	hookInfo.Stage = common.StagePreInstall

	postHookInfo := *hookInfo
	postHookInfo.Stage = common.StagePostInstall

	cmInfo := newTestInstallableResourceInfo("v1", "ConfigMap", "mycm", "mynamespace", "mynamespace", "mychart/templates/configmap.yaml", common.StoreAsRegular, nil)
	cmInfo.Stage = common.StageInstall

	instResInfos := []*plan.InstallableResourceInfo{hookInfo, &postHookInfo, cmInfo}

	result := newReleaseInstallResult("myrelease", "mynamespace", 1, helmreleasestatus.StatusDeployed, instResInfos)

	require.Len(t, result.Resources, 2)
	assert.Same(t, cmInfo.LocalResource.ResourceSpec, result.Resources[0])
	assert.Equal(t, "mycm", result.Resources[0].Name)
	assert.Equal(t, "myhook", result.Resources[1].Name)
}

func TestNewReleaseInstallResultKeepsResourceSpecData(t *testing.T) {
	releaseAnnotations := map[string]string{
		"meta.helm.sh/release-name":      "myrelease",
		"meta.helm.sh/release-namespace": "mynamespace",
	}

	instResInfos := []*plan.InstallableResourceInfo{
		newTestInstallableResourceInfo("v1", "ConfigMap", "mycm", "mynamespace", "mynamespace", "mychart/templates/configmap.yaml", common.StoreAsRegular, releaseAnnotations),
		newTestInstallableResourceInfo("v1", "ConfigMap", "othercm", "othernamespace", "mynamespace", "mychart/templates/other.yaml", common.StoreAsRegular, nil),
	}

	result := newReleaseInstallResult("myrelease", "mynamespace", 1, helmreleasestatus.StatusDeployed, instResInfos)

	require.Len(t, result.Resources, 2)

	assert.Same(t, instResInfos[0].LocalResource.ResourceSpec, result.Resources[0])
	assert.Equal(t, "mychart/templates/configmap.yaml", result.Resources[0].FilePath)
	assert.Equal(t, releaseAnnotations, result.Resources[0].Annotations)
	assert.Equal(t, "myrelease", result.Resources[0].Unstruct.GetAnnotations()["meta.helm.sh/release-name"])

	assert.Empty(t, result.Resources[0].Namespace)
	assert.Equal(t, "othernamespace", result.Resources[1].Namespace)
}

func TestNewReleaseInstallResultSortsResources(t *testing.T) {
	instResInfos := []*plan.InstallableResourceInfo{
		newTestInstallableResourceInfo("v1", "Service", "mysvc", "mynamespace", "mynamespace", "mychart/templates/service.yaml", common.StoreAsRegular, nil),
		newTestInstallableResourceInfo("v1", "ConfigMap", "mycm", "mynamespace", "mynamespace", "mychart/templates/configmap.yaml", common.StoreAsRegular, nil),
		newTestInstallableResourceInfo("batch/v1", "Job", "myhook", "mynamespace", "mynamespace", "mychart/templates/hook.yaml", common.StoreAsHook, nil),
		newTestInstallableResourceInfo("apiextensions.k8s.io/v1", "CustomResourceDefinition", "mycrd", "", "mynamespace", "mychart/crds/mycrd.yaml", common.StoreAsNone, nil),
	}

	result := newReleaseInstallResult("myrelease", "mynamespace", 1, helmreleasestatus.StatusDeployed, instResInfos)

	require.Len(t, result.Resources, 4)

	assert.Equal(t, common.StoreAsNone, result.Resources[0].StoreAs)
	assert.Equal(t, "mycrd", result.Resources[0].Name)

	assert.Equal(t, common.StoreAsRegular, result.Resources[1].StoreAs)
	assert.Equal(t, "mycm", result.Resources[1].Name)

	assert.Equal(t, common.StoreAsHook, result.Resources[2].StoreAs)
	assert.Equal(t, "myhook", result.Resources[2].Name)

	assert.Equal(t, common.StoreAsRegular, result.Resources[3].StoreAs)
	assert.Equal(t, "mysvc", result.Resources[3].Name)
}

func TestNewReleaseInstallResultWithoutResources(t *testing.T) {
	result := newReleaseInstallResult("myrelease", "mynamespace", 7, helmreleasestatus.Status("skipped"), nil)

	require.NotNil(t, result)
	assert.Equal(t, "v1", result.APIVersion)
	assert.Empty(t, result.Resources)

	require.NotNil(t, result.Release)
	assert.Equal(t, "myrelease", result.Release.Name)
	assert.Equal(t, "mynamespace", result.Release.Namespace)
	assert.Equal(t, 7, result.Release.Revision)
	assert.Equal(t, helmreleasestatus.Status("skipped"), result.Release.Status)
}

func TestReleaseInstall_ClosesProgressReportChannelOnEarlyError(t *testing.T) {
	reportCh := make(chan progrep.ProgressReport, 1)

	_, err := ReleaseInstall(context.Background(), "rel", "ns", ReleaseInstallOptions{
		AutoRollback:           true,
		LegacyProgressReportCh: reportCh,
		TempDirPath:            t.TempDir(),
	})
	require.Error(t, err)

	select {
	case _, ok := <-reportCh:
		assert.False(t, ok, "the channel must be closed, not carry a report")
	default:
		t.Fatal("the channel must be closed when ReleaseInstall returns")
	}
}

func TestReleaseInstall_OrdinaryUpgradeReadsPreviousBodyOnce(t *testing.T) {
	api := newProgressPhasesAPI(t)
	manifest := addProgressPhasesConfigMap(t, api)
	addProgressPhaseRevision(t, api, 1, "")
	chartPath := newProgressPhasesChart(t)
	require.NoError(t, os.MkdirAll(filepath.Join(chartPath, "templates"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(chartPath, "templates", "cm.yaml"), []byte(manifest), 0o600))

	ctx, cancel := context.WithTimeout(logboek.NewContext(t.Context(), logboek.NewLogger(io.Discard, io.Discard)), 10*time.Second)
	defer cancel()

	result, err := ReleaseInstall(ctx, "progress-release", "progress-ns", ReleaseInstallOptions{
		Chart: chartPath, KubeConnectionOptions: api.kubeOpts,
		LegacyNoReleaseLock: true, NoCreateNamespace: true, NoShowNotes: true, TempDirPath: t.TempDir(),
		TrackingOptions: common.TrackingOptions{NoProgressTablePrint: true, NoFinalTracking: true},
		ReleaseInstallRuntimeOptions: common.ReleaseInstallRuntimeOptions{
			ReleaseStorageDriver: "configmap", ResourceValidationOptions: common.ResourceValidationOptions{NoResourceValidation: true},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, result.Release)
	assert.Equal(t, 2, result.Release.Revision)
	assert.Equal(t, helmreleasestatus.StatusDeployed, result.Release.Status)
	api.state.RTransaction(func(s *progressPhasesAPIState) {
		reads := lo.Filter(s.requests, func(req string, _ int) bool {
			return strings.HasPrefix(req, "GET /api/v1/namespaces/progress-ns/configmaps/sh.helm.release.v1.progress-release.")
		})
		assert.Equal(t, []string{"GET /api/v1/namespaces/progress-ns/configmaps/sh.helm.release.v1.progress-release.v1"}, reads)
	})
}

func TestReleaseInstall_PlanArtifactKeepsInstallHistoryLimit(t *testing.T) {
	api := newProgressPhasesAPI(t)

	manifest := addProgressPhasesConfigMap(t, api)
	for revision := 1; revision <= 4; revision++ {
		addProgressPhaseRevision(t, api, revision, "")
	}

	chartPath := newProgressPhasesChart(t)
	require.NoError(t, os.MkdirAll(filepath.Join(chartPath, "templates"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(chartPath, "templates", "cm.yaml"), []byte(manifest), 0o600))

	ctx, cancel := context.WithTimeout(logboek.NewContext(context.Background(), logboek.NewLogger(io.Discard, io.Discard)), 10*time.Second)
	defer cancel()

	artifactPath := filepath.Join(t.TempDir(), "plan.gz")
	_, err := ReleasePlanInstall(ctx, "progress-release", "progress-ns", ReleasePlanInstallOptions{
		PlanArtifactPath: artifactPath, KubeConnectionOptions: api.kubeOpts, Chart: chartPath,
		ReleaseInstallRuntimeOptions: common.ReleaseInstallRuntimeOptions{
			ReleaseStorageDriver: "configmap", ResourceValidationOptions: common.ResourceValidationOptions{NoResourceValidation: true},
		}, TempDirPath: t.TempDir(),
	})
	require.NoError(t, err)

	planArtifact, err := ReadPlanArtifact(ctx, artifactPath, "", t.TempDir())
	require.NoError(t, err)

	const previousKey = "sh.helm.release.v1.progress-release.v4"
	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		object := s.configMaps[previousKey]
		raw, err := base64.StdEncoding.DecodeString(object.Data["release"])
		require.NoError(t, err)

		var content map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(raw, &content))
		content["config"] = json.RawMessage(`{"current":9007199254740993}`)
		raw, err = json.Marshal(content)
		require.NoError(t, err)

		object.Data["release"] = base64.StdEncoding.EncodeToString(raw)
		s.configMaps[previousKey] = object
	})

	bodyReads := make(chan string, 16)
	api.onRequest = func(req *http.Request) {
		if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/sh.helm.release.v1.progress-release.") && !strings.Contains(req.Header.Get("Accept"), "PartialObjectMetadata") {
			bodyReads <- filepath.Base(req.URL.Path)
		}
	}
	_, err = ReleaseInstall(ctx, "progress-release", "progress-ns", ReleaseInstallOptions{
		KubeConnectionOptions: api.kubeOpts,
		TrackingOptions:       common.TrackingOptions{NoProgressTablePrint: true},
		NoCreateNamespace:     true, LegacyNoReleaseLock: true, NoShowNotes: true,
		LegacyPlanArtifact: planArtifact, PlanArtifactLifetime: time.Hour,
		ReleaseHistoryLimit: 3,
		TempDirPath:         t.TempDir(),
	})
	require.NoError(t, err)

	var reads []string
	for len(bodyReads) > 0 {
		reads = append(reads, <-bodyReads)
	}

	assert.ElementsMatch(t, []string{"sh.helm.release.v1.progress-release.v1", "sh.helm.release.v1.progress-release.v2", "sh.helm.release.v1.progress-release.v3", "sh.helm.release.v1.progress-release.v4"}, reads, "validate each pruned head before deletion, without re-reading the retained revisions")
	t.Logf("ordinary body GETs for saved DAG: %v", reads)
	api.state.RTransaction(func(s *progressPhasesAPIState) {
		raw, err := base64.StdEncoding.DecodeString(s.configMaps[previousKey].Data["release"])
		require.NoError(t, err)
		reader, err := gzip.NewReader(bytes.NewReader(raw))

		require.NoError(t, err)
		defer func() { require.NoError(t, reader.Close()) }()

		var content map[string]json.RawMessage
		require.NoError(t, json.NewDecoder(reader).Decode(&content))
		assert.Equal(t, `{"current":9007199254740993}`, string(content["config"]))

		deletedRevisions := lo.Filter(s.requests, func(req string, _ int) bool {
			return strings.HasPrefix(req, "DELETE /api/v1/namespaces/progress-ns/configmaps/sh.helm.release.v1.")
		})
		assert.ElementsMatch(t, []string{
			"DELETE /api/v1/namespaces/progress-ns/configmaps/sh.helm.release.v1.progress-release.v1",
			"DELETE /api/v1/namespaces/progress-ns/configmaps/sh.helm.release.v1.progress-release.v2",
		}, deletedRevisions)
	})
}

func TestReleaseUninstall_ClosesProgressReportChannelOnEarlyError(t *testing.T) {
	reportCh := make(chan progrep.ProgressReport, 1)

	opts := ReleaseUninstallOptions{
		LegacyProgressReportCh: reportCh,
		TempDirPath:            t.TempDir(),
	}
	opts.ReleaseStorageDriver = common.ReleaseStorageDriverMemory

	err := ReleaseUninstall(context.Background(), "rel", "ns", opts)
	require.Error(t, err)

	select {
	case _, ok := <-reportCh:
		assert.False(t, ok, "the channel must be closed, not carry a report")
	default:
		t.Fatal("the channel must be closed when ReleaseUninstall returns")
	}
}

func newForbiddenErr(resource, name string) *apierrors.StatusError {
	return apierrors.NewForbidden(schema.GroupResource{Resource: resource}, name, errors.New("forbidden"))
}

func newNotFoundErr(resource, name string) *apierrors.StatusError {
	return apierrors.NewNotFound(schema.GroupResource{Resource: resource}, name)
}

func newTestInstallableResourceInfo(apiVersion, kind, name, namespace, releaseNamespace, filePath string, storeAs common.StoreAs, annotations map[string]string) *plan.InstallableResourceInfo {
	unstruct := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": apiVersion,
			"kind":       kind,
			"metadata": map[string]interface{}{
				"name":      name,
				"namespace": namespace,
			},
		},
	}

	if len(annotations) > 0 {
		unstruct.SetAnnotations(annotations)
	}

	resSpec := spec.NewResourceSpec(unstruct, releaseNamespace, spec.ResourceSpecOptions{
		FilePath: filePath,
		StoreAs:  storeAs,
	})

	return &plan.InstallableResourceInfo{
		ResourceMeta:  resSpec.ResourceMeta,
		LocalResource: &resource.InstallableResource{ResourceSpec: resSpec},
	}
}
