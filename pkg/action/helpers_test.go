package action

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/distribution/distribution/v3/configuration"
	distributionregistry "github.com/distribution/distribution/v3/registry"
	_ "github.com/distribution/distribution/v3/registry/storage/driver/inmemory"
	"github.com/gookit/color"
	"github.com/opencontainers/go-digest"
	specs "github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/version"
	"k8s.io/client-go/kubernetes/scheme"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/registry/remote"

	"github.com/werf/common-go/pkg/secrets_manager"
	kdutil "github.com/werf/kubedog/pkg/dyntracker/util"
	"github.com/werf/logboek"
	"github.com/werf/nelm/v2/pkg/common"
	helmaction "github.com/werf/nelm/v2/pkg/helm/pkg/action"
	"github.com/werf/nelm/v2/pkg/helm/pkg/provenance"
	"github.com/werf/nelm/v2/pkg/helm/pkg/registry"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmreleasev1 "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/kube"
	"github.com/werf/nelm/v2/pkg/legacy/progrep"
	"github.com/werf/nelm/v2/pkg/log"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource/spec"
	"github.com/werf/nelm/v2/pkg/werfdata"
)

const (
	// Applied after kept-resource.
	canceledResourceManifest = `apiVersion: v1
kind: ConfigMap
metadata:
  name: canceled-resource
  namespace: progress-ns
  annotations:
    werf.io/weight: "10"
`
	secretValuesTypesSecretKey  = "0123456789abcdef0123456789abcdef"
	testDriftedResourceTemplate = `apiVersion: v1
kind: ConfigMap
metadata:
  name: drifted-resource
  annotations:
    werf.io/track-termination-mode: NonBlocking
data:
  chart: value
  file: value
  option: value
`
)

var (
	_ io.Writer      = (*blockingLogWriter)(nil)
	_ revisionLoader = (*fakeRevisionLoader)(nil)
)

type latestReleaseListLoads struct {
	errs      []error
	revisions []release.Metadata
}

type latestReleaseListStorager struct {
	release.ReleaseStorager

	err              error
	historyLimit     int
	historyName      string
	historySummaries []release.MetadataWithSummary
	latestSummaries  []release.MetadataWithSummary
	loadGate         chan struct{}
	loadStarted      chan struct{}
	loads            *kdutil.Concurrent[*latestReleaseListLoads]
	revisions        []release.Metadata
	selector         string
	skipAnnotations  bool
	summaries        map[string]*release.ReleaseSummary
}

func (s *latestReleaseListStorager) LatestRevisions(ctx context.Context, opts release.LatestRevisionsOptions) ([]release.Metadata, error) {
	s.selector = opts.LabelSelector

	s.skipAnnotations = opts.SkipAnnotations
	if s.err != nil {
		return nil, s.err
	}

	revisions := slices.Clone(s.revisions)
	if opts.SkipAnnotations {
		for i := range revisions {
			revisions[i].Annotations = nil
		}
	}

	return revisions, nil
}

func (s *latestReleaseListStorager) ListLatestSummaries(ctx context.Context, opts release.ListLatestSummariesOptions) ([]release.MetadataWithSummary, error) {
	s.selector = opts.LabelSelector
	if s.err != nil {
		return nil, s.err
	}

	return s.latestSummaries, nil
}

func (s *latestReleaseListStorager) ListRevisionSummaries(ctx context.Context, name string, opts release.ListRevisionSummariesOptions) ([]release.MetadataWithSummary, error) {
	s.historyName, s.historyLimit = name, opts.Limit
	if s.err != nil {
		return nil, s.err
	}

	return s.historySummaries, nil
}

func (s *latestReleaseListStorager) LoadRevisionSummary(ctx context.Context, revision release.Metadata) (*release.ReleaseSummary, error) {
	if s.loadGate != nil {
		s.loadStarted <- struct{}{}

		select {
		case <-s.loadGate:
		case <-ctx.Done():
			return nil, fmt.Errorf("wait for load gate: %w", ctx.Err())
		}
	}

	var err error

	s.loads.RWTransaction(func(loads *latestReleaseListLoads) {
		loads.revisions = append(loads.revisions, revision)
		if len(loads.errs) > 0 {
			err = loads.errs[0]
			loads.errs = loads.errs[1:]
		}
	})

	if err != nil {
		return nil, err
	}

	return s.summaries[revision.Namespace+"/"+revision.Name], nil
}

func (s *latestReleaseListStorager) loadedRevisions() []release.Metadata {
	if s.loads == nil {
		return nil
	}

	var revisions []release.Metadata

	s.loads.RTransaction(func(loads *latestReleaseListLoads) {
		revisions = append(revisions, loads.revisions...)
	})

	return revisions
}

type progressPhasesAPIState struct {
	allowApply bool
	// appliedConfigMaps are the ConfigMaps applied by server-side apply, in order, if allowApply.
	appliedConfigMaps     []corev1.ConfigMap
	configMaps            map[string]corev1.ConfigMap
	deleteNamespaceStatus int
	// deletePropagations are the propagation policies of the deleted resource ConfigMaps.
	deletePropagations map[string]metav1.DeletionPropagation
	// failConfigMapCreates are the names of the ConfigMaps whose creation is forbidden.
	failConfigMapCreates map[string]bool
	// failConfigMaps are the names of the ConfigMaps whose next update or apply is forbidden.
	failConfigMaps map[string]bool
	// failedApplyPersists makes a forbidden apply of failConfigMaps still store the ConfigMap, as
	// when the response to a persisted write is lost.
	failedApplyPersists   bool
	forbiddenListSelector string
	// mergePatchErrs are the errors that merge patches of the ConfigMaps fail with.
	mergePatchErrs map[string]metav1.Status
	// mergePatches are the bodies of the merge patches of the ConfigMaps, in order.
	mergePatches         []string
	namespaceDeleted     bool
	requests             []string
	retainNamespace      bool
	trackNamespaceStatus int
	// updateMissingConfigMapNotFound makes PUT of a missing ConfigMap fail as in a real cluster
	// instead of creating it.
	updateMissingConfigMapNotFound bool
}

type progressPhasesAPI struct {
	kubeOpts  common.KubeConnectionOptions
	onRequest func(*http.Request)
	state     *kdutil.Concurrent[*progressPhasesAPIState]
}

