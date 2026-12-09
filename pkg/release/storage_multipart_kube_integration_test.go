package release

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/metadata"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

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

			t.Run("retry promotion after quota", func(t *testing.T) {
				testMultipartQuotaRetry(t, backend, namespace.Name)
			})

			for _, order := range []string{"commit-first", "during-cleanup", "after-cleanup"} {
				t.Run(order, func(t *testing.T) {
					testMultipartCommitOrder(t, config, kubeconfig, namespace.Name, backend, order)
				})
			}

			for _, corpus := range []string{"config", "resources", "archive"} {
				for sample := range 5 {
					t.Run(fmt.Sprintf("%s/sample=%d", corpus, sample), func(t *testing.T) {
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
						loaded, err := getTestRelease(ctx, storage, rls.Name, 1)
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
						require.NoError(t, updateTestRevisionState(ctx, t, storage, revision, state, updateRevisionStateOptions{}))

						measurement.StateWriteDuration, measurement.StateWriteRequests = time.Since(start), requests.Load()
						obj, stored, err := backend.readMultipartState(ctx, revision)
						require.NoError(t, err)
						require.Equal(t, helmreleasecommon.StatusFailed, stored.Info.Status)

						stale, err := newMultipartStub(stored, obj, "")
						require.NoError(t, err)

						stale.kubeMeta, stale.UID, stale.ResourceVersion = obj.kubeMeta, obj.UID, obj.ResourceVersion
						state.Status = helmreleasecommon.StatusSuperseded
						require.NoError(t, updateTestRevisionState(ctx, t, storage, revision, state, updateRevisionStateOptions{}))
						require.True(t, apierrors.IsConflict(backend.writeMultipartObject(ctx, stale, false)), "real API must reject a stale CAS")
						requests.Store(0)

						start = time.Now()

						require.NoError(t, deleteTestRevision(ctx, t, storage, rls.Name, 1))

						measurement.DeleteDuration, measurement.DeleteRequests = time.Since(start), requests.Load()
						_, err = backend.get(ctx, namespace.Name, storageKey(rls.Name, 1))
						require.ErrorIs(t, err, ErrReleaseNotFound)
						parts, err := backend.multipartMetadata(ctx, namespace.Name, stored.Name, stored.Revision)
						require.NoError(t, err)
						assert.Empty(t, parts)

						measurements = append(measurements, measurement)
					})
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
			head, err := backend.get(ctx, ns.Name, storageKey(rls.Name, 1))
			require.NoError(t, err)
			release, err := decodeStoredObject(head)
			require.NoError(t, err)

			release.Info.Status = helmreleasecommon.StatusUninstalling
			head.Body, err = encodeRelease(release)
			require.NoError(t, err)

			head.Labels[storageLabelStatus] = helmreleasecommon.StatusUninstalling.String()
			require.NoError(t, backend.update(ctx, head))
			before, _, err := backend.readMultipartState(ctx, revision)
			require.NoError(t, err)

			readerBackend := newKubeStorageBackend(kind, readerClient, readerMetadata)
			readerStorage := newReleaseStorage(ns.Name, readerBackend, 0)
			loaded, err := getTestRelease(ctx, readerStorage, rls.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, rls.Config, loaded.Config())
			assert.Equal(t, helmreleasecommon.StatusUninstalling.String(), loaded.Status())

			summaries, err := readerStorage.ListRevisionSummaries(ctx, rls.Name, ListRevisionSummariesOptions{})
			require.NoError(t, err)
			require.Len(t, summaries, 1)
			assert.Equal(t, helmreleasecommon.StatusUninstalling.String(), summaries[0].Revision.Status)

			latest, err := readerStorage.ListLatestSummaries(ctx, ListLatestSummariesOptions{LabelSelector: "status=uninstalling"})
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

func TestMultipartKubernetesUpdateLabelsConflict(t *testing.T) {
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
		ObjectMeta: metav1.ObjectMeta{GenerateName: "nelm-multipart-labels-"},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.CoreV1().Namespaces().Delete(ctx, ns.Name, metav1.DeleteOptions{})) })

	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, multipart := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/multipart=%t", kind, multipart), func(t *testing.T) {
				backend := newKubeStorageBackend(kind, client, metaClient)

				rls := newTestReleaseWithStatus("ordinary-"+string(kind), 1, helmreleasecommon.StatusDeployed)
				if multipart {
					rls = multipartTestRelease(t, 1)
					rls.Name = "multipart-" + string(kind)
				}

				rls.Namespace = ns.Name
				require.NoError(t, createTestRevision(ctx, t, newReleaseStorage(ns.Name, backend, 0), multipartTestAccessor(t, rls)))
				key := storageKey(rls.Name, 1)
				before, err := backend.get(ctx, ns.Name, key)
				require.NoError(t, err)
				require.Equal(t, multipart, before.Labels[multipartRoleLabel] == multipartHeadRole)

				partVersions := func() map[string]string {
					parts, err := backend.multipartMetadata(ctx, ns.Name, rls.Name, 1)
					require.NoError(t, err)

					return lo.SliceToMap(parts, func(part *storedObject) (string, string) { return part.Key, part.UID + "/" + part.ResourceVersion })
				}
				partsBefore := partVersions()
				require.Equal(t, multipart, len(partsBefore) > 0)

				var (
					method, contentType, concurrentResourceVersion string
					body                                           []byte
				)

				injected := rest.CopyConfig(config)
				injected.Wrap(func(next http.RoundTripper) http.RoundTripper {
					return multipartTestTransport(func(req *http.Request) (*http.Response, error) {
						if path.Base(req.URL.Path) == key && (req.Method == http.MethodPatch || req.Method == http.MethodPut) && method == "" {
							data, readErr := io.ReadAll(req.Body)
							require.NoError(t, readErr)
							require.NoError(t, req.Body.Close())

							method, contentType, body = req.Method, req.Header.Get("Content-Type"), data

							req.Body = io.NopCloser(bytes.NewReader(body))
							concurrent, err := metaClient.Resource(backend.gvr()).Namespace(ns.Name).Patch(ctx, key, types.MergePatchType,
								[]byte(`{"metadata":{"labels":{"concurrent-writer":"1"}}}`), metav1.PatchOptions{})
							require.NoError(t, err)

							concurrentResourceVersion = concurrent.ResourceVersion
						}

						response, err := next.RoundTrip(req)
						if err != nil {
							return nil, fmt.Errorf("submit Kubernetes request: %w", err)
						}

						return response, nil
					})
				})
				injectedClient, err := kubernetes.NewForConfig(injected)
				require.NoError(t, err)
				injectedMetadata, err := metadata.NewForConfig(injected)
				require.NoError(t, err)

				storage := newReleaseStorage(ns.Name, newKubeStorageBackend(kind, injectedClient, injectedMetadata), 0)

				err = storage.UpdateLabels(ctx, rls.Name, 1, map[string]string{"team": "a"})
				require.True(t, apierrors.IsConflict(err), "%v", err)
				require.Equal(t, http.MethodPatch, method)
				assert.Equal(t, string(types.MergePatchType), contentType)

				var patch map[string]any
				require.NoError(t, json.Unmarshal(body, &patch))
				assert.Equal(t, map[string]any{
					"metadata": map[string]any{
						"labels":          map[string]any{"team": "a"},
						"resourceVersion": before.ResourceVersion,
					},
				}, patch)

				after, err := backend.get(ctx, ns.Name, key)
				require.NoError(t, err)
				assert.Equal(t, concurrentResourceVersion, after.ResourceVersion)
				assert.Equal(t, "1", after.Labels["concurrent-writer"])
				assert.NotContains(t, after.Labels, "team")
				assert.Equal(t, before.Labels[storageLabelModifiedAt], after.Labels[storageLabelModifiedAt])
				assert.Equal(t, before.Body, after.Body)
				assert.Equal(t, before.Annotations, after.Annotations)

				require.NoError(t, storage.UpdateLabels(ctx, rls.Name, 1, map[string]string{"team": "a"}))
				updated, err := backend.get(ctx, ns.Name, key)
				require.NoError(t, err)
				assert.Equal(t, "1", updated.Labels["concurrent-writer"])
				assert.Equal(t, "a", updated.Labels["team"])
				assert.Equal(t, before.Labels[storageLabelModifiedAt], updated.Labels[storageLabelModifiedAt])
				assert.Equal(t, before.Body, updated.Body)

				assert.Equal(t, partsBefore, partVersions())

				loaded, err := getTestRelease(ctx, storage, rls.Name, 1)
				require.NoError(t, err)
				assert.Equal(t, rls.Config, loaded.Config())
				assert.Equal(t, rls.Manifest, loaded.Manifest())
			})
		}
	}
}
