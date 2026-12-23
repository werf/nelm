package release

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path"
	"slices"
	"sort"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/metadata"
	metadatafake "k8s.io/client-go/metadata/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	chartv2 "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/log"
)

const testNamespace = "test-ns"

var (
	_ storageBackend    = (*instrumentedBackend)(nil)
	_ http.RoundTripper = (*multipartCountingTransport)(nil)
)

type multipartTestTransport func(*http.Request) (*http.Response, error)

func (f multipartTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type testKubeStorage struct {
	backend         *kubeStorageBackend
	client          *k8sfake.Clientset
	metadataClient  *metadatafake.FakeMetadataClient
	resourceVersion atomic.Int64
	storage         *ReleaseStorage
}

func newTestKubeStorage(t *testing.T, kind kubeStorageKind, namespace string, historyLimit int) *testKubeStorage {
	t.Helper()

	scheme := metadatafake.NewTestScheme()
	require.NoError(t, metav1.AddMetaToScheme(scheme))

	client := k8sfake.NewClientset()
	metadataClient := metadatafake.NewSimpleMetadataClient(scheme)
	backend := newKubeStorageBackend(kind, client, metadataClient)
	s := &testKubeStorage{
		backend:        backend,
		client:         client,
		metadataClient: metadataClient,
		storage:        newReleaseStorage(namespace, backend, historyLimit),
	}

	client.PrependReactor("*", backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		object, ok := action.(interface{ GetObject() runtime.Object })
		if !ok || (action.GetVerb() != "create" && action.GetVerb() != "update") {
			return false, nil, nil
		}

		meta, err := apimeta.Accessor(object.GetObject())
		require.NoError(t, err)
		meta.SetResourceVersion(strconv.FormatInt(s.resourceVersion.Add(1), 10))

		return false, nil, nil
	})

	metadataClient.PrependReactor("get", backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		object, err := client.Tracker().Get(backend.gvr(), action.GetNamespace(), action.(k8stesting.GetAction).GetName())
		if err != nil {
			return true, nil, fmt.Errorf("read tracked metadata: %w", err)
		}

		meta, err := apimeta.Accessor(object)
		require.NoError(t, err)

		return true, apimeta.AsPartialObjectMetadata(meta), nil
	})

	metadataClient.PrependReactor("patch", backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		handled, object, err := k8stesting.ObjectReaction(client.Tracker())(action)
		if err != nil {
			return true, nil, fmt.Errorf("patch tracked object: %w", err)
		}

		require.True(t, handled)

		meta, err := apimeta.Accessor(object)
		require.NoError(t, err)
		meta.SetResourceVersion(strconv.FormatInt(s.resourceVersion.Add(1), 10))

		if err := client.Tracker().Update(backend.gvr(), object, action.GetNamespace()); err != nil {
			return true, nil, fmt.Errorf("record patched object version: %w", err)
		}

		return true, apimeta.AsPartialObjectMetadata(meta), nil
	})

	return s
}

type latestListingBackend struct {
	storageBackend

	err        error
	generate   func(fn func(*storedObject) error) error
	listings   int
	objects    []*storedObject
	selector   labels.Selector
	withBodies bool
}

func (b *latestListingBackend) scanLatestCandidates(ctx context.Context, namespace string, selector labels.Selector, withBodies, withAnnotations bool, fn func(*storedObject) error) error {
	b.listings++
	b.withBodies = withBodies

	b.selector = selector
	if b.err != nil {
		return b.err
	}

	visit := func(obj *storedObject) error {
		if !withAnnotations {
			clonedObject := *obj
			clonedObject.Annotations = nil
			obj = &clonedObject
		}

		return fn(obj)
	}
	if b.generate != nil {
		return b.generate(visit)
	}

	for _, obj := range b.objects {
		if namespace != "" && obj.Namespace != namespace {
			continue
		}

		if obj.Labels[storageLabelOwner] != storageOwner || !selector.Matches(labels.Set(obj.Labels)) {
			continue
		}

		if err := visit(obj); err != nil {
			return err
		}
	}

	return nil
}

// The client-go metadata fake drops continue tokens.
type pagedMetadataClient struct {
	metadata.ResourceInterface

	pages    map[string]*metav1.PartialObjectMetadataList
	requests []metav1.ListOptions
}

func (c *pagedMetadataClient) List(ctx context.Context, opts metav1.ListOptions) (*metav1.PartialObjectMetadataList, error) {
	if lo.ContainsBy(c.requests, func(previous metav1.ListOptions) bool {
		return previous.Continue == opts.Continue && previous.LabelSelector == opts.LabelSelector
	}) {
		return nil, fmt.Errorf("page with continue token %q requested twice", opts.Continue)
	}

	c.requests = append(c.requests, opts)

	page, found := c.pages[opts.Continue]
	if !found {
		return nil, fmt.Errorf("unexpected continue token %q", opts.Continue)
	}

	sel, err := labels.Parse(opts.LabelSelector)
	if err != nil {
		return nil, fmt.Errorf("parse test selector: %w", err)
	}

	result := page.DeepCopy()
	result.Items = lo.Filter(result.Items, func(i metav1.PartialObjectMetadata, _ int) bool { return sel.Matches(labels.Set(i.Labels)) })

	return result, nil
}

func (c *pagedMetadataClient) Namespace(string) metadata.ResourceInterface {
	return c
}

func (c *pagedMetadataClient) Resource(schema.GroupVersionResource) metadata.Getter {
	return c
}

type instrumentedBackend struct {
	storageBackend

	deleteErr    error
	listErr      error
	lists        int
	writeCtxErrs []error
	// writeErr is returned after the write is applied, like a lost response.
	writeErr error
}

func (b *instrumentedBackend) create(ctx context.Context, obj *storedObject) error {
	b.writeCtxErrs = append(b.writeCtxErrs, ctx.Err())

	if err := b.storageBackend.create(ctx, obj); err != nil {
		return fmt.Errorf("create test storage object: %w", err)
	}

	return b.writeErr
}