func newProgressPhasesAPI(t *testing.T) *progressPhasesAPI {
	t.Helper()

	api := &progressPhasesAPI{state: kdutil.NewConcurrent(&progressPhasesAPIState{
		configMaps:         make(map[string]corev1.ConfigMap),
		deletePropagations: make(map[string]metav1.DeletionPropagation),
	})}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if api.onRequest != nil {
			api.onRequest(r)
		}

		w.Header().Set("Content-Type", "application/json")

		// Nothing happens while a resource is watched, so a watch only stays open. Watches that also
		// send the initial objects are not supported: the client lists the objects instead.
		if r.URL.Query().Get("watch") == "true" {
			api.state.RWTransaction(func(s *progressPhasesAPIState) { s.requests = append(s.requests, r.Method+" "+r.URL.Path) })

			if resource, found := strings.CutPrefix(r.URL.Path, "/api/v1/namespaces/progress-ns/"); !found || (resource != "configmaps" && resource != "events") {
				t.Errorf("unexpected Kubernetes watch: %s", r.URL)
				w.WriteHeader(http.StatusNotFound)

				return
			}

			if r.URL.Query().Get("sendInitialEvents") == "true" {
				w.WriteHeader(http.StatusUnprocessableEntity)

				return
			}

			w.WriteHeader(http.StatusOK)

			if err := http.NewResponseController(w).Flush(); err != nil {
				return
			}

			<-r.Context().Done()

			return
		}

		api.state.RWTransaction(func(s *progressPhasesAPIState) {
			s.requests = append(s.requests, r.Method+" "+r.URL.Path)

			var response any

			status := http.StatusOK
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/version":
				response = version.Info{Major: "1", Minor: "33", GitVersion: "v1.33.0"}
			case r.Method == http.MethodGet && r.URL.Path == "/api":
				response = metav1.APIVersions{TypeMeta: metav1.TypeMeta{Kind: "APIVersions", APIVersion: "v1"}, Versions: []string{"v1"}}
			case r.Method == http.MethodGet && r.URL.Path == "/apis":
				response = metav1.APIGroupList{TypeMeta: metav1.TypeMeta{Kind: "APIGroupList", APIVersion: "v1"}, Groups: []metav1.APIGroup{}}
			case r.Method == http.MethodGet && r.URL.Path == "/api/v1/namespaces/progress-ns/events":
				response = corev1.EventList{TypeMeta: metav1.TypeMeta{Kind: "EventList", APIVersion: "v1"}, Items: []corev1.Event{}}
			case r.Method == http.MethodGet && r.URL.Path == "/api/v1":
				response = metav1.APIResourceList{
					TypeMeta: metav1.TypeMeta{Kind: "APIResourceList", APIVersion: "v1"}, GroupVersion: "v1",
					APIResources: []metav1.APIResource{
						{Name: "namespaces", SingularName: "namespace", Kind: "Namespace", Verbs: metav1.Verbs{"get", "list", "delete"}},
						{Name: "configmaps", SingularName: "configmap", Kind: "ConfigMap", Namespaced: true, Verbs: metav1.Verbs{"get", "list", "create", "update", "delete"}},
					},
				}
			case r.URL.Path == "/api/v1/namespaces/progress-ns":
				switch r.Method {
				case http.MethodGet:
					if s.namespaceDeleted && s.trackNamespaceStatus != 0 {
						status = s.trackNamespaceStatus
					} else if s.namespaceDeleted && !s.retainNamespace {
						status = http.StatusNotFound
					} else {
						response = corev1.Namespace{TypeMeta: metav1.TypeMeta{Kind: "Namespace", APIVersion: "v1"}, ObjectMeta: metav1.ObjectMeta{Name: "progress-ns"}}
					}
				case http.MethodDelete:
					if s.deleteNamespaceStatus != 0 {
						status = s.deleteNamespaceStatus
					} else {
						s.namespaceDeleted = true
						response = metav1.Status{TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}, Status: metav1.StatusSuccess}
					}
				default:
					t.Errorf("unexpected namespace request: %s", r.Method)

					status = http.StatusNotFound
				}
			case r.Method == http.MethodGet && r.URL.Path == "/api/v1/configmaps", strings.HasPrefix(r.URL.Path, "/api/v1/namespaces/progress-ns/configmaps"):
				key := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/api/v1/configmaps"), "/api/v1/namespaces/progress-ns/configmaps")

				key = strings.TrimPrefix(key, "/")
				switch r.Method {
				case http.MethodGet:
					if key == "" {
						if s.forbiddenListSelector != "" && r.URL.Query().Get("labelSelector") == s.forbiddenListSelector {
							status = http.StatusForbidden

							break
						}

						selector, err := labels.Parse(r.URL.Query().Get("labelSelector"))
						if err != nil {
							t.Errorf("parse label selector: %s", err)

							status = http.StatusBadRequest

							break
						}

						if strings.Contains(r.Header.Get("Accept"), "as=PartialObjectMetadataList") {
							list := metav1.PartialObjectMetadataList{TypeMeta: metav1.TypeMeta{Kind: "PartialObjectMetadataList", APIVersion: "meta.k8s.io/v1"}, Items: []metav1.PartialObjectMetadata{}}
							for _, cm := range s.configMaps {
								if selector.Matches(labels.Set(cm.Labels)) {
									list.Items = append(list.Items, metav1.PartialObjectMetadata{ObjectMeta: cm.ObjectMeta})
								}
							}

							response = list
						} else {
							list := corev1.ConfigMapList{TypeMeta: metav1.TypeMeta{Kind: "ConfigMapList", APIVersion: "v1"}, Items: []corev1.ConfigMap{}}
							for _, cm := range s.configMaps {
								if selector.Matches(labels.Set(cm.Labels)) {
									list.Items = append(list.Items, cm)
								}
							}

							response = list
						}
					} else if cm, found := s.configMaps[key]; found {
						response = cm
					} else {
						status = http.StatusNotFound
					}
				case http.MethodPost, http.MethodPut:
					var cm corev1.ConfigMap

					body, err := io.ReadAll(r.Body)
					if err != nil {
						t.Errorf("read ConfigMap body: %s", err)

						status = http.StatusBadRequest

						break
					}

					if _, _, err := scheme.Codecs.UniversalDeserializer().Decode(body, nil, &cm); err != nil {
						t.Errorf("decode ConfigMap body: %s", err)

						status = http.StatusBadRequest

						break
					}

					if _, found := s.configMaps[cm.Name]; s.updateMissingConfigMapNotFound && r.Method == http.MethodPut && !found {
						status = http.StatusNotFound

						break
					}

					cm.Kind, cm.APIVersion = "ConfigMap", "v1"
					cm.Namespace, cm.ResourceVersion, cm.UID = "progress-ns", fmt.Sprint(len(s.requests)), types.UID("uid-"+cm.Name)

					if r.Method == http.MethodPost && s.failConfigMapCreates[cm.Name] {
						status = http.StatusForbidden

						break
					}

					if r.Method == http.MethodPut && s.failConfigMaps[cm.Name] {
						delete(s.failConfigMaps, cm.Name)

						status = http.StatusForbidden

						break
					}

					s.configMaps[cm.Name] = cm
					response = cm
				case http.MethodPatch:
					if r.Header.Get("Content-Type") == string(types.MergePatchType) {
						status, response = mergePatchManagedFields(t, s, key, r.Body)

						break
					}

					dryRun := r.URL.Query().Get("dryRun") == "All"
					if !s.allowApply {
						assert.True(t, dryRun, "unexpected apply of ConfigMap %q", key)
					}

					var cm corev1.ConfigMap
					if err := json.NewDecoder(r.Body).Decode(&cm); err != nil {
						t.Errorf("decode applied ConfigMap: %s", err)

						status = http.StatusBadRequest

						break
					}

					cm.Namespace, cm.UID = "progress-ns", types.UID("uid-"+key)

					// Tests that don't care about managed fields add resources without them.
					if live, found := s.configMaps[key]; !found || len(live.ManagedFields) > 0 {
						cm.ManagedFields = appliedTestManagedFields(t, live.ManagedFields, r.URL.Query().Get("fieldManager"), cm.Data)
					}

					if !dryRun {
						cm.Kind, cm.APIVersion, cm.ResourceVersion = "ConfigMap", "v1", "1"

						if s.failConfigMaps[key] {
							delete(s.failConfigMaps, key)

							if s.failedApplyPersists {
								s.configMaps[key] = cm
							}

							status = http.StatusForbidden

							break
						}

						s.configMaps[key] = cm
						s.appliedConfigMaps = append(s.appliedConfigMaps, cm)
					}

					response = cm
				case http.MethodDelete:
					// The release storage sends protobuf.
					if r.Header.Get("Content-Type") == "application/json" {
						var opts metav1.DeleteOptions
						if err := json.NewDecoder(r.Body).Decode(&opts); err != nil {
							t.Errorf("decode options of ConfigMap deletion: %s", err)
						}

						s.deletePropagations[key] = lo.FromPtr(opts.PropagationPolicy)
					}

					delete(s.configMaps, key)

					response = metav1.Status{TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}, Status: metav1.StatusSuccess}
				default:
					t.Errorf("unexpected configmap request: %s %s", r.Method, r.URL)

					status = http.StatusNotFound
				}
			default:
				t.Errorf("unexpected Kubernetes request: %s %s", r.Method, r.URL)

				status = http.StatusNotFound
			}

			if status != http.StatusOK && response == nil {
				reason := metav1.StatusReasonForbidden
				if status == http.StatusNotFound {
					reason = metav1.StatusReasonNotFound
				}

				response = metav1.Status{TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}, Status: metav1.StatusFailure, Reason: reason, Message: http.StatusText(status)}
			}

			w.WriteHeader(status)

			if err := json.NewEncoder(w).Encode(response); err != nil {
				t.Errorf("encode Kubernetes response: %s", err)
			}
		})
	}))
	t.Cleanup(server.Close)
	t.Setenv(kube.KubectlCacheDirEnv, t.TempDir())
	configPath := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(configPath, []byte(fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: test
  cluster:
    server: %s
contexts:
- name: test
  context:
    cluster: test
    user: test
current-context: test
users:
- name: test
  user: {}
`, server.URL)), 0o600))
	api.kubeOpts = common.KubeConnectionOptions{KubeConfigPaths: []string{configPath}, KubeRequestTimeout: 5 * time.Second}

	return api
}

// capturingLogger records the messages of every level and the titles of the blocks.
type capturingLogger struct {
	log.Logger

	lines []string
	mu    sync.Mutex
}

func newCapturingLogger() *capturingLogger {
	return &capturingLogger{Logger: log.NewLogboekLogger()}
}

func (l *capturingLogger) Debug(_ context.Context, format string, a ...interface{}) {
	l.record(format, a...)
}

func (l *capturingLogger) Error(_ context.Context, format string, a ...interface{}) {
	l.record(format, a...)
}

func (l *capturingLogger) Info(_ context.Context, format string, a ...interface{}) {
	l.record(format, a...)
}

func (l *capturingLogger) InfoBlock(_ context.Context, opts log.BlockOptions, fn func()) {
	l.record("%s", opts.BlockTitle)
	fn()
}

func (l *capturingLogger) InfoBlockErr(_ context.Context, opts log.BlockOptions, fn func() error) error {
	l.record("%s", opts.BlockTitle)

	return fn()
}

func (l *capturingLogger) Trace(_ context.Context, format string, a ...interface{}) {
	l.record(format, a...)
}

func (l *capturingLogger) TraceStruct(_ context.Context, _ interface{}, format string, a ...interface{}) {
	l.record(format, a...)
}

func (l *capturingLogger) Warn(_ context.Context, format string, a ...interface{}) {
	l.record(format, a...)
}

func (l *capturingLogger) output() string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return strings.Join(l.lines, "\n")
}

func (l *capturingLogger) record(format string, a ...interface{}) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.lines = append(l.lines, fmt.Sprintf(format, a...))
}

type recordingLogger struct {
	log.Logger

	blocks []string
	lines  []string
}

func (l *recordingLogger) Info(_ context.Context, format string, a ...interface{}) {
	l.lines = append(l.lines, fmt.Sprintf(format, a...))
}

func (l *recordingLogger) InfoBlockErr(_ context.Context, opts log.BlockOptions, fn func() error) error {
	l.blocks = append(l.blocks, opts.BlockTitle)

	return fn()
}

type chartCopyTestImage struct {
	Children []ocispec.Descriptor
	Desc     ocispec.Descriptor
	Ref      string
}

type chartCopyTestTarEntry struct {
	Data []byte
	Name string
}

// Blocks the first write that contains blockOn until releaseCh is closed.
type blockingLogWriter struct {
	blockOn   string
	blockedCh chan struct{}
	logs      *kdutil.Concurrent[*bytes.Buffer]
	releaseCh chan struct{}
}

func (w *blockingLogWriter) String() string {
	var s string

	w.logs.RTransaction(func(buf *bytes.Buffer) {
		s = buf.String()
	})

	return s
}

func (w *blockingLogWriter) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(w.blockOn)) {
		select {
		case w.blockedCh <- struct{}{}:
		default:
		}

		<-w.releaseCh
	}

	w.logs.RWTransaction(func(buf *bytes.Buffer) {
		lo.Must(buf.Write(p))
	})

	return len(p), nil
}

type fakeRevisionLoader struct {
	getErr         error
	gets           []int
	prunedSet      map[int]bool
	revisions      []release.Metadata
	revisionsErr   error
	undecodableSet map[int]bool
}

func (l *fakeRevisionLoader) LoadRevision(ctx context.Context, revision release.Metadata, opts release.LoadRevisionOptions) (*release.RevisionData, error) {
	l.gets = append(l.gets, revision.Version)

	if l.prunedSet[revision.Version] {
		return nil, release.ErrReleaseNotFound
	}

	if l.undecodableSet[revision.Version] {
		return nil, fmt.Errorf("%w: rev %d", release.ErrReleaseUndecodable, revision.Version)
	}

	if l.getErr != nil {
		return nil, l.getErr
	}

	return &release.RevisionData{Metadata: revision, Loaded: opts, Resources: &release.RevisionResources{}}, nil
}

func (l *fakeRevisionLoader) Revisions(ctx context.Context) ([]release.Metadata, error) {
	if l.revisionsErr != nil {
		return nil, l.revisionsErr
	}

	return l.revisions, nil
}

// contextRecorder prints what the log calls receive, the way a logger could.
type contextRecorder struct {
	log.Logger

	hasOwnSecret bool
	mu           sync.Mutex
	printed      []string
}

func (r *contextRecorder) Debug(ctx context.Context, _ string, _ ...interface{}) {
	r.record(ctx)
}

func (r *contextRecorder) Info(ctx context.Context, _ string, _ ...interface{}) {
	r.record(ctx)
}

func (r *contextRecorder) record(ctx context.Context) {
	opts := common.HelmOptionsFromContext(ctx)

	r.mu.Lock()
	defer r.mu.Unlock()

	r.printed = append(r.printed, fmt.Sprintf("%+v %#v %#v", ctx, ctx, opts))
	r.hasOwnSecret = r.hasOwnSecret || opts.ChartLoadOpts.SecretsManager != secrets_manager.Manager
}

// installTestValuesRelease installs revision 1 of the release with newTestValuesChart, so that the
// cluster and the release storage are up to date with the returned options.
func installTestValuesRelease(t *testing.T, ctx context.Context, api *progressPhasesAPI) ReleaseInstallOptions {
	t.Helper()

	api.state.RWTransaction(func(s *progressPhasesAPIState) { s.allowApply = true })

	opts := newStuckRevisionInstallOptions(t, api)
	opts.Chart = newTestValuesChart(t)

	result, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)
	require.NoError(t, err)
	require.Equal(t, 1, result.Release.Revision)

	return opts
}

func newDeleteCandidatesInstallOptions(t *testing.T, api *progressPhasesAPI, manifest string) ReleaseInstallOptions {
	t.Helper()

	return ReleaseInstallOptions{
		KubeConnectionOptions: api.kubeOpts,
		Chart:                 newDeleteCandidatesChart(t, manifest),
		LegacyNoReleaseLock:   true,
		NoCreateNamespace:     true,
		NoShowNotes:           true,
		ReleaseInstallRuntimeOptions: common.ReleaseInstallRuntimeOptions{
			ReleaseStorageDriver:      "configmap",
			ResourceValidationOptions: common.ResourceValidationOptions{NoResourceValidation: true},
		},
		TempDirPath:     t.TempDir(),
		TrackingOptions: common.TrackingOptions{NoProgressTablePrint: true},
	}
}

// newTestValuesChart returns a chart with a ConfigMap and notes that depend on the values key and
// note.
func newTestValuesChart(t *testing.T) string {
	t.Helper()

	// The fake API serves no events, so readiness tracking must not block on them.
	chartPath := newDeleteCandidatesChart(t, `apiVersion: v1
kind: ConfigMap
metadata:
  name: progress-resource
  annotations:
    werf.io/track-termination-mode: NonBlocking
data:
  key: {{ .Values.key }}
`)
	addTestChartFile(t, chartPath, "values.yaml", "key: value\nnote: note\n")
	addTestChartFile(t, chartPath, "templates/NOTES.txt", "{{ .Values.note }}")

	return chartPath
}

func newTriggersReleaseChart(t *testing.T, api *progressPhasesAPI, annotations map[string]string) string {
	t.Helper()

	cm := corev1.ConfigMap{
		TypeMeta: metav1.TypeMeta{Kind: "ConfigMap", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{
			Name: "progress-resource", Namespace: "progress-ns",
			Annotations: lo.Assign(map[string]string{
				"meta.helm.sh/release-name": "progress-release", "meta.helm.sh/release-namespace": "progress-ns",
				"werf.io/delete-policy": "before-creation",
			}, annotations),
			Labels: map[string]string{"app.kubernetes.io/managed-by": "Helm"},
		},
		Data: map[string]string{"key": "value"},
	}
	body, err := json.Marshal(cm)
	require.NoError(t, err)
	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		s.configMaps[cm.Name] = cm
	})
	addProgressPhaseRevision(t, api, 1, string(body))

	chartPath := newProgressPhasesChart(t)
	require.NoError(t, os.MkdirAll(filepath.Join(chartPath, "templates"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(chartPath, "templates", "cm.yaml"), body, 0o600))

	return chartPath
}

func addProgressPhaseRevision(t *testing.T, api *progressPhasesAPI, revision int, manifest string) {
	t.Helper()

	addProgressPhaseRevisionWithStatus(t, api, revision, manifest, helmreleasestatus.StatusDeployed)
}

// addTestDiffPatches adds diff patches to the chart and returns the ones for the options. Only all of
// them together hide the drift from driftTestResource.
func addTestDiffPatches(t *testing.T, chartPath string) ([]string, spec.Patches) {
	t.Helper()

	addTestChartFile(t, chartPath, "patches.yaml", "diffPatches:\n- patch: del(.data.chart)\n")

	patchesFile := filepath.Join(t.TempDir(), "patches.yaml")
	require.NoError(t, os.WriteFile(patchesFile, []byte("diffPatches:\n- patch: del(.data.file)\n"), 0o600))

	return []string{patchesFile}, spec.Patches{Diff: []spec.Patch{{Patch: "del(.data.option)"}}}
}

func newCanceledDeployChart(t *testing.T, api *progressPhasesAPI, keptManifest string) string {
	t.Helper()

	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		s.allowApply = true
	})

	chartPath := newProgressPhasesChart(t)
	require.NoError(t, os.MkdirAll(filepath.Join(chartPath, "templates"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(chartPath, "templates", "kept.yaml"), []byte(strings.Replace(keptManifest, `"key":"value"`, `"key":"changed"`, 1)), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(chartPath, "templates", "canceled.yaml"), []byte(canceledResourceManifest), 0o600))

	return chartPath
}

func newChartCopyTestRegistry(t *testing.T) string {
	t.Helper()

	return newChartCopyTestRegistryWithTLS(t, "", "")
}

func newChartRenderInstallChart(t *testing.T, api *progressPhasesAPI) string {
	t.Helper()

	chartPath := newProgressPhasesChart(t)
	require.NoError(t, os.MkdirAll(filepath.Join(chartPath, "templates"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(chartPath, "templates", "cm.yaml"), []byte(addProgressPhasesConfigMap(t, api)), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(chartPath, "crds"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(chartPath, "crds", "crd.yaml"), []byte(`apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: widgets.example.com
spec:
  group: example.com
  names:
    kind: Widget
    plural: widgets
  scope: Namespaced
  versions:
  - name: v1
    served: true
    storage: true
    schema:
      openAPIV3Schema:
        type: object
`), 0o600))

	return chartPath
}

func newDeleteCandidatesChart(t *testing.T, manifest string) string {
	t.Helper()

	chartPath := newProgressPhasesChart(t)
	require.NoError(t, os.MkdirAll(filepath.Join(chartPath, "templates"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(chartPath, "templates", "cm.yaml"), []byte(manifest), 0o600))

	return chartPath
}

func newLatestRevisionSummary(namespace, name string, version int) release.MetadataWithSummary {
	summary := newTestReleaseSummary()

	return release.MetadataWithSummary{
		Metadata:     release.Metadata{Annotations: summary.Annotations, Namespace: namespace, Name: name, Version: version, Status: "deployed"},
		AppVersion:   summary.Chart.AppVersion,
		ChartName:    summary.Chart.Name,
		ChartVersion: summary.Chart.Version,
	}
}

// pushChartCopyTestImage pushes an image with a manifest per architecture, under an index if there
// are several, and returns it.
func pushChartCopyTestImage(t *testing.T, repo, tag string, architectures ...string) chartCopyTestImage {
	t.Helper()

	ctx := context.Background()
	repository := newChartCopyTestRepository(t, repo)

	var manifests []ocispec.Descriptor
	for _, architecture := range architectures {
		configDesc, err := oras.PushBytes(ctx, repository, ocispec.MediaTypeImageConfig, []byte(fmt.Sprintf(`{"architecture":%q,"os":"linux","tag":%q}`, architecture, tag)))
		require.NoError(t, err)

		layerDesc, err := oras.PushBytes(ctx, repository, ocispec.MediaTypeImageLayerGzip, gzipChartCopyTestData(t, []byte(repo+tag+architecture)))
		require.NoError(t, err)

		manifestData, err := json.Marshal(ocispec.Manifest{
			Versioned: specs.Versioned{SchemaVersion: 2},
			MediaType: ocispec.MediaTypeImageManifest,
			Config:    configDesc,
			Layers:    []ocispec.Descriptor{layerDesc},
		})
		require.NoError(t, err)

		manifestDesc, err := oras.PushBytes(ctx, repository, ocispec.MediaTypeImageManifest, manifestData)
		require.NoError(t, err)

		manifestDesc.Platform = &ocispec.Platform{OS: "linux", Architecture: architecture}
		manifests = append(manifests, manifestDesc)
	}

	if len(manifests) == 1 {
		require.NoError(t, repository.Tag(ctx, manifests[0], tag))

		return chartCopyTestImage{Desc: manifests[0], Ref: fmt.Sprintf("%s:%s@%s", repo, tag, manifests[0].Digest)}
	}

	indexData, err := json.Marshal(ocispec.Index{
		Versioned: specs.Versioned{SchemaVersion: 2},
		MediaType: ocispec.MediaTypeImageIndex,
		Manifests: manifests,
	})
	require.NoError(t, err)

	indexDesc, err := oras.TagBytes(ctx, repository, ocispec.MediaTypeImageIndex, indexData, tag)
	require.NoError(t, err)

	return chartCopyTestImage{Children: manifests, Desc: indexDesc, Ref: fmt.Sprintf("%s:%s@%s", repo, tag, indexDesc.Digest)}
}

func renderSecretValuesTypesChart(t *testing.T) {
	t.Helper()

	chartDir := newSecretValuesTypesChart(t)
	encryptSecretValuesTypesFile(t, filepath.Join(chartDir, "secret-values.yaml"))

	_, err := ChartRender(context.Background(), ChartRenderOptions{
		Chart:         chartDir,
		OutputNoPrint: true,
		SecretValuesOptions: common.SecretValuesOptions{
			SecretKey: secretValuesTypesSecretKey,
		},
		TempDirPath: t.TempDir(),
	})
	require.NoError(t, err)
}

// requireChartCopyTestImage checks that the image is in repo under tag with all its manifests.
func requireChartCopyTestImage(t *testing.T, repo, tag string, image chartCopyTestImage) {
	t.Helper()

	ctx := context.Background()
	repository := newChartCopyTestRepository(t, repo)

	desc, err := repository.Resolve(ctx, tag)
	require.NoError(t, err)
	assert.Equal(t, image.Desc.Digest, desc.Digest)

	for _, child := range image.Children {
		exists, err := repository.Exists(ctx, child)
		require.NoError(t, err)
		assert.True(t, exists, child.Digest.String())
	}
}

func requireTestHelmCompatibleRevision(t *testing.T, ctx context.Context, api *progressPhasesAPI, revision int) {
	t.Helper()

	stored := getTestReleaseResult(t, ctx, api, revision)
	require.Len(t, stored.ResourceSpecs, 1)
	assert.Contains(t, stored.ResourceSpecs[0].Unstruct.GetAnnotations(), common.AnnotationKeyHumanFailMode)

	api.state.RTransaction(func(s *progressPhasesAPIState) {
		require.NotEmpty(t, s.appliedConfigMaps)
		assert.Contains(t, s.appliedConfigMaps[len(s.appliedConfigMaps)-1].Annotations, common.AnnotationKeyHumanFailMode)
	})
}

// rewriteChartCopyTestArchiveIndex copies the uncompressed OCI image layout archive with its
// index.json changed by edit.
func rewriteChartCopyTestArchiveIndex(t *testing.T, archivePath, destinationPath string, edit func(index *ocispec.Index)) {
	t.Helper()

	archiveFile, err := os.Open(archivePath)
	require.NoError(t, err)

	defer archiveFile.Close()

	var entries []chartCopyTestTarEntry

	tarReader := tar.NewReader(archiveFile)
	for {
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			break
		}

		require.NoError(t, err)

		data, err := io.ReadAll(tarReader)
		require.NoError(t, err)

		if header.Name == ocispec.ImageIndexFile {
			var index ocispec.Index
			require.NoError(t, json.Unmarshal(data, &index))
			edit(&index)

			data, err = json.Marshal(index)
			require.NoError(t, err)
		}

		entries = append(entries, chartCopyTestTarEntry{Data: data, Name: header.Name})
	}

	require.NoError(t, os.WriteFile(destinationPath, tarChartCopyTestEntries(t, entries), 0o644))
}

// writeLegacyBundleChartCopyTestArchive writes a legacy bundle archive with the chart and a
// docker-save tarball per image tag.
func writeLegacyBundleChartCopyTestArchive(t *testing.T, chartData []byte, imageTarballs map[string][]byte) string {
	t.Helper()

	files := map[string][]byte{legacyBundleArchiveChartFileName: chartData}
	for tag, tarball := range imageTarballs {
		files[legacyBundleArchiveImagesDirName+"/"+tag+".tar.gz"] = gzipChartCopyTestData(t, tarball)
	}

	archivePath := filepath.Join(t.TempDir(), "bundle.tar.gz")
	require.NoError(t, os.WriteFile(archivePath, gzipChartCopyTestData(t, tarChartCopyTestFiles(t, files)), 0o644))

	return archivePath
}

func addProgressPhaseRevisionWithStatus(t *testing.T, api *progressPhasesAPI, revision int, manifest string, status helmreleasestatus.Status) {
	t.Helper()

	body, err := json.Marshal(map[string]any{
		"name": "progress-release", "namespace": "progress-ns", "version": revision,
		"info": map[string]any{"status": status}, "manifest": manifest,
		"chart": map[string]any{"metadata": map[string]any{"apiVersion": "v2", "name": "progress-chart", "version": "1.0.0"}},
	})
	require.NoError(t, err)

	key := fmt.Sprintf("sh.helm.release.v1.progress-release.v%d", revision)
	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		s.configMaps[key] = corev1.ConfigMap{
			TypeMeta: metav1.TypeMeta{Kind: "ConfigMap", APIVersion: "v1"},
			ObjectMeta: metav1.ObjectMeta{Name: key, Namespace: "progress-ns", UID: types.UID("uid-" + key), ResourceVersion: "1", Labels: map[string]string{
				"owner": "helm", "name": "progress-release", "version": fmt.Sprint(revision), "status": status.String(),
			}},
			Data: map[string]string{"release": base64.StdEncoding.EncodeToString(body)},
		}
	})
}

func addProgressPhasesConfigMap(t *testing.T, api *progressPhasesAPI) string {
	t.Helper()

	cm := corev1.ConfigMap{
		TypeMeta: metav1.TypeMeta{Kind: "ConfigMap", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{
			Name: "progress-resource", Namespace: "progress-ns",
			Annotations: map[string]string{"meta.helm.sh/release-name": "progress-release", "meta.helm.sh/release-namespace": "progress-ns"},
			Labels:      map[string]string{"app.kubernetes.io/managed-by": "Helm"},
		},
		Data: map[string]string{"key": "value"},
	}
	body, err := json.Marshal(cm)
	require.NoError(t, err)
	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		s.configMaps[cm.Name] = cm
	})

	return string(body)
}

func addReleaseConfigMap(t *testing.T, api *progressPhasesAPI, name string, annotations map[string]string) string {
	t.Helper()

	cm := corev1.ConfigMap{
		TypeMeta: metav1.TypeMeta{Kind: "ConfigMap", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: "progress-ns", UID: types.UID("uid-" + name),
			// The fake API serves no events, so readiness tracking must not block on them.
			Annotations: lo.Assign(map[string]string{
				"meta.helm.sh/release-name": "progress-release", "meta.helm.sh/release-namespace": "progress-ns",
				"werf.io/track-termination-mode": "NonBlocking",
			}, annotations),
			Labels: map[string]string{"app.kubernetes.io/managed-by": "Helm"},
		},
		Data: map[string]string{"key": "value"},
	}
	body, err := json.Marshal(cm)
	require.NoError(t, err)
	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		s.configMaps[cm.Name] = cm
	})

	return string(body)
}

func addTestChartFile(t *testing.T, chartPath, name, contents string) {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(chartPath, name), []byte(contents), 0o600))
}

func appliedKeptResourceValues(api *progressPhasesAPI) []string {
	var values []string
	api.state.RTransaction(func(s *progressPhasesAPIState) {
		for _, cm := range s.appliedConfigMaps {
			if cm.Name == "kept-resource" {
				values = append(values, cm.Data["key"])
			}
		}
	})

	return values
}

// appliedTestManagedFields returns the managed fields after a server-side apply by the manager,
// which owns exactly the applied data. Fields of metadata are left out.
func appliedTestManagedFields(t *testing.T, live []metav1.ManagedFieldsEntry, manager string, data map[string]string) []metav1.ManagedFieldsEntry {
	fields, err := json.Marshal(map[string]any{"f:data": lo.MapEntries(data, func(key, _ string) (string, any) {
		return "f:" + key, map[string]any{}
	})})
	if err != nil {
		t.Errorf("marshal managed fields: %s", err)
	}

	applied := newTestManagedFields(manager, metav1.ManagedFieldsOperationApply, string(fields))
	result := slices.Clone(live)

	for i, entry := range result {
		if entry.Manager == applied.Manager && entry.Operation == applied.Operation {
			result[i] = applied

			return result
		}
	}

	return append(result, applied)
}

func authenticatedMultipartProxy(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			w.WriteHeader(http.StatusUnauthorized)

			return
		}

		r.Header.Del("Authorization")
		next.ServeHTTP(w, r)
	})
}

// buildChartCopyTestChart returns a chart archive with the files under the app directory.
func buildChartCopyTestChart(t *testing.T, files map[string]string) []byte {
	t.Helper()

	buf := &bytes.Buffer{}
	gzipWriter := gzip.NewWriter(buf)
	tarWriter := tar.NewWriter(gzipWriter)

	for _, name := range lo.Keys(files) {
		require.NoError(t, tarWriter.WriteHeader(&tar.Header{Name: "app/" + name, Mode: 0o644, Size: int64(len(files[name])), Typeflag: tar.TypeReg}))
		_, err := tarWriter.Write([]byte(files[name]))
		require.NoError(t, err)
	}

	require.NoError(t, tarWriter.Close())
	require.NoError(t, gzipWriter.Close())

	return buf.Bytes()
}

func cancelOnRequest(cancel context.CancelFunc, method string) func(r *http.Request) {
	var cancelOnce sync.Once

	return func(r *http.Request) {
		if r.Method == method && r.URL.Query().Get("dryRun") == "" && filepath.Base(r.URL.Path) == "canceled-resource" {
			cancelOnce.Do(cancel)
		}
	}
}

func captureTestStdout(t *testing.T, fn func()) string {
	t.Helper()

	output, err := os.CreateTemp(t.TempDir(), "stdout")
	require.NoError(t, err)

	defer output.Close()

	stdout, colorEnabled := os.Stdout, color.Enable
	os.Stdout, color.Enable = output, false

	defer func() { os.Stdout, color.Enable = stdout, colorEnabled }()

	fn()

	data, err := os.ReadFile(output.Name())
	require.NoError(t, err)

	return string(data)
}

func chartCopyTestBlobPath(dgst digest.Digest) string {
	return path.Join(ocispec.ImageBlobsDir, dgst.Algorithm().String(), dgst.Encoded())
}

func collectProgressPhaseReports(ch <-chan progrep.ProgressReport) <-chan []progrep.ProgressReport {
	done := make(chan []progrep.ProgressReport, 1)
	go func() {
		var reports []progrep.ProgressReport
		for report := range ch {
			reports = append(reports, report)
		}

		done <- reports
	}()

	return done
}

func collectSlowProgressPhaseReports(ch <-chan progrep.ProgressReport) <-chan []progrep.ProgressReport {
	done := make(chan []progrep.ProgressReport, 1)
	go func() {
		time.Sleep(500 * time.Millisecond)

		var reports []progrep.ProgressReport
		for report := range ch {
			reports = append(reports, report)

			time.Sleep(20 * time.Millisecond)
		}

		done <- reports
	}()

	return done
}

func corruptTestRevision(t *testing.T, api *progressPhasesAPI, revision int) {
	t.Helper()

	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		cm, found := s.configMaps[fmt.Sprintf("sh.helm.release.v1.progress-release.v%d", revision)]
		require.True(t, found)

		cm.Data = map[string]string{"release": base64.StdEncoding.EncodeToString([]byte("corrupt"))}
		s.configMaps[cm.Name] = cm
	})
}

func deletedResourceConfigMaps(api *progressPhasesAPI) []string {
	var names []string
	api.state.RTransaction(func(s *progressPhasesAPIState) {
		for _, request := range s.requests {
			name, found := strings.CutPrefix(request, "DELETE /api/v1/namespaces/progress-ns/configmaps/")
			if found && !strings.HasPrefix(name, "sh.helm.release.v1.") {
				names = append(names, name)
			}
		}
	})

	return names
}

// driftTestResource changes the data of the ConfigMap, whose manifest must have the same keys.
// The drift is hidden by addTestDiffPatches.
func driftTestResource(api *progressPhasesAPI, name string) {
	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		cm := s.configMaps[name]
		cm.Data = map[string]string{"chart": "drifted", "file": "drifted", "option": "drifted"}
		s.configMaps[name] = cm
	})
}

func encryptSecretValuesTypesFile(t *testing.T, outputPath string) {
	t.Helper()

	require.NoError(t, SecretValuesFileEncrypt(context.Background(), "testdata/secret-values-types/plain-secret-values.yaml", SecretValuesFileEncryptOptions{
		OutputFilePath: outputPath,
		SecretKey:      secretValuesTypesSecretKey,
		TempDirPath:    t.TempDir(),
	}))
}

// failTestApplies makes every apply of the ConfigMap fail after it is stored.
func failTestApplies(api *progressPhasesAPI, name string) {
	api.state.RWTransaction(func(s *progressPhasesAPIState) { s.failedApplyPersists = true })

	api.onRequest = func(r *http.Request) {
		if r.Method == http.MethodPatch && r.URL.Query().Get("dryRun") == "" && path.Base(r.URL.Path) == name {
			api.state.RWTransaction(func(s *progressPhasesAPIState) { s.failConfigMaps = map[string]bool{name: true} })
		}
	}
}

// getTestRelease reads a stored revision whole through the public release codec; version 0 is the
// latest revision.
func getTestRelease(ctx context.Context, storage release.ReleaseStorager, namespace, name string, version int) (helmrelease.Accessor, error) {
	if version == 0 {
		revisions, err := storage.Revisions(ctx, name)
		if err != nil {
			return nil, fmt.Errorf("read release revisions: %w", err)
		}

		if len(revisions) == 0 {
			return nil, fmt.Errorf("release %q has no revisions", name)
		}

		version = revisions[len(revisions)-1].Version
	}

	rel := release.NewReleaseFromRevision(ctx, release.Metadata{Name: name, Namespace: namespace, Version: version}, storage)
	if err := rel.LoadFull(ctx); err != nil {
		return nil, fmt.Errorf("load release: %w", err)
	}

	data, err := json.Marshal(rel)
	if err != nil {
		return nil, fmt.Errorf("marshal release: %w", err)
	}

	var env struct {
		Release json.RawMessage `json:"release"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("unmarshal release: %w", err)
	}

	rls := &helmreleasev1.Release{}
	decoder := json.NewDecoder(bytes.NewReader(env.Release))
	decoder.UseNumber()

	if err := decoder.Decode(rls); err != nil {
		return nil, fmt.Errorf("unmarshal release body: %w", err)
	}

	accessor, err := helmrelease.NewAccessor(rls)
	if err != nil {
		return nil, fmt.Errorf("wrap release: %w", err)
	}

	return accessor, nil
}

