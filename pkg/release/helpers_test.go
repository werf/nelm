package release

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/metadata"
	metadatafake "k8s.io/client-go/metadata/fake"
	k8stesting "k8s.io/client-go/testing"

	chartv2 "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

const testNamespace = "test-ns"

type testKubeStorage struct {
	backend        *kubeStorageBackend
	client         *k8sfake.Clientset
	metadataClient *metadatafake.FakeMetadataClient
	storage        *releaseStorage
}

func newTestKubeStorage(t *testing.T, kind kubeStorageKind, namespace string, historyLimit int) *testKubeStorage {
	t.Helper()

	scheme := metadatafake.NewTestScheme()
	require.NoError(t, metav1.AddMetaToScheme(scheme))

	client := k8sfake.NewClientset()
	metadataClient := metadatafake.NewSimpleMetadataClient(scheme)
	backend := newKubeStorageBackend(kind, client, metadataClient)

	metadataClient.PrependReactor("get", backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		object, err := client.Tracker().Get(backend.gvr(), action.GetNamespace(), action.(k8stesting.GetAction).GetName())
		if err != nil {
			return true, nil, fmt.Errorf("read tracked metadata: %w", err)
		}

		meta, err := apimeta.Accessor(object)
		require.NoError(t, err)

		return true, &metav1.PartialObjectMetadata{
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
		}, nil
	})

	return &testKubeStorage{
		backend:        backend,
		client:         client,
		metadataClient: metadataClient,
		storage:        newReleaseStorage(namespace, backend, historyLimit),
	}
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

func (b *kubeStorageBackend) readMultipartState(ctx context.Context, revision Revision) (*storedObject, *multipartState, error) {
	obj, err := b.get(ctx, revision.Namespace, multipartStateName(revision.Name, revision.Version))
	if err != nil {
		return nil, nil, err
	}

	state, err := decodeMultipartState(obj)
	if err != nil {
		return nil, nil, err
	}

	return obj, state, nil
}