func (b *instrumentedBackend) delete(ctx context.Context, namespace, key string) error {
	if b.deleteErr != nil {
		return b.deleteErr
	}

	if err := b.storageBackend.delete(ctx, namespace, key); err != nil {
		return fmt.Errorf("delete test storage object: %w", err)
	}

	return b.writeErr
}

func (b *instrumentedBackend) listMetadata(ctx context.Context, namespace, name string, withAnnotations bool) ([]*storedObject, error) {
	b.lists++

	if b.listErr != nil {
		return nil, b.listErr
	}

	return b.storageBackend.listMetadata(ctx, namespace, name, withAnnotations)
}

func (b *instrumentedBackend) update(ctx context.Context, obj *storedObject) error {
	b.writeCtxErrs = append(b.writeCtxErrs, ctx.Err())

	if err := b.storageBackend.update(ctx, obj); err != nil {
		return fmt.Errorf("update test storage object: %w", err)
	}

	return b.writeErr
}

type multipartCountingTransport struct {
	next     http.RoundTripper
	requests *atomic.Int64
}

func (t *multipartCountingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	t.requests.Add(1)

	response, err := t.next.RoundTrip(request)
	if err != nil {
		return nil, fmt.Errorf("perform API request: %w", err)
	}

	return response, nil
}

type multipartMeasurement struct {
	Sample              int           `json:"sample"`
	Backend             string        `json:"backend"`
	Corpus              string        `json:"corpus"`
	StoredBytes         int           `json:"storedBytes"`
	Objects             int           `json:"objects"`
	WriteRequests       int64         `json:"writeRequests"`
	FullReadRequests    int64         `json:"fullReadRequests"`
	PartialReadRequests int64         `json:"partialReadRequests"`
	StateWriteRequests  int64         `json:"stateWriteRequests"`
	WriteDuration       time.Duration `json:"writeDurationNs"`
	FullReadDuration    time.Duration `json:"fullReadDurationNs"`
	PartialReadDuration time.Duration `json:"partialReadDurationNs"`
	StateWriteDuration  time.Duration `json:"stateWriteDurationNs"`
	DeleteRequests      int64         `json:"deleteRequests"`
	DeleteDuration      time.Duration `json:"deleteDurationNs"`
	QPS                 int           `json:"qps"`
	Burst               int           `json:"burst"`
}

type fakeRevisionLoader struct {
	data  map[int]*RevisionData
	loads []LoadRevisionOptions
}

func (l *fakeRevisionLoader) LoadRevision(ctx context.Context, revision Revision, opts LoadRevisionOptions) (*RevisionData, error) {
	l.loads = append(l.loads, opts)

	version := revision.Version
	if version == 0 {
		version = len(l.data)
	}

	data, found := l.data[version]
	if !found {
		return nil, ErrReleaseNotFound
	}

	projection := *data
	projection.Loaded = opts

	if !opts.Archive {
		projection.Archive = nil
	}

	if !opts.Resources {
		projection.Resources, projection.Config = nil, nil
	}

	return &projection, nil
}

func (b *kubeStorageBackend) readMultipartState(ctx context.Context, revision Revision) (*storedObject, *multipartState, error) {
	obj, err := b.get(ctx, revision.Namespace, storageKey(revision.Name, revision.Version))
	if err != nil {
		return nil, nil, fmt.Errorf("read multipart state object for test revision %d: %w", revision.Version, err)
	}

	state, err := decodeMultipartState(obj)
	if err != nil {
		return nil, nil, fmt.Errorf("decode test revision state %q: %w", obj.Key, err)
	}

	return obj, state, nil
}

// TestMain silences logging: tests pass contexts without a bound logger, on which logging panics.
func TestMain(m *testing.M) {
	log.Default.SetLevel(context.Background(), log.SilentLevel)
	os.Exit(m.Run())
}

func testMultipartQuotaRetry(t *testing.T, backend *kubeStorageBackend, namespace string) {
	t.Helper()
	ctx := t.Context()
	storage := newReleaseStorage(namespace, backend, 0)
	rel := statusGrowthTestRelease(t, namespace, "quota-promotion")
	require.NoError(t, createTestRevision(ctx, t, storage, multipartTestAccessor(t, rel)))
	objects, err := backend.metadataClient.Resource(backend.gvr()).Namespace(namespace).List(ctx, metav1.ListOptions{})
	require.NoError(t, err)

	quotas := backend.client.CoreV1().ResourceQuotas(namespace)
	key := corev1.ResourceName("count/" + backend.gvr().Resource)
	quota, err := quotas.Create(ctx, &corev1.ResourceQuota{
		ObjectMeta: metav1.ObjectMeta{GenerateName: "promotion-"},
		Spec:       corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{key: *resource.NewQuantity(int64(len(objects.Items)+1), resource.DecimalSI)}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		current, err := quotas.Get(ctx, quota.Name, metav1.GetOptions{})
		require.NoError(c, err)
		assert.Contains(c, current.Status.Hard, key)
	}, 30*time.Second, 200*time.Millisecond)

	err = updateTestRevisionState(ctx, t, storage, revisionFromRelease(rel), revisionState{Status: helmreleasecommon.StatusSuperseded})
	require.True(t, apierrors.IsForbidden(err), "%v", err)
	_, err = storage.LoadRevision(ctx, revisionFromRelease(rel), LoadRevisionOptions{})
	require.NoError(t, err)
	head, err := backend.getObjectMetadata(ctx, namespace, storageKey(rel.Name, rel.Version))
	require.NoError(t, err)
	require.Empty(t, head.Labels[multipartRoleLabel])
	require.NoError(t, quotas.Delete(ctx, quota.Name, metav1.DeleteOptions{}))
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		err := updateTestRevisionState(ctx, t, storage, revisionFromRelease(rel), revisionState{Status: helmreleasecommon.StatusSuperseded})
		assert.NoError(c, err)
	}, 15*time.Second, 200*time.Millisecond)

	after, err := storage.LoadRevision(ctx, revisionFromRelease(rel), LoadRevisionOptions{Resources: true})
	require.NoError(t, err)
	head, err = backend.getObjectMetadata(ctx, namespace, storageKey(rel.Name, rel.Version))
	require.NoError(t, err)
	require.Equal(t, multipartHeadRole, head.Labels[multipartRoleLabel])
	require.Equal(t, rel.Config, after.Config)
	require.Equal(t, helmreleasecommon.StatusSuperseded.String(), after.Revision.Status)
	require.Equal(t, rel.Info.Description, after.Description)
}