func getTestReleaseResult(t *testing.T, ctx context.Context, api *progressPhasesAPI, revision int) *ReleaseGetResultV3 {
	t.Helper()

	result, err := ReleaseGet(ctx, "progress-release", "progress-ns", ReleaseGetOptions{
		KubeConnectionOptions: api.kubeOpts, OutputNoPrint: true, ReleaseStorageDriver: "configmap", Revision: revision, TempDirPath: t.TempDir(),
	})
	require.NoError(t, err)

	return result
}

func gzipChartCopyTestData(t *testing.T, data []byte) []byte {
	t.Helper()

	buf := &bytes.Buffer{}
	gzipWriter := gzip.NewWriter(buf)
	_, err := gzipWriter.Write(data)
	require.NoError(t, err)
	require.NoError(t, gzipWriter.Close())

	return buf.Bytes()
}

// mergePatchManagedFields merge patches the ConfigMap, only with metadata.managedFields.
func mergePatchManagedFields(t *testing.T, s *progressPhasesAPIState, name string, body io.Reader) (int, any) {
	data, err := io.ReadAll(body)
	if err != nil {
		t.Errorf("read ConfigMap merge patch: %s", err)

		return http.StatusBadRequest, nil
	}

	s.mergePatches = append(s.mergePatches, string(data))

	if patchErr, found := s.mergePatchErrs[name]; found {
		return int(patchErr.Code), patchErr
	}

	var patch struct {
		Metadata struct {
			ManagedFields []metav1.ManagedFieldsEntry `json:"managedFields"`
		} `json:"metadata"`
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&patch); err != nil {
		t.Errorf("a merge patch must change only managed fields: %s", err)

		return http.StatusBadRequest, nil
	}

	cm, found := s.configMaps[name]
	if !found {
		return http.StatusNotFound, nil
	}

	cm.ManagedFields = patch.Metadata.ManagedFields
	s.configMaps[name] = cm

	return http.StatusOK, cm
}