func multipartTestPartGenerations(ctx context.Context, t *testing.T, backend *kubeStorageBackend, name string, version int) map[string][]string {
	t.Helper()

	objects, err := backend.multipartMetadata(ctx, testNamespace, name, version)
	require.NoError(t, err)

	generations := map[string][]string{}
	for _, obj := range objects {
		if obj.Labels[multipartRoleLabel] != "part" {
			continue
		}

		group := obj.Labels[multipartGroupLabel]
		if !slices.Contains(generations[group], obj.Labels[multipartGenerationLabel]) {
			generations[group] = append(generations[group], obj.Labels[multipartGenerationLabel])
		}
	}

	return generations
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

func newMemoryReleaseStorage(t *testing.T, rels ...*helmrelease.Release) *releaseStorage {
	t.Helper()

	backend := newMemoryStorageBackend()
	for _, rls := range rels {
		require.NoError(t, backend.create(context.Background(), newTestStoredObject(t, rls)))
	}

	return newReleaseStorage(testNamespace, backend, 0)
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

func putTestKubeRelease(t *testing.T, s *testKubeStorage, rls *helmrelease.Release) {
	t.Helper()

	putTestKubeObject(t, s, newTestStoredObject(t, rls))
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

func listTestKubeSecrets(t *testing.T, s *testKubeStorage, namespace string) []corev1.Secret {
	t.Helper()

	list, err := s.client.Tracker().List(corev1.SchemeGroupVersion.WithResource("secrets"), corev1.SchemeGroupVersion.WithKind("Secret"), namespace)
	require.NoError(t, err)

	secretList, ok := list.(*corev1.SecretList)
	require.True(t, ok)

	return secretList.Items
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

func newTestMetadataPage(next string, objectLabels ...map[string]string) *metav1.PartialObjectMetadataList {
	list := &metav1.PartialObjectMetadataList{ListMeta: metav1.ListMeta{Continue: next}}
	for _, labels := range objectLabels {
		list.Items = append(list.Items, metav1.PartialObjectMetadata{
			ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "sh.helm.release.v1." + labels["name"] + ".v" + labels["version"], Labels: labels},
		})
	}

	return list
}

func newTestMultipartStorage(t *testing.T, kind kubeStorageKind) *testKubeStorage {
	t.Helper()
	s := newTestKubeStorage(t, kind, testNamespace, 0)

	var counter int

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
			} else {
				meta.SetUID(types.UID(fmt.Sprintf("uid-%d", counter+1)))
			}

			counter++
			meta.SetResourceVersion(strconv.Itoa(counter))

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
	s.metadataClient.PrependReactor("list", resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		kindName := "Secret"
		if kind == kubeStorageKindConfigMap {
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

func paginateTestMultipartListing(t *testing.T, s *testKubeStorage, heads []*storedObject) *pagedMetadataClient {
	t.Helper()

	objects, err := s.backend.multipartMetadata(context.Background(), testNamespace, heads[0].Labels[storageLabelName], 0)
	require.NoError(t, err)

	objects = append(objects, heads...)
	sort.Slice(objects, func(i, j int) bool {
		left := lo.Must(strconv.Atoi(objects[i].Labels[storageLabelVersion]))

		right := lo.Must(strconv.Atoi(objects[j].Labels[storageLabelVersion]))
		if left != right {
			return left < right
		}

		return objects[i].Key < objects[j].Key
	})

	var items []metav1.PartialObjectMetadata
	for _, obj := range objects {
		items = append(items, metav1.PartialObjectMetadata{ObjectMeta: metav1.ObjectMeta{
			Name: obj.Key, Namespace: obj.Namespace, UID: types.UID(obj.UID), ResourceVersion: obj.ResourceVersion, Labels: maps.Clone(obj.Labels), Annotations: maps.Clone(obj.Annotations),
		}})
	}

	middle := len(items) / 2
	metadataClient := &pagedMetadataClient{ResourceInterface: s.metadataClient.Resource(s.backend.gvr()).Namespace(testNamespace), pages: map[string]*metav1.PartialObjectMetadataList{
		"":     {ListMeta: metav1.ListMeta{Continue: "next"}, Items: items[:middle]},
		"next": {Items: items[middle:]},
	}}
	s.backend.metadataClient = metadataClient
	s.client.PrependReactor("list", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		opts := action.(k8stesting.ListActionImpl).GetListOptions()
		assert.EqualValues(t, kubeStoragePageSize, opts.Limit)

		page, next := heads[:1], "next"
		if opts.Continue != "" {
			require.Equal(t, "next", opts.Continue)

			page, next = heads[1:], ""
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

	return metadataClient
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

func summaryVersions(t *testing.T, summaries []RevisionSummary) []int {
	t.Helper()

	versions := make([]int, 0, len(summaries))
	for _, summary := range summaries {
		require.NoError(t, summary.DecodeErr)

		versions = append(versions, summary.Revision.Version)
	}

	return versions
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

var _ storageBackend = (*countingHistoryBackend)(nil)

type countingHistoryBackend struct {
	storageBackend

	lists int
}

func (b *countingHistoryBackend) listMetadata(ctx context.Context, namespace, name string, withAnnotations bool) ([]*storedObject, error) {
	b.lists++

	objects, err := b.storageBackend.listMetadata(ctx, namespace, name, withAnnotations)
	if err != nil {
		return nil, err
	}

	return objects, nil
}

func createTestRevision(ctx context.Context, t *testing.T, storage ReleaseStorager, rel helmrel.Accessor) error {
	t.Helper()

	history, err := BuildHistory(ctx, rel.Name(), storage)
	if err != nil {
		return err
	}

	if err := storage.Create(ctx, rel, ReleaseStorageHistoryOptions{snapshot: &history.snapshot}); err != nil {
		return fmt.Errorf("create test revision: %w", err)
	}

	return nil
}

func deleteTestRevision(ctx context.Context, t *testing.T, storage ReleaseStorager, name string, version int) error {
	t.Helper()

	history, err := BuildHistory(ctx, name, storage)
	if err != nil {
		return err
	}

	if err := storage.Delete(ctx, name, version, ReleaseStorageHistoryOptions{snapshot: &history.snapshot}); err != nil {
		return fmt.Errorf("delete test revision: %w", err)
	}

	return nil
}

func updateTestRevisionState(ctx context.Context, t *testing.T, storage ReleaseStorager, revision Revision, state RevisionState, opts UpdateRevisionStateOptions) error {
	t.Helper()

	history, err := BuildHistory(ctx, revision.Name, storage)
	if err != nil {
		return err
	}

	opts.snapshot = &history.snapshot
	if err := storage.UpdateRevisionState(ctx, revision, state, opts); err != nil {
		return fmt.Errorf("update test revision: %w", err)
	}

	return nil
}

func checkTestMutation(ctx context.Context, t *testing.T, storage ReleaseStorager, name string, opts CheckMutationOptions) (CheckMutationResult, error) {
	t.Helper()

	history, err := BuildHistory(ctx, name, storage)
	if err != nil {
		return CheckMutationResult{}, err
	}

	opts.snapshot = &history.snapshot

	result, err := storage.CheckMutation(ctx, name, opts)
	if err != nil {
		return result, fmt.Errorf("check test mutation: %w", err)
	}

	return result, nil
}

var _ ReleaseStorager = storageWithoutSnapshot{}

type storageWithoutSnapshot struct{ ReleaseStorager }

func (s storageWithoutSnapshot) Revisions(ctx context.Context, name string, opts ...ReleaseStorageHistoryOptions) ([]Revision, error) {
	revisions, err := s.ReleaseStorager.Revisions(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("read revisions: %w", err)
	}

	return revisions, nil
}

func getTestRelease(ctx context.Context, storage *releaseStorage, name string, version int) (helmrel.Accessor, error) {
	data, err := storage.LoadRevision(ctx, Revision{Name: name, Namespace: storage.namespace, Version: version}, LoadRevisionOptions{Resources: true, Config: true, Defaults: true, Archive: true})
	if err != nil {
		return nil, err
	}

	return FullRevisionAccessor(ctx, data)
}

func lastTestRelease(ctx context.Context, history *History) (helmrel.Accessor, bool, error) {
	data, found, err := history.LoadLastRevision(ctx, LoadRevisionOptions{Resources: true, Config: true, Defaults: true, Archive: true})
	if err != nil || !found {
		return nil, false, err
	}

	rel, err := FullRevisionAccessor(ctx, data)

	return rel, err == nil, err
}

func updateTestReleaseStatus(ctx context.Context, t *testing.T, storage ReleaseStorager, rel helmrel.Accessor) error {
	t.Helper()

	return updateTestRevisionState(ctx, t, storage, NewRevisionFromAccessor(rel), RevisionState{}, UpdateRevisionStateOptions{Release: rel})
}

func writeTestOrdinaryRelease(ctx context.Context, t *testing.T, storage *releaseStorage, rls *helmrelease.Release) error {
	t.Helper()

	obj, err := newStoredObject(storage.namespace, rls, storageLabelModifiedAt)
	require.NoError(t, err)

	return storage.updateOrdinaryRelease(ctx, rls, obj, nil, nil)
}

type storageWithoutContextValues struct{ ReleaseStorager }

func (s storageWithoutContextValues) Revisions(_ context.Context, name string, opts ...ReleaseStorageHistoryOptions) ([]Revision, error) {
	revisions, err := s.ReleaseStorager.Revisions(context.Background(), name, opts...)
	if err != nil {
		return nil, fmt.Errorf("read revisions: %w", err)
	}

	return revisions, nil
}

func (s storageWithoutContextValues) CheckMutation(_ context.Context, name string, opts CheckMutationOptions) (CheckMutationResult, error) {
	result, err := s.ReleaseStorager.CheckMutation(context.Background(), name, opts)
	if err != nil {
		return result, fmt.Errorf("check mutation: %w", err)
	}

	return result, nil
}

func (s storageWithoutContextValues) Create(_ context.Context, rel helmrel.Accessor, opts ...ReleaseStorageHistoryOptions) error {
	if err := s.ReleaseStorager.Create(context.Background(), rel, opts...); err != nil {
		return fmt.Errorf("create release: %w", err)
	}

	return nil
}

func (s storageWithoutContextValues) UpdateRevisionState(_ context.Context, revision Revision, state RevisionState, opts UpdateRevisionStateOptions) error {
	if err := s.ReleaseStorager.UpdateRevisionState(context.Background(), revision, state, opts); err != nil {
		return fmt.Errorf("update release state: %w", err)
	}

	return nil
}

type storageWithCreatePostWriteError struct{ ReleaseStorager }

func (s storageWithCreatePostWriteError) Create(ctx context.Context, rel helmrel.Accessor, opts ...ReleaseStorageHistoryOptions) error {
	if err := s.ReleaseStorager.Create(ctx, rel, opts...); err != nil {
		return fmt.Errorf("create release: %w", err)
	}

	return errors.New("post-write hook failed")
}

var _ http.RoundTripper = (*multipartCountingTransport)(nil)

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
	RepairRequests      int64         `json:"repairRequests"`
	RepairDuration      time.Duration `json:"repairDurationNs"`
	QPS                 int           `json:"qps"`
	Burst               int           `json:"burst"`
}