func newTestLifecycleRelease(t *testing.T, multipart bool) *helmrelease.Release {
	t.Helper()

	rel := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)

	rel.Info.Resources = map[string][]runtime.Object{"ConfigMap": {}}
	if multipart {
		rel = multipartTestRelease(t, 1)
	}

	rel.Info.FirstDeployed = time.Date(2023, 1, 2, 3, 4, 5, 0, time.UTC)
	rel.Info.LastDeployed = time.Date(2023, 6, 7, 8, 9, 10, 0, time.UTC)
	rel.Info.Deleted = time.Date(2023, 11, 12, 13, 14, 15, 0, time.UTC)
	rel.Info.Description = "stored description"
	rel.Info.Notes = "stored notes"
	rel.Info.Annotations = map[string]string{"team": "core"}

	return rel
}

// statusGrowthTestRelease returns a failed ordinary release that fits one storage object, but needs
// multipart storage once its status becomes superseded.
func statusGrowthTestRelease(t *testing.T, namespace, name string) *helmrelease.Release {
	t.Helper()

	rls := multipartTestRelease(t, 1)
	rls.Name, rls.Namespace = name, namespace
	payload := rls.Config["large"].(string)

	size := func(length int, status helmreleasecommon.Status) int {
		rls.Config["large"], rls.Info.Status = payload[:length], status
		obj, err := newStoredObject(namespace, rls, storageLabelCreatedAt)
		require.NoError(t, err)

		return len(obj.Body)
	}

	// The longer status rarely changes the compressed and base64 encoded size, so it crosses the
	// limit only at a few lengths, and for some contents at none: vary the description until it does.
	for variant := range 100 {
		rls.Info.Description = fmt.Sprintf("stored description %d", variant)

		first := sort.Search(len(payload), func(length int) bool {
			return size(length, helmreleasecommon.StatusSuperseded) > multipartObjectLimit
		})
		for length := first; length < len(payload) && size(length, helmreleasecommon.StatusFailed) <= multipartObjectLimit; length++ {
			if size(length, helmreleasecommon.StatusSuperseded) > multipartObjectLimit {
				rls.Config["large"], rls.Info.Status = payload[:length], helmreleasecommon.StatusFailed

				return rls
			}
		}
	}

	require.FailNow(t, "no payload length fits with the failed status and overflows with the superseded one")

	return nil
}

func testMultipartCommitOrder(t *testing.T, config *rest.Config, kubeconfig, namespace string, backend *kubeStorageBackend, order string) {
	t.Helper()
	ctx := t.Context()
	kind, metaClient := backend.kind, backend.metadataClient
	rel := multipartTestRelease(t, 1)
	rel.Name, rel.Namespace = order, namespace
	key := storageKey(rel.Name, 1)

	var commit func() int

	injected := rest.CopyConfig(config)
	injected.Wrap(func(next http.RoundTripper) http.RoundTripper {
		return multipartTestTransport(func(req *http.Request) (*http.Response, error) {
			if path.Base(req.URL.Path) == key && req.Method == http.MethodPut && commit == nil {
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				require.NoError(t, req.Body.Close())

				commit = func() int {
					delayed := req.Clone(ctx)
					delayed.Body = io.NopCloser(bytes.NewReader(body))
					response, err := next.RoundTrip(delayed)
					require.NoError(t, err)
					require.NoError(t, response.Body.Close())

					return response.StatusCode
				}

				return nil, context.DeadlineExceeded
			}

			if order == "commit-first" && path.Base(req.URL.Path) == key && req.Method == http.MethodDelete {
				require.Equal(t, http.StatusOK, commit())
			}

			response, err := next.RoundTrip(req)
			if err == nil && order == "during-cleanup" && path.Base(req.URL.Path) == key && req.Method == http.MethodDelete {
				require.Contains(t, []int{http.StatusConflict, http.StatusNotFound}, commit())
			}

			if err != nil {
				return nil, fmt.Errorf("submit Kubernetes request: %w", err)
			}

			return response, nil
		})
	})
	clientWithDelay, err := kubernetes.NewForConfig(injected)
	require.NoError(t, err)

	storage := newReleaseStorage(namespace, newKubeStorageBackend(kind, clientWithDelay, metaClient), 0)
	require.ErrorIs(t, createTestRevision(ctx, t, storage, multipartTestAccessor(t, rel)), context.DeadlineExceeded)
	require.NotNil(t, commit)

	placeholder, err := backend.get(ctx, namespace, key)
	require.NoError(t, err)
	stub, err := decodeStoredObject(placeholder)
	require.NoError(t, err)
	require.True(t, stub.Info.Status.IsPending())
	require.Equal(t, multipartManifest, stub.Manifest)

	if _, err := exec.LookPath("helm"); err == nil {
		cmd := exec.CommandContext(ctx, "helm", "get", "manifest", order, "--revision", "1")

		cmd.Env = append(os.Environ(), "HELM_DRIVER="+string(kind), "HELM_NAMESPACE="+namespace, "KUBECONFIG="+kubeconfig)
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		require.Contains(t, string(output), multipartManifest)
	}

	err = storage.FinalizeUninstall(ctx, rel.Name)
	if order == "commit-first" {
		require.True(t, apierrors.IsConflict(err), "%v", err)
		got, err := getTestRelease(ctx, storage, rel.Name, 1)
		require.NoError(t, err)
		require.Equal(t, rel.Config, got.Config())

		return
	}

	require.NoError(t, err)

	if order == "after-cleanup" {
		require.Contains(t, []int{http.StatusConflict, http.StatusNotFound}, commit())
	}

	_, err = getTestRelease(ctx, storage, rel.Name, 1)
	require.ErrorIs(t, err, ErrReleaseNotFound)
	objects, err := backend.multipartMetadata(ctx, namespace, rel.Name, 1)
	require.NoError(t, err)
	require.Empty(t, objects)
}

