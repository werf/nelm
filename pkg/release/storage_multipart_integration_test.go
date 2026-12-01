package release

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/metadata"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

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
	InnerBase64         bool          `json:"innerBase64"`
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

func TestMultipartKubernetesAPI(t *testing.T) {
	kubeconfig := os.Getenv("NELM_MULTIPART_KUBECONFIG")
	if kubeconfig == "" {
		t.Skip("NELM_MULTIPART_KUBECONFIG is not set")
	}

	config, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	require.NoError(t, err)

	config.QPS, config.Burst = 1000, 2000
	requests := &atomic.Int64{}
	config.WrapTransport = func(next http.RoundTripper) http.RoundTripper {
		return &multipartCountingTransport{next: next, requests: requests}
	}
	client, err := kubernetes.NewForConfig(config)
	require.NoError(t, err)
	metaClient, err := metadata.NewForConfig(config)
	require.NoError(t, err)

	ctx := context.Background()
	namespace, err := client.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{GenerateName: "nelm-multipart-test-"},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, client.CoreV1().Namespaces().Delete(ctx, namespace.Name, metav1.DeleteOptions{}))
	})

	var measurements []multipartMeasurement
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			backend := newKubeStorageBackend(kind, client, metaClient)
			exact := &storedObject{
				Namespace: namespace.Name,
				Key:       "size-boundary",
				DataKey:   multipartChunkKey,
				Binary:    true,
				Body:      make([]byte, multipartObjectLimit),
			}
			require.NoError(t, backend.create(ctx, exact))
			require.NoError(t, backend.deleteMultipartObject(ctx, exact))
			oversized := *exact
			oversized.Key, oversized.UID, oversized.ResourceVersion, oversized.Body = "oversized", "", "", make([]byte, multipartObjectLimit+1)
			require.Error(t, backend.create(ctx, &oversized), "the real API must reject data exceeding 1 MiB")

			for _, corpus := range []string{"config", "resources", "archive"} {
				for _, innerBase64 := range []bool{false, true} {
					for sample := range 5 {
						t.Run(fmt.Sprintf("%s/base64=%t/sample=%d", corpus, innerBase64, sample), func(t *testing.T) {
							backend.multipartBase64 = innerBase64
							storage := newReleaseStorage(namespace.Name, backend, 0)
							rls := multipartTestRelease(t, 1)
							rls.Namespace = namespace.Name

							payload := rls.Config["large"].(string)
							switch corpus {
							case "resources":
								rls.Manifest = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: app\ndata:\n  payload: " + payload + "\n"
								rls.Config = nil
							case "archive":
								rls.Chart.Files = []*chartcommon.File{{Name: "large.bin", Data: []byte(payload)}}
								rls.Config = nil
							}

							accessor := multipartTestAccessor(t, rls)

							requests.Store(0)

							start := time.Now()

							require.NoError(t, createTestRevision(ctx, t, storage, accessor))

							measurement := multipartMeasurement{
								Backend:       string(kind),
								Burst:         config.Burst,
								Corpus:        corpus,
								InnerBase64:   innerBase64,
								QPS:           int(config.QPS),
								Sample:        sample,
								WriteDuration: time.Since(start),
								WriteRequests: requests.Load(),
							}
							if kind == kubeStorageKindSecret {
								objects, err := client.CoreV1().Secrets(namespace.Name).List(ctx, metav1.ListOptions{
									LabelSelector: "name=" + rls.Name + ",owner in (helm,nelm)",
								})
								require.NoError(t, err)

								measurement.Objects = len(objects.Items)
								for _, object := range objects.Items {
									size := 0
									for _, value := range object.Data {
										size += len(value)
									}

									assert.LessOrEqual(t, size, multipartObjectLimit)
									measurement.StoredBytes += size
								}
							} else {
								objects, err := client.CoreV1().ConfigMaps(namespace.Name).List(ctx, metav1.ListOptions{
									LabelSelector: "name=" + rls.Name + ",owner in (helm,nelm)",
								})
								require.NoError(t, err)

								measurement.Objects = len(objects.Items)
								for _, object := range objects.Items {
									size := 0
									for _, value := range object.Data {
										size += len(value)
									}

									for _, value := range object.BinaryData {
										size += len(value)
									}

									assert.LessOrEqual(t, size, multipartObjectLimit)
									measurement.StoredBytes += size
								}
							}

							requests.Store(0)

							start = time.Now()
							loaded, err := storage.GetRelease(ctx, rls.Name, 1)
							require.NoError(t, err)
							assert.Equal(t, rls.Config, loaded.Config())
							assert.Equal(t, rls.Manifest, loaded.Manifest())

							measurement.FullReadDuration, measurement.FullReadRequests = time.Since(start), requests.Load()
							requests.Store(0)

							start = time.Now()
							revision := Revision{Name: rls.Name, Namespace: namespace.Name, Version: 1}
							projection, err := storage.LoadRevision(ctx, revision, LoadRevisionOptions{Resources: true})
							require.NoError(t, err)
							assert.Equal(t, rls.Manifest, projection.Resources.Manifest)

							measurement.PartialReadDuration, measurement.PartialReadRequests = time.Since(start), requests.Load()
							requests.Store(0)

							start = time.Now()
							state := projection.State
							state.Status = helmreleasecommon.StatusFailed
							require.NoError(t, updateTestRevisionState(ctx, t, storage, revision, state, UpdateRevisionStateOptions{}))

							measurement.StateWriteDuration, measurement.StateWriteRequests = time.Since(start), requests.Load()
							obj, stored, err := backend.readMultipartState(ctx, revision)
							require.NoError(t, err)
							head, err := backend.get(ctx, namespace.Name, storageKey(rls.Name, 1))
							require.NoError(t, err)
							require.NoError(t, backend.deleteMultipartObject(ctx, head))
							requests.Store(0)

							start = time.Now()

							_, err = backend.syncMultipartStub(ctx, stored, obj)
							require.NoError(t, err)

							measurement.RepairDuration, measurement.RepairRequests = time.Since(start), requests.Load()

							stale := *obj

							_, err = backend.changeMultipartState(ctx, obj, stored)
							require.NoError(t, err)

							stale.Body = append(stale.Body, '\n')
							require.True(t, apierrors.IsConflict(backend.update(ctx, &stale)), "real API must reject a stale CAS")
							requests.Store(0)

							start = time.Now()

							require.NoError(t, deleteTestRevision(ctx, t, storage, rls.Name, 1))

							measurement.DeleteDuration, measurement.DeleteRequests = time.Since(start), requests.Load()
							_, err = backend.get(ctx, namespace.Name, multipartStateName(rls.Name, 1))
							require.ErrorIs(t, err, ErrReleaseNotFound)
							parts, err := backend.snapshotMultipartParts(ctx, namespace.Name, stored.Name, stored.Revision, nil, nil)
							require.NoError(t, err)
							assert.Empty(t, parts)

							measurements = append(measurements, measurement)
						})
					}
				}
			}
		})
	}

	data, err := json.MarshalIndent(measurements, "", "  ")
	require.NoError(t, err)

	if report := os.Getenv("NELM_MULTIPART_REPORT"); report != "" {
		reportRoot, err := os.OpenRoot(filepath.Dir(report))
		require.NoError(t, err)
		require.NoError(t, reportRoot.WriteFile(filepath.Base(report), data, 0o600))
		require.NoError(t, reportRoot.Close())
	}

	t.Log(string(data))
}