func newChartCopyTestOptions(t *testing.T) ChartCopyOptions {
	t.Helper()

	return ChartCopyOptions{
		ChartRepoConnectionOptions: common.ChartRepoConnectionOptions{ChartRepoInsecure: true},
		RegistryCredentialsPath:    filepath.Join(t.TempDir(), "config.json"),
		TempDirPath:                t.TempDir(),
	}
}

func newChartCopyTestRegistryClient(t *testing.T) *registry.Client {
	t.Helper()

	client, err := registry.NewClient(registry.ClientOptPlainHTTP(), registry.ClientOptWriter(io.Discard), registry.ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")))
	require.NoError(t, err)

	return client
}

// newChartCopyTestRegistryWithTLS starts a registry on localhost, served over HTTPS with the
// certificate and key if given, which must be signed by the Helm test root CA.
func newChartCopyTestRegistryWithTLS(t *testing.T, certPath, keyPath string) string {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	host := listener.Addr().String()
	require.NoError(t, listener.Close())

	config := &configuration.Configuration{}
	config.HTTP.Addr = host
	config.HTTP.DrainTimeout = time.Second
	config.Storage = configuration.Storage{"inmemory": configuration.Parameters{}}
	config.Log.Level = "fatal"
	config.Log.AccessLog.Disabled = true
	config.Validation.Manifests.URLs.Allow = []string{`^https://example\.com/`}
	config.HTTP.TLS.Certificate = certPath
	config.HTTP.TLS.Key = keyPath

	if certPath != "" {
		host = strings.Replace(host, "127.0.0.1", "localhost", 1)
	}

	t.Setenv("OTEL_TRACES_EXPORTER", "none")

	dockerRegistry, err := distributionregistry.NewRegistry(context.Background(), config)
	require.NoError(t, err)

	go func() {
		_ = dockerRegistry.ListenAndServe()
	}()

	t.Cleanup(func() {
		_ = dockerRegistry.Shutdown(context.Background())
	})

	healthClient := http.DefaultClient
	scheme := "http"

	if certPath != "" {
		caData, err := os.ReadFile("../helm/testdata/rootca.crt")
		require.NoError(t, err)

		rootCAs := x509.NewCertPool()
		require.True(t, rootCAs.AppendCertsFromPEM(caData))

		healthClient = &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: rootCAs, MinVersion: tls.VersionTLS12}}}
		scheme = "https"
	}

	require.Eventually(t, func() bool {
		resp, err := healthClient.Get(scheme + "://" + host + "/v2/")
		if err != nil {
			return false
		}
		defer resp.Body.Close()

		return resp.StatusCode == http.StatusOK
	}, 10*time.Second, 50*time.Millisecond)

	return host
}