func editTestMultipartReleaseFile(t *testing.T, body map[string]any, edit func(file map[string]any)) {
	t.Helper()

	file := multipartTestReleaseFile(t, body)
	edit(file)

	data, err := json.Marshal(file)
	require.NoError(t, err)

	multipartTestReleaseFileEntry(t, body)["data"] = base64.StdEncoding.EncodeToString(data)
}

func multipartTestRelease(t *testing.T, version int) *helmrelease.Release {
	t.Helper()

	rls := newTestReleaseWithStatus("multipart", version, helmreleasecommon.StatusDeployed)
	payload := make([]byte, 1600000)
	_, err := rand.NewChaCha8([32]byte{42}).Read(payload)
	require.NoError(t, err)

	rls.Config = map[string]any{"large": base64.StdEncoding.EncodeToString(payload)}
	rls.Manifest = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: app\n"
	rls.Chart = &chartv2.Chart{
		Metadata: &chartv2.Metadata{Name: "chart", Version: "1.2.3"},
		Values:   map[string]any{"foo": "bar"},
	}

	return rls
}

func newTestReleaseAccessor(t *testing.T, name string, version int, status helmreleasecommon.Status) helmrel.Accessor {
	t.Helper()

	acc, err := helmrel.NewAccessor(newTestReleaseWithStatus(name, version, status))
	require.NoError(t, err)

	return acc
}

func assertNoMultipartGeneration(t *testing.T, obj *storedObject) {
	t.Helper()

	assert.NotContains(t, obj.Labels, "werf.io/nelm-storage-generation", obj.Key)

	if obj.Labels[multipartRoleLabel] != multipartHeadRole {
		return
	}

	rel, err := decodeStoredObject(obj)
	require.NoError(t, err)

	var index struct {
		Groups map[string]map[string]json.RawMessage `json:"groups"`
	}
	require.NoError(t, json.Unmarshal(multipartTestReleaseFileData(t, rel), &index))
	require.NotEmpty(t, index.Groups)

	for group, descriptor := range index.Groups {
		assert.NotContains(t, descriptor, "generation", group)
	}
}

func coldHistoryRevisions(t *testing.T, storage *ReleaseStorage, name string) []Revision {
	t.Helper()

	history, err := BuildHistory(t.Context(), name, storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)

	return historyRevisions(t, history)
}

func getTestRelease(ctx context.Context, storage *ReleaseStorage, name string, version int) (helmrel.Accessor, error) {
	data, err := storage.LoadRevision(ctx, Revision{Name: name, Namespace: storage.namespace, Version: version}, LoadRevisionOptions{Resources: true, Archive: true})
	if err != nil {
		return nil, fmt.Errorf("load test release %q revision %d: %w", name, version, err)
	}

	return testRevisionAccessor(data)
}

func historyTestRelease(ctx context.Context, history *History, version int) (helmrel.Accessor, error) {
	revisions, err := history.Revisions(ctx)
	if err != nil {
		return nil, fmt.Errorf("get test revisions: %w", err)
	}

	if version == 0 && len(revisions) > 0 {
		version = revisions[len(revisions)-1].Version
	}

	revision, found := lo.Find(revisions, func(r Revision) bool { return r.Version == version })
	if !found {
		return nil, ErrReleaseNotFound
	}

	rel, err := testFullRelease(ctx, NewReleaseFromRevision(ctx, revision, history))
	if err != nil {
		return nil, fmt.Errorf("load test revision %d: %w", version, err)
	}

	return rel, nil
}

func lastTestRelease(ctx context.Context, history *History) (helmrel.Accessor, bool, error) {
	last, found, err := loadLastTestRevision(ctx, history, LoadRevisionOptions{Resources: true, Archive: true})
	if err != nil {
		return nil, false, fmt.Errorf("load latest test revision: %w", err)
	}

	if !found {
		return nil, false, nil
	}

	rel, err := testFullRelease(ctx, last)
	if err != nil {
		return nil, false, fmt.Errorf("assemble latest test release: %w", err)
	}

	return rel, true, nil
}

func multipartTestReleaseFile(t *testing.T, body map[string]any) map[string]any {
	t.Helper()

	data, err := base64.StdEncoding.DecodeString(multipartTestReleaseFileEntry(t, body)["data"].(string))
	require.NoError(t, err)

	var file map[string]any
	require.NoError(t, json.Unmarshal(data, &file))

	return file
}

func newMemoryReleaseStorage(t *testing.T, rels ...*helmrelease.Release) *ReleaseStorage {
	t.Helper()

	backend := newMemoryStorageBackend()
	for _, rls := range rels {
		require.NoError(t, backend.create(context.Background(), newTestStoredObject(t, rls)))
	}

	return newReleaseStorage(testNamespace, backend, 0)
}