func TestMultipartKubernetesReadOnly(t *testing.T) {
	kubeconfig := os.Getenv("NELM_MULTIPART_KUBECONFIG")
	if kubeconfig == "" {
		t.Skip("NELM_MULTIPART_KUBECONFIG is not set")
	}

	ctx := context.Background()
	config, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	require.NoError(t, err)
	client, err := kubernetes.NewForConfig(config)
	require.NoError(t, err)
	metaClient, err := metadata.NewForConfig(config)
	require.NoError(t, err)
	ns, err := client.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{GenerateName: "nelm-multipart-reader-"},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.CoreV1().Namespaces().Delete(ctx, ns.Name, metav1.DeleteOptions{})) })

	_, err = client.RbacV1().Roles(ns.Name).Create(ctx, &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Name: "reader"},
		Rules: []rbacv1.PolicyRule{
			{
				APIGroups: []string{""},
				Resources: []string{"secrets", "configmaps"},
				Verbs:     []string{"get", "list"},
			},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = client.RbacV1().RoleBindings(ns.Name).Create(ctx, &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "reader"},
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "Role",
			Name:     "reader",
		},
		Subjects: []rbacv1.Subject{
			{
				APIGroup: rbacv1.GroupName,
				Kind:     "User",
				Name:     ns.Name,
			},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	readerConfig := rest.CopyConfig(config)
	readerConfig.Impersonate = rest.ImpersonationConfig{UserName: ns.Name, Groups: []string{"system:authenticated"}}
	readerClient, err := kubernetes.NewForConfig(readerConfig)
	require.NoError(t, err)
	readerMetadata, err := metadata.NewForConfig(readerConfig)
	require.NoError(t, err)

	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			backend := newKubeStorageBackend(kind, client, metaClient)
			storage := newReleaseStorage(ns.Name, backend, 0)
			rls := multipartTestRelease(t, 1)
			rls.Namespace = ns.Name
			require.NoError(t, createTestRevision(ctx, t, storage, multipartTestAccessor(t, rls)))
			revision := Revision{Name: rls.Name, Namespace: ns.Name, Version: 1}
			before, _, err := backend.readMultipartState(ctx, revision)
			require.NoError(t, err)
			head, err := backend.get(ctx, ns.Name, storageKey(rls.Name, 1))
			require.NoError(t, err)
			release, err := decodeStoredObject(head)
			require.NoError(t, err)

			release.Info.Status = helmreleasecommon.StatusUninstalling
			head.Body, err = encodeRelease(release)
			require.NoError(t, err)

			head.Labels[storageLabelStatus] = helmreleasecommon.StatusUninstalling.String()
			require.NoError(t, backend.update(ctx, head))

			readerBackend := newKubeStorageBackend(kind, readerClient, readerMetadata)
			readerStorage := newReleaseStorage(ns.Name, readerBackend, 0)
			loaded, err := readerStorage.GetRelease(ctx, rls.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, rls.Config, loaded.Config())
			assert.Equal(t, helmreleasecommon.StatusDeployed.String(), loaded.Status())

			summaries, err := readerStorage.ListRevisionSummaries(ctx, rls.Name, ListRevisionSummariesOptions{})
			require.NoError(t, err)
			require.Len(t, summaries, 1)
			assert.Equal(t, helmreleasecommon.StatusDeployed.String(), summaries[0].Revision.Status)

			latest, err := readerStorage.ListLatestSummaries(ctx, ListLatestSummariesOptions{LabelSelector: "status=deployed"})
			require.NoError(t, err)
			require.Len(t, latest, 1)

			denied := &storedObject{Namespace: ns.Name, Key: "forbidden-write", DataKey: multipartChunkKey, Body: []byte("x")}
			require.True(t, apierrors.IsForbidden(readerBackend.create(ctx, denied)))
			after, _, err := backend.readMultipartState(ctx, revision)
			require.NoError(t, err)
			assert.Equal(t, before.ResourceVersion, after.ResourceVersion)
			require.NoError(t, deleteTestRevision(ctx, t, storage, rls.Name, 1))
		})
	}
}