func newChartCopyTestRepository(t *testing.T, repo string) *remote.Repository {
	t.Helper()

	repository, err := remote.NewRepository(repo)
	require.NoError(t, err)

	repository.PlainHTTP = true

	return repository
}

func newChartRenderInstallContext(t *testing.T) context.Context {
	t.Helper()

	ctx, cancel := context.WithTimeout(logboek.NewContext(context.Background(), logboek.NewLogger(io.Discard, io.Discard)), 10*time.Second)
	t.Cleanup(cancel)

	return ctx
}

func newChartRenderInstallOptions(t *testing.T, api *progressPhasesAPI, chartPath string, renderResult *ChartRenderResultV2) ReleaseInstallOptions {
	t.Helper()

	return ReleaseInstallOptions{
		KubeConnectionOptions:   api.kubeOpts,
		Chart:                   chartPath,
		LegacyChartRenderResult: renderResult,
		LegacyNoReleaseLock:     true,
		NoCreateNamespace:       true,
		NoShowNotes:             true,
		ReleaseInstallRuntimeOptions: common.ReleaseInstallRuntimeOptions{
			ExtraLabels:               map[string]string{"install-label": "install"},
			NoInstallStandaloneCRDs:   true,
			ReleaseStorageDriver:      "configmap",
			ResourceValidationOptions: common.ResourceValidationOptions{NoResourceValidation: true},
		},
		TempDirPath:     t.TempDir(),
		TrackingOptions: common.TrackingOptions{NoProgressTablePrint: true},
	}
}