func newTestMultipartStorage(t *testing.T, kind kubeStorageKind) *testKubeStorage {
	t.Helper()
	s := newTestKubeHistoryStorage(t, kind, testNamespace, 0)

	resource := s.backend.gvr().Resource
	s.client.PrependReactor("*", resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		switch action.GetVerb() {
		case "create", "update":
			var object runtime.Object
			if action.GetVerb() == "create" {
				object = action.(k8stesting.CreateAction).GetObject().DeepCopyObject()
			} else {
				object = action.(k8stesting.UpdateAction).GetObject().DeepCopyObject()
			}

			meta, err := apimeta.Accessor(object)
			require.NoError(t, err)

			previous, getErr := s.client.Tracker().Get(s.backend.gvr(), meta.GetNamespace(), meta.GetName())
			if action.GetVerb() == "create" && getErr == nil {
				return true, nil, apierrors.NewAlreadyExists(schema.GroupResource{Resource: resource}, meta.GetName())
			}

			if action.GetVerb() == "update" {
				if getErr != nil {
					return true, nil, fmt.Errorf("get tracked object: %w", getErr)
				}

				old, err := apimeta.Accessor(previous)
				require.NoError(t, err)

				if (meta.GetUID() != "" && meta.GetUID() != old.GetUID()) || (meta.GetResourceVersion() != "" && meta.GetResourceVersion() != old.GetResourceVersion()) {
					return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: resource}, meta.GetName(), errors.New("instance changed"))
				}

				meta.SetUID(old.GetUID())
			}

			version := s.resourceVersion.Add(1)
			if action.GetVerb() == "create" {
				meta.SetUID(types.UID(fmt.Sprintf("uid-%d", version)))
			}

			meta.SetResourceVersion(strconv.FormatInt(version, 10))

			if action.GetVerb() == "create" {
				err = s.client.Tracker().Create(s.backend.gvr(), object, meta.GetNamespace())
			} else {
				err = s.client.Tracker().Update(s.backend.gvr(), object, meta.GetNamespace())
			}

			if err != nil {
				return true, nil, fmt.Errorf("write tracked object: %w", err)
			}

			return true, object, nil
		case "delete":
			deletion := action.(k8stesting.DeleteAction)

			object, err := s.client.Tracker().Get(s.backend.gvr(), action.GetNamespace(), deletion.GetName())
			if err != nil {
				return true, nil, fmt.Errorf("read tracked object: %w", err)
			}

			meta, err := apimeta.Accessor(object)
			require.NoError(t, err)

			if conditions := deletion.GetDeleteOptions().Preconditions; conditions != nil {
				if (conditions.UID != nil && *conditions.UID != meta.GetUID()) || (conditions.ResourceVersion != nil && *conditions.ResourceVersion != meta.GetResourceVersion()) {
					return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: resource}, meta.GetName(), errors.New("instance changed"))
				}
			}

			return true, nil, s.client.Tracker().Delete(s.backend.gvr(), action.GetNamespace(), deletion.GetName())
		}

		return false, nil, nil
	})

	return s
}

func newTestReleaseWithStatus(name string, version int, status helmreleasecommon.Status) *helmrelease.Release {
	return newTestRelease(testNamespace, name, version, status)
}

func newUndecodableTestStoredObject(t *testing.T, namespace, name string, version int, status helmreleasecommon.Status) *storedObject {
	t.Helper()

	obj := newTestStoredObject(t, newTestRelease(namespace, name, version, status))
	obj.Body = []byte("not a release body")

	return obj
}

func paginateTestMultipartListing(t *testing.T, s *testKubeStorage, heads []*storedObject) *pagedMetadataClient {
	t.Helper()

	objects := listTestMultipartMetadata(t, s, heads[0].Labels[storageLabelName])
	objects = append(objects, heads...)
	sort.Slice(objects, func(i, j int) bool {
		left := lo.Must(strconv.Atoi(objects[i].Labels[storageLabelVersion]))

		right := lo.Must(strconv.Atoi(objects[j].Labels[storageLabelVersion]))
		if left != right {
			return left < right
		}

		return objects[i].Key < objects[j].Key
	})

	items := lo.Map(objects, func(obj *storedObject, _ int) metav1.PartialObjectMetadata {
		return metav1.PartialObjectMetadata{ObjectMeta: metav1.ObjectMeta{
			Name: obj.Key, Namespace: obj.Namespace, UID: types.UID(obj.UID), ResourceVersion: obj.ResourceVersion, Labels: maps.Clone(obj.Labels), Annotations: maps.Clone(obj.Annotations),
		}}
	})

	middle := len(items) / 2
	metadataClient := &pagedMetadataClient{ResourceInterface: s.metadataClient.Resource(s.backend.gvr()).Namespace(testNamespace), pages: map[string]*metav1.PartialObjectMetadataList{
		"":     {ListMeta: metav1.ListMeta{Continue: "next"}, Items: items[:middle]},
		"next": {Items: items[middle:]},
	}}
	s.backend.metadataClient = metadataClient

	return metadataClient
}

func putTestKubeRelease(t *testing.T, s *testKubeStorage, rls *helmrelease.Release) {
	t.Helper()

	putTestKubeObject(t, s, newTestStoredObject(t, rls))
}

func rewriteTestHeadBody(t *testing.T, s *testKubeStorage, name string, rewrite func(map[string]any)) {
	t.Helper()

	head, err := s.backend.get(t.Context(), testNamespace, storageKey(name, 1))
	require.NoError(t, err)

	editTestHeadBody(t, head, rewrite)
	require.NoError(t, s.backend.update(t.Context(), head))
}

func writeTestOrdinaryRelease(ctx context.Context, t *testing.T, storage *ReleaseStorage, rls *helmrelease.Release) error {
	t.Helper()

	obj, err := newStoredObject(storage.namespace, rls, storageLabelModifiedAt)
	require.NoError(t, err)

	if _, kubernetes := storage.backend.(*kubeStorageBackend); !kubernetes {
		return storage.backend.update(ctx, obj)
	}

	current, err := storage.backend.get(ctx, obj.Namespace, obj.Key)
	if err != nil {
		return fmt.Errorf("read test revision: %w", err)
	}

	obj.UID, obj.ResourceVersion = current.UID, current.ResourceVersion

	return storage.updateOrdinaryRevisionState(ctx, obj, multipartTestAccessor(t, rls), &historyMetadata{name: rls.Name})
}

func assertRevisionDataState(t *testing.T, want revisionState, data *RevisionData) {
	t.Helper()

	assert.Equal(t, want.Status.String(), data.Revision.Status)
	assert.Equal(t, want.FirstDeployed, data.FirstDeployed)
	assert.Equal(t, want.LastDeployed, data.LastDeployed)
	assert.Equal(t, want.Deleted, data.Deleted)
	assert.Equal(t, want.Description, data.Description)
}

func countActions(actions []k8stesting.Action, verb string) int {
	var count int
	for _, action := range actions {
		if action.GetVerb() == verb {
			count++
		}
	}

	return count
}

func createTestRevision(ctx context.Context, t *testing.T, storage *ReleaseStorage, rel helmrel.Accessor) error {
	t.Helper()

	history, err := BuildHistory(ctx, rel.Name(), storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)

	if err := storage.createRevision(ctx, rel, &history.snapshot); err != nil {
		return fmt.Errorf("create test revision: %w", err)
	}

	return nil
}

func deleteTestRevision(ctx context.Context, t *testing.T, storage *ReleaseStorage, name string, version int) error {
	t.Helper()

	history, err := BuildHistory(ctx, name, storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)

	if err := storage.removeRevision(ctx, name, version, &history.snapshot); err != nil {
		return fmt.Errorf("delete test revision: %w", err)
	}

	return nil
}

func editTestHeadBody(t *testing.T, head *storedObject, rewrite func(map[string]any)) {
	t.Helper()

	var body map[string]any
	require.NoError(t, decodeReleaseBody(head.Body, &body))
	rewrite(body)

	raw, err := json.Marshal(body)
	require.NoError(t, err)

	head.Body = []byte(base64.StdEncoding.EncodeToString(raw))
}

func encodeHelmRelease(t *testing.T, rls *helmrelease.Release) []byte {
	t.Helper()

	data, err := json.Marshal(rls)
	require.NoError(t, err)

	var buf bytes.Buffer

	writer, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	require.NoError(t, err)

	_, err = writer.Write(data)
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	return []byte(base64.StdEncoding.EncodeToString(buf.Bytes()))
}

func historyRevisions(t *testing.T, history *History) []Revision {
	t.Helper()

	revisions, err := history.Revisions(t.Context())
	require.NoError(t, err)

	return revisions
}

func listTestKubeSecrets(t *testing.T, s *testKubeStorage, namespace string) []corev1.Secret {
	t.Helper()

	list, err := s.client.Tracker().List(corev1.SchemeGroupVersion.WithResource("secrets"), corev1.SchemeGroupVersion.WithKind("Secret"), namespace)
	require.NoError(t, err)

	secretList, ok := list.(*corev1.SecretList)
	require.True(t, ok)

	return secretList.Items
}

func listTestMultipartMetadata(t *testing.T, s *testKubeStorage, name string) []*storedObject {
	t.Helper()

	var objects []*storedObject

	selector := labels.Set{storageLabelOwner: multipartOwner, storageLabelName: name}.AsSelector().String()
	err := s.backend.listMetadataPages(t.Context(), testNamespace, selector, func(obj *storedObject) error {
		objects = append(objects, obj)

		return nil
	})
	require.NoError(t, err)

	return objects
}

func loadLastTestRevision(ctx context.Context, history *History, opts LoadRevisionOptions) (*Release, bool, error) {
	revisions, err := history.Revisions(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("get test revisions: %w", err)
	}

	revision, found := lo.Last(revisions)
	if !found {
		return nil, false, nil
	}

	rel := NewReleaseFromRevision(ctx, revision, history)
	if _, err := rel.data(ctx, opts, rel.loadRevision); err != nil {
		return nil, false, fmt.Errorf("load latest test revision: %w", err)
	}

	return rel, true, nil
}

func multipartActionObject(t *testing.T, kind kubeStorageKind, action k8stesting.Action) *storedObject {
	t.Helper()

	var object runtime.Object
	if action.GetVerb() == "create" {
		object = action.(k8stesting.CreateAction).GetObject()
	} else {
		object = action.(k8stesting.UpdateAction).GetObject()
	}

	if kind == kubeStorageKindSecret {
		return storedObjectFromKubeSecret(object.(*corev1.Secret))
	}

	return storedObjectFromKubeConfigMap(object.(*corev1.ConfigMap))
}

func multipartTestAccessor(t *testing.T, rls *helmrelease.Release) helmrel.Accessor {
	t.Helper()

	accessor, err := helmrel.NewAccessor(rls)
	require.NoError(t, err)

	return accessor
}

func multipartTestPartIdentities(ctx context.Context, t *testing.T, backend *kubeStorageBackend, name string, version int) map[string]string {
	t.Helper()

	objects, err := backend.multipartMetadata(ctx, testNamespace, name, version)
	require.NoError(t, err)

	identities := map[string]string{}
	for _, obj := range objects {
		if obj.Labels[multipartRoleLabel] != "part" {
			continue
		}

		require.NotEmpty(t, obj.UID, obj.Key)
		require.NotEmpty(t, obj.ResourceVersion, obj.Key)
		identities[obj.Key] = obj.UID + "/" + obj.ResourceVersion
	}

	return identities
}

func multipartTestReleaseFileData(t *testing.T, rls *helmrelease.Release) []byte {
	t.Helper()

	require.NotNil(t, rls.Chart)

	files := lo.Filter(rls.Chart.Files, func(file *chartcommon.File, _ int) bool { return file != nil && file.Name == ".nelm/release.json" })
	require.Len(t, files, 1)

	return files[0].Data
}

func multipartTestReleaseFileEntry(t *testing.T, body map[string]any) map[string]any {
	t.Helper()

	chart, ok := body["chart"].(map[string]any)
	require.True(t, ok, "release body has a chart")

	files, _ := chart["files"].([]any)
	entries := lo.Filter(files, func(file any, _ int) bool {
		entry, ok := file.(map[string]any)

		return ok && entry["name"] == ".nelm/release.json"
	})
	require.Len(t, entries, 1)

	return entries[0].(map[string]any)
}

func newTestHistoryOfRevisions(name string, revisions []Revision) *History {
	history := &History{releaseName: name, storage: newReleaseStorage(testNamespace, newMemoryStorageBackend(), 0)}
	history.snapshot = historyMetadata{name: name, entries: make([]*historyEntry, 0, len(revisions))}

	for _, revision := range revisions {
		entry := history.snapshot.ensureEntry(revision.Version)
		entry.revision, entry.visible = revision, true
	}

	return history
}