func newChartRenderInstallRenderOptions(t *testing.T, api *progressPhasesAPI, chartPath, releaseName string) ChartRenderOptions {
	t.Helper()

	return ChartRenderOptions{
		KubeConnectionOptions: api.kubeOpts,
		Chart:                 chartPath,
		OutputFilePath:        filepath.Join(t.TempDir(), "output.yaml"),
		ReleaseName:           releaseName,
		ReleaseNamespace:      "progress-ns",
		ReleaseStorageDriver:  "configmap",
		Remote:                true,
		TempDirPath:           t.TempDir(),
	}
}

// newEncryptedTestChart creates a chart whose secret values and secret file, both holding content,
// are encrypted with key.
func newEncryptedTestChart(t *testing.T, apiVersion, content, key string) string {
	t.Helper()

	chartDir := t.TempDir()
	plainDir := t.TempDir()

	for path, data := range map[string]string{
		filepath.Join(chartDir, "Chart.yaml"):           "apiVersion: " + apiVersion + "\nname: encrypted\nversion: 0.1.0\n",
		filepath.Join(chartDir, "templates", "cm.yaml"): "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\ndata:\n  value: {{ .Values.value }}\n  file: {{ werf_secret_file \"file\" }}\n",
		filepath.Join(plainDir, "secret-values.yaml"):   "value: " + content + "\n",
		filepath.Join(plainDir, "file"):                 content,
	} {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(data), 0o644))
	}

	require.NoError(t, os.MkdirAll(filepath.Join(chartDir, "secret"), 0o755))
	require.NoError(t, SecretValuesFileEncrypt(context.Background(), filepath.Join(plainDir, "secret-values.yaml"), SecretValuesFileEncryptOptions{
		OutputFilePath: filepath.Join(chartDir, "secret-values.yaml"),
		SecretKey:      key,
		TempDirPath:    t.TempDir(),
	}))
	require.NoError(t, SecretFileEncrypt(context.Background(), filepath.Join(plainDir, "file"), SecretFileEncryptOptions{
		OutputFilePath: filepath.Join(chartDir, "secret", "file"),
		SecretKey:      key,
		TempDirPath:    t.TempDir(),
	}))

	return chartDir
}

func newLogCapturingContext(t *testing.T) (context.Context, *bytes.Buffer) {
	t.Helper()

	var logs bytes.Buffer

	ctx := logboek.NewContext(context.Background(), logboek.NewLogger(&logs, &logs))
	logboek.Context(ctx).Streams().SetWidth(1000)

	return ctx, &logs
}

func newMetadataReleaseListStorager(revisions []release.Metadata, summaries map[string]*release.ReleaseSummary, loadErrs ...error) *latestReleaseListStorager {
	return &latestReleaseListStorager{
		loads:     kdutil.NewConcurrent(&latestReleaseListLoads{errs: loadErrs}),
		revisions: revisions,
		summaries: summaries,
	}
}

func newProgressPhasesChart(t *testing.T) string {
	t.Helper()

	path := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(path, "Chart.yaml"), []byte("apiVersion: v2\nname: progress-chart\nversion: 1.0.0\n"), 0o600))

	return path
}

func newSecretValuesTypesChart(t *testing.T) string {
	t.Helper()

	path := t.TempDir()
	require.NoError(t, os.CopyFS(path, os.DirFS("testdata/secret-values-types/chart")))

	return path
}

func newTestReleaseGetData(t *testing.T, accessor helmrelease.Accessor) *release.RevisionData {
	t.Helper()

	rls, err := release.ReleaserToV1Release(accessor.Releaser())
	require.NoError(t, err)

	return &release.RevisionData{
		Metadata:     release.Metadata{Name: accessor.Name(), Namespace: accessor.Namespace(), Version: accessor.Version(), Status: accessor.Status(), Annotations: accessor.Annotations(), Labels: rls.Labels},
		LastDeployed: accessor.DeployedAt(),
		AppVersion:   rls.Chart.Metadata.AppVersion,
		ChartName:    rls.Chart.Name(),
		ChartVersion: rls.Chart.Metadata.Version,
		Loaded:       release.LoadRevisionOptions{Resources: true, Archive: true},
		Resources:    &release.RevisionResources{Manifest: rls.Manifest, Hooks: rls.Hooks, UnstoredManifest: rls.UnstoredManifest, Notes: rls.Info.Notes},
		Config:       rls.Config,
		Archive:      rls.Chart,
	}
}

func newTestReleaseSummary() *release.ReleaseSummary {
	return &release.ReleaseSummary{
		Annotations: map[string]string{"managed-by": "deckhouse"},
		Chart:       &release.ReleaseSummaryChart{AppVersion: "4.5.6", Name: "mychart", Version: "1.2.3"},
	}
}

func newTestRollbackOptions(t *testing.T, api *progressPhasesAPI, revision int) ReleaseRollbackOptions {
	t.Helper()

	return ReleaseRollbackOptions{
		KubeConnectionOptions: api.kubeOpts,
		TrackingOptions:       common.TrackingOptions{NoProgressTablePrint: true},
		LegacyNoReleaseLock:   true,
		NoShowNotes:           true,
		ReleaseStorageDriver:  "configmap",
		Revision:              revision,
		RollbackGraphPath:     filepath.Join(t.TempDir(), "graph.dot"),
		RollbackReportPath:    filepath.Join(t.TempDir(), "report.json"),
		TempDirPath:           t.TempDir(),
	}
}

func newTestUninstallOptions(t *testing.T, api *progressPhasesAPI) ReleaseUninstallOptions {
	t.Helper()

	return ReleaseUninstallOptions{
		KubeConnectionOptions: api.kubeOpts,
		TrackingOptions:       common.TrackingOptions{NoProgressTablePrint: true},
		LegacyNoReleaseLock:   true,
		ReleaseStorageDriver:  "configmap",
		TempDirPath:           t.TempDir(),
		UninstallGraphPath:    filepath.Join(t.TempDir(), "graph.dot"),
		UninstallReportPath:   filepath.Join(t.TempDir(), "report.json"),
	}
}

// newWerfDataChart copies the werf-data test chart and gives it a .werf-data/metadata.yaml with
// the given contents.
func newWerfDataChart(t *testing.T, metadata string) string {
	t.Helper()

	path := t.TempDir()
	require.NoError(t, os.CopyFS(path, os.DirFS("testdata/werf-data/chart")))
	require.NoError(t, os.MkdirAll(filepath.Join(path, werfdata.DirName), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(path, werfdata.DirName, werfdata.MetadataFileName), []byte(metadata), 0o600))

	return path
}

func progressPhaseReports(t *testing.T, ch <-chan progrep.ProgressReport) []progrep.ProgressReport {
	t.Helper()

	var reports []progrep.ProgressReport
	for {
		select {
		case report, ok := <-ch:
			if !ok {
				require.NotEmpty(t, reports)

				return reports
			}

			reports = append(reports, report)
		default:
			t.Fatal("public action did not close its progress report channel")
			return nil
		}
	}
}

func progressPhaseSequence(reports []progrep.ProgressReport) []progrep.PhaseKind {
	var phases []progrep.PhaseKind
	for _, report := range reports {
		if len(phases) == 0 || phases[len(phases)-1] != report.CurrentPhase {
			phases = append(phases, report.CurrentPhase)
		}
	}

	return phases
}

func readChartCopyTestArchiveIndex(t *testing.T, archivePath string) ocispec.Index {
	t.Helper()

	data, err := os.ReadFile(archivePath)
	require.NoError(t, err)

	if gzipReader, err := gzip.NewReader(bytes.NewReader(data)); err == nil {
		data, err = io.ReadAll(gzipReader)
		require.NoError(t, err)
	}

	var (
		index        ocispec.Index
		hasOCILayout bool
	)

	tarReader := tar.NewReader(bytes.NewReader(data))
	for {
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			break
		}

		require.NoError(t, err)

		switch header.Name {
		case ocispec.ImageLayoutFile:
			hasOCILayout = true
		case ocispec.ImageIndexFile:
			require.NoError(t, json.NewDecoder(tarReader).Decode(&index))
		}
	}

	require.True(t, hasOCILayout)

	return index
}

func readChartCopyTestChartFiles(t *testing.T, chartData []byte) map[string]string {
	t.Helper()

	archivePath := filepath.Join(t.TempDir(), "chart.tgz")
	require.NoError(t, os.WriteFile(archivePath, chartData, 0o644))

	return readChartPackTestArchiveFiles(t, archivePath)
}

func readChartCopyTestTarFiles(t *testing.T, archivePath string) map[string][]byte {
	t.Helper()

	archiveFile, err := os.Open(archivePath)
	require.NoError(t, err)

	defer archiveFile.Close()

	files := map[string][]byte{}

	tarReader := tar.NewReader(archiveFile)
	for {
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			return files
		}

		require.NoError(t, err)

		files[header.Name], err = io.ReadAll(tarReader)
		require.NoError(t, err)
	}
}