func newTestKubeHistoryStorage(t *testing.T, kind kubeStorageKind, namespace string, historyLimit int) *testKubeStorage {
	t.Helper()
	s := newTestKubeStorage(t, kind, namespace, historyLimit)

	s.metadataClient.PrependReactor("list", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		kindName := "Secret"
		if s.backend.kind == kubeStorageKindConfigMap {
			kindName = "ConfigMap"
		}

		list, err := s.client.Tracker().List(s.backend.gvr(), schema.GroupVersionKind{Version: "v1", Kind: kindName}, action.GetNamespace())
		if err != nil {
			return true, nil, fmt.Errorf("read tracked object: %w", err)
		}

		objects, err := apimeta.ExtractList(list)
		require.NoError(t, err)

		selector := action.(k8stesting.ListAction).GetListRestrictions().Labels

		result := &metav1.List{}
		for _, object := range objects {
			meta, err := apimeta.Accessor(object)
			require.NoError(t, err)

			if selector != nil && !selector.Matches(labels.Set(meta.GetLabels())) {
				continue
			}

			result.Items = append(result.Items, runtime.RawExtension{
				Object: &metav1.PartialObjectMetadata{
					ObjectMeta: metav1.ObjectMeta{
						Name:              meta.GetName(),
						Namespace:         meta.GetNamespace(),
						UID:               meta.GetUID(),
						ResourceVersion:   meta.GetResourceVersion(),
						DeletionTimestamp: meta.GetDeletionTimestamp(),
						Finalizers:        slices.Clone(meta.GetFinalizers()),
						OwnerReferences:   slices.Clone(meta.GetOwnerReferences()),
						Labels:            maps.Clone(meta.GetLabels()),
						Annotations:       maps.Clone(meta.GetAnnotations()),
					},
				},
			})
		}

		return true, result, nil
	})

	return s
}

func newTestMetadataPage(next string, objectLabels ...map[string]string) *metav1.PartialObjectMetadataList {
	list := &metav1.PartialObjectMetadataList{ListMeta: metav1.ListMeta{Continue: next}}
	for _, labels := range objectLabels {
		list.Items = append(list.Items, metav1.PartialObjectMetadata{
			ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "sh.helm.release.v1." + labels["name"] + ".v" + labels["version"], Labels: labels},
		})
	}

	return list
}

func newTestRelease(namespace, name string, version int, status helmreleasecommon.Status) *helmrelease.Release {
	return &helmrelease.Release{
		Name:      name,
		Namespace: namespace,
		Version:   version,
		Info:      &helmrelease.Info{Status: status},
	}
}

func newTestSQLBackend(t *testing.T) (*sqlStorageBackend, sqlmock.Sqlmock) {
	t.Helper()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)

	t.Cleanup(func() {
		assert.NoError(t, mock.ExpectationsWereMet())
		db.Close()
	})

	return newSQLStorageBackend(sqlx.NewDb(db, sqlDialect)), mock
}

func newTestStoredObject(t *testing.T, rls *helmrelease.Release) *storedObject {
	t.Helper()

	obj, err := newStoredObject(rls.Namespace, rls, storageLabelCreatedAt)
	require.NoError(t, err)

	return obj
}

func paginateTestKubeBodies(t *testing.T, s *testKubeStorage, first, second []*storedObject) {
	t.Helper()

	s.client.PrependReactor("list", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		opts := action.(k8stesting.ListActionImpl).GetListOptions()
		assert.EqualValues(t, kubeStoragePageSize, opts.Limit)

		token := opts.LabelSelector + "/next"

		page, next := first, token
		if opts.Continue != "" {
			require.Equal(t, token, opts.Continue)

			page, next = second, ""
		}

		if s.backend.kind == kubeStorageKindSecret {
			list := &corev1.SecretList{ListMeta: metav1.ListMeta{Continue: next}}
			for _, obj := range page {
				list.Items = append(list.Items, *newKubeSecret(obj))
			}

			return true, list, nil
		}

		list := &corev1.ConfigMapList{ListMeta: metav1.ListMeta{Continue: next}}
		for _, obj := range page {
			list.Items = append(list.Items, *newKubeConfigMap(obj))
		}

		return true, list, nil
	})
}

func putTestCopiedMultipartHead(t *testing.T, s *testKubeStorage, name string, source, target int) {
	t.Helper()

	ctx := context.Background()
	head, err := s.backend.get(ctx, testNamespace, storageKey(name, source))
	require.NoError(t, err)
	rls, err := decodeStoredObject(head)
	require.NoError(t, err)

	rls.Version, rls.Info.Status = target, helmreleasecommon.StatusPendingRollback
	obj, err := newStoredObject(testNamespace, rls, storageLabelCreatedAt)
	require.NoError(t, err)
	delete(obj.Annotations, storageAnnotationReleaseVersion)

	for _, label := range []string{multipartRoleLabel, multipartPlaceholderLabel} {
		if value, ok := head.Labels[label]; ok {
			obj.Labels[label] = value
		}
	}

	require.NoError(t, s.backend.create(ctx, obj))
}

// The typed and metadata fakes share no state.
func putTestKubeObject(t *testing.T, s *testKubeStorage, obj *storedObject) {
	t.Helper()

	require.NoError(t, s.backend.create(context.Background(), obj))

	kind := "Secret"
	if s.backend.kind == kubeStorageKindConfigMap {
		kind = "ConfigMap"
	}

	metadataObj := &metav1.PartialObjectMetadata{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: kind},
		ObjectMeta: metav1.ObjectMeta{
			Namespace:   obj.Namespace,
			Name:        obj.Key,
			Labels:      obj.Labels,
			Annotations: obj.Annotations,
		},
	}

	_, err := s.metadataClient.Resource(s.backend.gvr()).Namespace(obj.Namespace).(metadatafake.MetadataClient).CreateFake(metadataObj, metav1.CreateOptions{})
	require.NoError(t, err)

	s.client.ClearActions()
	s.metadataClient.ClearActions()
}

func rewriteTestHeadLabels(t *testing.T, s *testKubeStorage, key string, rewrite func(map[string]string)) {
	t.Helper()

	head, err := s.backend.get(t.Context(), testNamespace, key)
	require.NoError(t, err)

	rewrite(head.Labels)
	require.NoError(t, s.backend.update(t.Context(), head))
}