func readTestReleaseReport(t *testing.T, path string) ReleaseReportV3 {
	t.Helper()

	data, err := os.ReadFile(path)
	require.NoError(t, err)

	var report ReleaseReportV3
	require.NoError(t, json.Unmarshal(data, &report))

	return report
}

func readWerfDataTestMetadata(t *testing.T) string {
	t.Helper()

	metadata, err := os.ReadFile("testdata/werf-data/metadata.yaml")
	require.NoError(t, err)

	return string(metadata)
}

func recordLogs(t *testing.T) *recordingLogger {
	t.Helper()

	recorder := &recordingLogger{Logger: log.Default}
	origLogger := log.Default
	log.Default = recorder
	t.Cleanup(func() { log.Default = origLogger })

	return recorder
}

func renderedValuesJSON(t *testing.T, res *ChartRenderResultV2) string {
	t.Helper()

	require.Len(t, res.Resources, 1)

	valuesJSON, found, err := unstructured.NestedString(res.Resources[0].Unstruct.Object, "data", "values")
	require.NoError(t, err)
	require.True(t, found)

	return valuesJSON
}

func requireTestGraph(t *testing.T, path string) {
	t.Helper()

	graph, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(graph), "digraph")
}

func setTestRevisionStatus(t *testing.T, api *progressPhasesAPI, revision int, status helmreleasestatus.Status) {
	t.Helper()

	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		cm, found := s.configMaps[fmt.Sprintf("sh.helm.release.v1.progress-release.v%d", revision)]
		require.True(t, found)

		body := decodeMultipartTestHead(t, cm)
		body["info"].(map[string]any)["status"] = status.String()

		cm.Labels = maps.Clone(cm.Labels)
		cm.Labels["status"] = status.String()
		cm.Data = map[string]string{"release": encodeMultipartTestHead(t, body)}
		s.configMaps[cm.Name] = cm
	})
}

// setWerfDataMergedClusterConfigMap puts the werf-data test chart's ConfigMap into the cluster as
// installing it with the werf-data test metadata and caller options produces it, so the install
// has nothing to apply.
func setWerfDataMergedClusterConfigMap(api *progressPhasesAPI) {
	annotations := lo.Assign(map[string]string{
		"meta.helm.sh/release-name": "progress-release", "meta.helm.sh/release-namespace": "progress-ns",
	}, werfDataMergedAnnotations, werfDataMergedRuntimeAnnotations)
	labels := lo.Assign(map[string]string{"app.kubernetes.io/managed-by": "Helm"}, werfDataMergedLabels)

	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		s.configMaps["progress-resource"] = corev1.ConfigMap{
			TypeMeta: metav1.TypeMeta{Kind: "ConfigMap", APIVersion: "v1"},
			ObjectMeta: metav1.ObjectMeta{
				Name: "progress-resource", Namespace: "progress-ns", Annotations: annotations, Labels: labels,
			},
			Data: map[string]string{"key": "value"},
		}
	})
}

func signChartCopyTestChart(t *testing.T, chartData []byte) []byte {
	t.Helper()

	keyringPath, err := filepath.Abs("../helm/pkg/cmd/testdata/helm-test-key.secret")
	require.NoError(t, err)

	archivePath := filepath.Join(t.TempDir(), "app-1.0.0.tgz")
	require.NoError(t, os.WriteFile(archivePath, chartData, 0o644))
	require.NoError(t, (&helmaction.Package{Key: "helm-test", Keyring: keyringPath}).Clearsign(archivePath))

	provData, err := os.ReadFile(archivePath + ".prov")
	require.NoError(t, err)

	return provData
}

// sparseChartCopyTestImageTarball returns a docker-save tarball whose layer is a GNU PAX sparse
// file of realSize bytes stored in about a kilobyte. Go can't write sparse files, so the PAX header
// is written as a regular file and then retyped.
func sparseChartCopyTestImageTarball(t *testing.T, realSize int64) []byte {
	t.Helper()

	buf := &bytes.Buffer{}
	tarWriter := tar.NewWriter(buf)

	for _, entry := range []chartCopyTestTarEntry{
		{Data: []byte(`[{"Config":"config.json","Layers":["layer.tar"]}]`), Name: "manifest.json"},
		{Data: []byte(`{"architecture":"amd64","os":"linux"}`), Name: "config.json"},
	} {
		require.NoError(t, tarWriter.WriteHeader(&tar.Header{Name: entry.Name, Mode: 0o644, Size: int64(len(entry.Data)), Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}))
		_, err := tarWriter.Write(entry.Data)
		require.NoError(t, err)
	}

	paxRecord := func(key, value string) string {
		record := " " + key + "=" + value + "\n"

		size := len(record) + len(strconv.Itoa(len(record)))
		if len(strconv.Itoa(size)) != len(strconv.Itoa(len(record))) {
			size++
		}

		return strconv.Itoa(size) + record
	}
	pax := paxRecord("GNU.sparse.major", "1") + paxRecord("GNU.sparse.minor", "0") + paxRecord("GNU.sparse.name", "layer.tar") + paxRecord("GNU.sparse.realsize", strconv.FormatInt(realSize, 10))

	require.NoError(t, tarWriter.Flush())

	paxHeaderOffset := buf.Len()

	require.NoError(t, tarWriter.WriteHeader(&tar.Header{Name: "pax", Mode: 0o644, Size: int64(len(pax)), Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}))
	_, err := tarWriter.Write([]byte(pax))
	require.NoError(t, err)

	data := make([]byte, 513)
	copy(data, "1\n0\n1\n")
	data[512] = 'x'
	require.NoError(t, tarWriter.WriteHeader(&tar.Header{Name: "GNUSparseFile.0/layer.tar", Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}))
	_, err = tarWriter.Write(data)
	require.NoError(t, err)
	require.NoError(t, tarWriter.Close())

	result := buf.Bytes()
	header := result[paxHeaderOffset : paxHeaderOffset+512]
	header[156] = tar.TypeXHeader
	copy(header[148:156], "        ")

	var checksum int
	for _, b := range header {
		checksum += int(b)
	}

	copy(header[148:156], fmt.Sprintf("%06o\x00 ", checksum))

	return result
}

// The lease is removed repeatedly, as a concurrent renewal may write it back.
func takeOverReleaseLock(ctx context.Context, api *progressPhasesAPI) {
	for {
		api.state.RWTransaction(func(s *progressPhasesAPIState) {
			lockConfigMap := s.configMaps[common.LockConfigMapName]
			lockConfigMap.Annotations = nil
			s.configMaps[common.LockConfigMapName] = lockConfigMap
		})

		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// tarChartCopyTestEntries returns a tar with the entries in order, duplicates included.
func tarChartCopyTestEntries(t *testing.T, entries []chartCopyTestTarEntry) []byte {
	t.Helper()

	buf := &bytes.Buffer{}
	tarWriter := tar.NewWriter(buf)

	for _, entry := range entries {
		require.NoError(t, tarWriter.WriteHeader(&tar.Header{Name: entry.Name, Mode: 0o644, Size: int64(len(entry.Data)), Typeflag: tar.TypeReg}))
		_, err := tarWriter.Write(entry.Data)
		require.NoError(t, err)
	}

	require.NoError(t, tarWriter.Close())

	return buf.Bytes()
}

func tarChartCopyTestFiles(t *testing.T, files map[string][]byte) []byte {
	t.Helper()

	buf := &bytes.Buffer{}
	tarWriter := tar.NewWriter(buf)

	for _, name := range lo.Keys(files) {
		require.NoError(t, tarWriter.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(files[name])), Typeflag: tar.TypeReg}))
		_, err := tarWriter.Write(files[name])
		require.NoError(t, err)
	}

	require.NoError(t, tarWriter.Close())

	return buf.Bytes()
}

// testClusterWrites returns the requests that change the cluster.
func testClusterWrites(requests []multipartTestRequest) []string {
	var writes []string
	for _, request := range requests {
		if request.method != http.MethodGet && !strings.Contains(request.query, "dryRun=All") {
			writes = append(writes, request.method+" "+request.path)
		}
	}

	return writes
}

func testResourceSpecID(res *spec.ResourceSpec, _ int) string {
	return res.IDHuman()
}

func verifyChartCopyTestSignature(t *testing.T, chartData, provData []byte, archiveName string) {
	t.Helper()

	publicKeyringPath, err := filepath.Abs("../helm/pkg/cmd/testdata/helm-test-key.pub")
	require.NoError(t, err)

	signatory, err := provenance.NewFromKeyring(publicKeyringPath, "")
	require.NoError(t, err)

	_, err = signatory.Verify(chartData, provData, archiveName)
	require.NoError(t, err)
}