// storedTestReleaseInfo returns the release info of an ordinary head, or the state info of a
// multipart head, whose notes and resources live in parts.
func storedTestReleaseInfo(t *testing.T, head *storedObject, multipart bool) helmrelease.Info {
	t.Helper()

	if multipart {
		state, err := decodeMultipartState(head)
		require.NoError(t, err)

		return helmrelease.Info{
			FirstDeployed: state.Info.FirstDeployed,
			LastDeployed:  state.Info.LastDeployed,
			Deleted:       state.Info.Deleted,
			Description:   state.Info.Description,
			Status:        state.Info.Status,
		}
	}

	rel, err := decodeStoredObject(head)
	require.NoError(t, err)

	return *rel.Info
}

func summaryVersions(t *testing.T, summaries []RevisionSummary) []int {
	t.Helper()

	versions := make([]int, 0, len(summaries))
	for _, summary := range summaries {
		require.NoError(t, summary.DecodeErr)

		versions = append(versions, summary.Revision.Version)
	}

	return versions
}

// testFullRelease returns the whole release of rel with the status of the value, reading the
// groups that were not read yet.
func testFullRelease(ctx context.Context, rel *Release) (helmrel.Accessor, error) {
	acc, err := rel.fullAccessor(ctx, rel.loadRevision)
	if err != nil {
		return nil, fmt.Errorf("assemble test release %q revision %d: %w", rel.Name(), rel.Version(), err)
	}

	return acc, nil
}

func testGetNames(actions []k8stesting.Action) []string {
	var names []string
	for _, action := range actions {
		if get, ok := action.(k8stesting.GetAction); ok && action.GetVerb() == "get" {
			names = append(names, get.GetName())
		}
	}

	return names
}

func testHeadIsMultipart(t *testing.T, s *testKubeStorage, name string, version int) bool {
	t.Helper()

	obj, err := s.client.Tracker().Get(s.backend.gvr(), testNamespace, storageKey(name, version))
	require.NoError(t, err)
	meta, err := apimeta.Accessor(obj)
	require.NoError(t, err)

	return meta.GetLabels()[multipartRoleLabel] == multipartHeadRole && meta.GetAnnotations()[storageAnnotationReleaseVersion] == storageAnnotationReleaseVersionV1
}

func testLatestBodySelectors(t *testing.T, create func(*storedObject), list func(context.Context, string, labels.Selector, func(*storedObject) error) error) {
	t.Helper()

	for _, obj := range []*storedObject{
		{Namespace: "ns-a", Key: "a-v1", Labels: map[string]string{"owner": "helm", "name": "a", "version": "1", "packageChecksum": "old"}, Body: []byte("a-v1")},
		{Namespace: "ns-a", Key: "a-v2", Labels: map[string]string{"owner": "helm", "name": "a", "version": "2", "packageChecksum": "new"}, Body: []byte("a-v2")},
		{Namespace: "ns-b", Key: "b-v1", Labels: map[string]string{"owner": "helm", "name": "b", "version": "1"}, Body: []byte("b-v1")},
		{Namespace: "ns-a", Key: "foreign", Labels: map[string]string{"owner": "other", "packageChecksum": "old"}, Body: []byte("foreign")},
		{Namespace: "ns-a", Key: "unowned", Labels: map[string]string{"packageChecksum": "old"}, Body: []byte("unowned")},
	} {
		create(obj)
	}

	for _, tt := range []struct {
		name      string
		namespace string
		selector  string
		keys      []string
	}{
		{name: "all candidates", keys: []string{"ns-a/a-v1", "ns-a/a-v2", "ns-b/b-v1"}},
		{name: "exists", selector: "packageChecksum", keys: []string{"ns-a/a-v1", "ns-a/a-v2"}},
		{name: "equality before maximum", selector: "packageChecksum=old", keys: []string{"ns-a/a-v1"}},
		{name: "set", selector: "packageChecksum in (old,new)", keys: []string{"ns-a/a-v1", "ns-a/a-v2"}},
		{name: "missing notin", selector: "packageChecksum notin (old,new)", keys: []string{"ns-b/b-v1"}},
		{name: "namespace", namespace: "ns-a", keys: []string{"ns-a/a-v1", "ns-a/a-v2"}},
		{name: "owner contradiction", selector: "owner=other"},
		{name: "owner exclusion", selector: "owner!=helm"},
		{name: "owner set contradiction", selector: "owner in (other)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			selector, err := labels.Parse(tt.selector)
			require.NoError(t, err)

			renderedSelector := selector.String()

			var keys []string
			require.NoError(t, list(context.Background(), tt.namespace, selector, func(obj *storedObject) error {
				keys = append(keys, obj.Namespace+"/"+obj.Key)
				assert.Equal(t, obj.Key, string(obj.Body))

				return nil
			}))
			assert.ElementsMatch(t, tt.keys, keys)
			assert.Equal(t, renderedSelector, selector.String())
		})
	}

	t.Run("nothing", func(t *testing.T) {
		require.NoError(t, list(context.Background(), "", labels.Nothing(), func(*storedObject) error {
			t.Fatal("Nothing must not match any object")

			return nil
		}))
	})
}

func testRevisionAccessor(data *RevisionData) (helmrel.Accessor, error) {
	acc, err := helmrel.NewAccessor(revisionDataRelease(data))
	if err != nil {
		return nil, fmt.Errorf("wrap test revision: %w", err)
	}

	return acc, nil
}

func updateTestReleaseStatus(ctx context.Context, t *testing.T, storage *ReleaseStorage, rel helmrel.Accessor) error {
	t.Helper()

	history, err := BuildHistory(ctx, rel.Name(), storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)

	return history.UpdateReleaseState(ctx, NewReleaseFromAccessor(rel), UpdateReleaseStateOptions{KeepDeployedTimestamps: true})
}

func updateTestRevisionState(ctx context.Context, t *testing.T, storage *ReleaseStorage, revision Revision, state revisionState) error {
	t.Helper()

	history, err := BuildHistory(ctx, revision.Name, storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)

	rel := NewReleaseFromRevision(t.Context(), revision, history).WithStatus(ctx, state.Status)
	if err := history.UpdateReleaseState(ctx, rel, UpdateReleaseStateOptions{KeepDeployedTimestamps: true}); err != nil {
		return fmt.Errorf("update test revision: %w", err)
	}

	return nil
}
