package release

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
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

							require.NoError(t, storage.Create(ctx, accessor))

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
							projection, err := storage.LoadRevisionData(ctx, revision, LoadRevisionDataOptions{Resources: true})
							require.NoError(t, err)
							assert.Equal(t, rls.Manifest, projection.Resources.Manifest)

							measurement.PartialReadDuration, measurement.PartialReadRequests = time.Since(start), requests.Load()
							requests.Store(0)

							start = time.Now()
							state := projection.State
							state.Status = helmreleasecommon.StatusFailed
							require.NoError(t, storage.UpdateRevisionState(ctx, revision, state))

							measurement.StateWriteDuration, measurement.StateWriteRequests = time.Since(start), requests.Load()
							obj, stored, err := backend.readMultipartState(ctx, revision)
							require.NoError(t, err)
							head, err := backend.get(ctx, namespace.Name, storageKey(rls.Name, 1))
							require.NoError(t, err)
							require.NoError(t, backend.deleteMultipartObject(ctx, head))
							requests.Store(0)

							start = time.Now()

							require.NoError(t, backend.syncMultipartStub(ctx, stored, obj))

							measurement.RepairDuration, measurement.RepairRequests = time.Since(start), requests.Load()

							stale := *obj

							require.NoError(t, backend.collectMultipartGarbage(ctx, revision))

							stale.Body = append(stale.Body, '\n')
							require.True(t, apierrors.IsConflict(backend.update(ctx, &stale)), "real API must reject a stale CAS")
							requests.Store(0)

							start = time.Now()

							require.NoError(t, storage.Delete(ctx, rls.Name, 1))

							measurement.DeleteDuration, measurement.DeleteRequests = time.Since(start), requests.Load()
							_, err = backend.get(ctx, namespace.Name, multipartStateName(rls.Name, 1))
							require.ErrorIs(t, err, ErrReleaseNotFound)
							parts, err := backend.snapshotMultipartParts(ctx, stored, namespace.Name)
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

func TestMultipartKubernetesPublicationFaults(t *testing.T) {
	kubeconfig := os.Getenv("NELM_MULTIPART_KUBECONFIG")
	if kubeconfig == "" {
		t.Skip("NELM_MULTIPART_KUBECONFIG is not set")
	}

	config, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	require.NoError(t, err)
	actualClient, err := kubernetes.NewForConfig(config)
	require.NoError(t, err)
	actualMetadata, err := metadata.NewForConfig(config)
	require.NoError(t, err)

	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, fault := range []string{"reservation response", "publication response", "delayed publication", "delayed head", "head finalization response", "delayed head finalization", "late finalization during delete"} {
			t.Run(string(kind)+"/"+fault, func(t *testing.T) {
				namespace, err := actualClient.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{
					ObjectMeta: metav1.ObjectMeta{GenerateName: "nelm-multipart-fault-"},
				}, metav1.CreateOptions{})
				require.NoError(t, err)
				t.Cleanup(func() {
					require.NoError(t, actualClient.CoreV1().Namespaces().Delete(ctx, namespace.Name, metav1.DeleteOptions{}))
				})

				target, err := url.Parse(config.Host)
				require.NoError(t, err)

				proxy := &httputil.ReverseProxy{Rewrite: func(request *httputil.ProxyRequest) { request.SetURL(target) }}
				proxy.Transport, err = rest.TransportFor(config)
				require.NoError(t, err)

				var (
					dropped  atomic.Bool
					replayed atomic.Bool
				)

				pending := make(chan runtime.Object, 1)
				proxy.ModifyResponse = func(response *http.Response) error {
					phase := response.Request.Header.Get("X-Test-Nelm-Phase")
					match := fault == "reservation response" && response.Request.Method == http.MethodPost && phase == multipartPhasePreparing

					match = match || fault == "publication response" && response.Request.Method == http.MethodPut && phase == multipartPhasePublished

					match = match || fault == "head finalization response" && response.Request.Header.Get("X-Test-Nelm-Head") == "finalize"
					if match && response.StatusCode >= 200 && response.StatusCode < 300 && dropped.CompareAndSwap(false, true) {
						if err := response.Body.Close(); err != nil {
							return fmt.Errorf("close committed response: %w", err)
						}

						return errors.New("committed API response was lost")
					}

					return nil
				}
				unavailable := func(writer http.ResponseWriter) {
					writer.Header().Set("Content-Type", "application/json")
					writer.WriteHeader(http.StatusGatewayTimeout)

					if err := json.NewEncoder(writer).Encode(&metav1.Status{
						TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
						Status:   "Failure",
						Code:     http.StatusGatewayTimeout,
						Reason:   metav1.StatusReasonServerTimeout,
						Message:  "injected unknown write outcome",
					}); err != nil {
						t.Error(err)
					}
				}
				proxy.ErrorHandler = func(writer http.ResponseWriter, request *http.Request, err error) { unavailable(writer) }
				server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					if fault == "late finalization during delete" && request.Method == http.MethodDelete && strings.Contains(request.URL.Path, "/sh.helm.release.") && replayed.CompareAndSwap(false, true) {
						delayed := <-pending
						switch object := delayed.(type) {
						case *corev1.Secret:
							_, err := actualClient.CoreV1().Secrets(namespace.Name).Update(ctx, object, metav1.UpdateOptions{})
							if !assert.NoError(t, err) {
								unavailable(writer)

								return
							}
						case *corev1.ConfigMap:
							_, err := actualClient.CoreV1().ConfigMaps(namespace.Name).Update(ctx, object, metav1.UpdateOptions{})
							if !assert.NoError(t, err) {
								unavailable(writer)

								return
							}
						}
					}

					if request.Method == http.MethodPost || request.Method == http.MethodPut {
						body, err := io.ReadAll(request.Body)
						if err != nil {
							http.Error(writer, err.Error(), http.StatusBadRequest)

							return
						}

						request.Body = io.NopCloser(bytes.NewReader(body))

						object, _, err := scheme.Codecs.UniversalDeserializer().Decode(body, nil, nil)
						if err != nil {
							http.Error(writer, err.Error(), http.StatusBadRequest)

							return
						}

						var (
							stateBody []byte
							headBody  bool
						)
						switch stored := object.(type) {
						case *corev1.Secret:
							stateBody = stored.Data[multipartStateKey]
							headBody = len(stored.Data[kubeStorageDataKey]) > 0
						case *corev1.ConfigMap:
							stateBody = []byte(stored.Data[multipartStateKey])
							headBody = stored.Data[kubeStorageDataKey] != ""
						}

						if headBody && request.Method == http.MethodPut {
							request.Header.Set("X-Test-Nelm-Head", "finalize")

							if fault == "delayed head finalization" || fault == "late finalization during delete" {
								select {
								case pending <- object:
								default:
								}

								unavailable(writer)

								return
							}
						}

						if fault == "delayed head" && request.Method == http.MethodPost && headBody {
							select {
							case pending <- object:
							default:
							}

							unavailable(writer)

							return
						}

						if len(stateBody) > 0 {
							var state multipartState
							if err := json.Unmarshal(stateBody, &state); err != nil {
								http.Error(writer, err.Error(), http.StatusBadRequest)

								return
							}

							request.Header.Set("X-Test-Nelm-Phase", state.Phase)

							if fault == "late finalization during delete" && replayed.Load() && state.Deleting && state.Deletion.Target != nil {
								unavailable(writer)

								return
							}

							if fault == "delayed publication" && request.Method == http.MethodPut && state.Phase == multipartPhasePublished {
								select {
								case pending <- object:
								default:
								}

								unavailable(writer)

								return
							}
						}
					}

					proxy.ServeHTTP(writer, request)
				}))
				t.Cleanup(server.Close)
				proxyConfig := &rest.Config{Host: server.URL, QPS: 1000, Burst: 2000}
				client, err := kubernetes.NewForConfig(proxyConfig)
				require.NoError(t, err)
				metadataClient, err := metadata.NewForConfig(proxyConfig)
				require.NoError(t, err)

				backend := newKubeStorageBackend(kind, client, metadataClient)
				storage := newReleaseStorage(namespace.Name, backend, 0)
				rls := multipartTestRelease(t, 1)
				rls.Namespace = namespace.Name
				createErr := storage.Create(ctx, multipartTestAccessor(t, rls))
				directBackend := newKubeStorageBackend(kind, actualClient, actualMetadata)
				restarted := newReleaseStorage(namespace.Name, directBackend, 0)

				revision := Revision{Name: rls.Name, Namespace: namespace.Name, Version: 1}
				switch fault {
				case "late finalization during delete":
					require.ErrorContains(t, createErr, "projection is incomplete")
					require.ErrorContains(t, storage.Delete(ctx, rls.Name, 1), "checkpoint")
					require.True(t, replayed.Load())

					_, checkpoint, err := directBackend.readMultipartState(ctx, revision)
					require.NoError(t, err)
					require.NotNil(t, checkpoint.Deletion.Target)

					head, err := directBackend.get(ctx, namespace.Name, storageKey(rls.Name, 1))
					require.NoError(t, err)
					assert.Equal(t, checkpoint.Deletion.Target.UID, head.UID)
					assert.NotEqual(t, checkpoint.Deletion.Target.ResourceVersion, head.ResourceVersion)

					_, err = restarted.RecoverRelease(ctx, rls.Name, RecoverReleaseOptions{})
					require.NoError(t, err)
					_, err = directBackend.get(ctx, namespace.Name, multipartStateName(rls.Name, 1))
					require.ErrorIs(t, err, ErrReleaseNotFound)

					return
				case "delayed head finalization":
					require.ErrorContains(t, createErr, "projection is incomplete")

					head, err := directBackend.get(ctx, namespace.Name, storageKey(rls.Name, 1))
					require.NoError(t, err)
					release, err := decodeStoredObject(head)
					require.NoError(t, err)
					origin, err := multipartStubOrigin(release)
					require.NoError(t, err)
					require.True(t, origin.Reservation)
					require.NoError(t, directBackend.deleteMultipartObject(ctx, head))

					replacement := newTestReleaseWithStatus(rls.Name, 1, helmreleasecommon.StatusDeployed)
					replacement.Namespace = namespace.Name
					replacementObject, err := newStoredObject(namespace.Name, replacement, storageLabelCreatedAt)
					require.NoError(t, err)
					require.NoError(t, directBackend.create(ctx, replacementObject))

					delayed := <-pending
					switch object := delayed.(type) {
					case *corev1.Secret:
						_, err = actualClient.CoreV1().Secrets(namespace.Name).Update(ctx, object, metav1.UpdateOptions{})
					case *corev1.ConfigMap:
						_, err = actualClient.CoreV1().ConfigMaps(namespace.Name).Update(ctx, object, metav1.UpdateOptions{})
					}

					require.True(t, apierrors.IsConflict(err))
					_, err = restarted.RecoverRelease(ctx, rls.Name, RecoverReleaseOptions{})
					require.ErrorContains(t, err, "conflicting real Helm release")
					preserved, err := directBackend.get(ctx, namespace.Name, replacementObject.Key)
					require.NoError(t, err)
					assert.Equal(t, replacementObject.UID, preserved.UID)

					loaded, err := restarted.GetRelease(ctx, rls.Name, 1)
					require.NoError(t, err)
					assert.Equal(t, rls.Config, loaded.Config())

					return
				case "delayed head":
					require.ErrorContains(t, createErr, "projection is incomplete")

					_, err := restarted.RecoverRelease(ctx, rls.Name, RecoverReleaseOptions{})
					require.NoError(t, err)
					require.NoError(t, restarted.Delete(ctx, rls.Name, 1))

					var delayed runtime.Object
					select {
					case delayed = <-pending:
					default:
						t.Fatal("head creation was not captured")
					}

					switch object := delayed.(type) {
					case *corev1.Secret:
						_, err = actualClient.CoreV1().Secrets(namespace.Name).Create(ctx, object, metav1.CreateOptions{})
					case *corev1.ConfigMap:
						_, err = actualClient.CoreV1().ConfigMaps(namespace.Name).Create(ctx, object, metav1.CreateOptions{})
					}

					require.NoError(t, err)
					late, err := directBackend.get(ctx, namespace.Name, storageKey(rls.Name, 1))
					require.NoError(t, err)
					lateRelease, err := decodeStoredObject(late)
					require.NoError(t, err)
					origin, err := multipartStubOrigin(lateRelease)
					require.NoError(t, err)
					require.True(t, origin.Reservation)

					_, err = restarted.GetRelease(ctx, rls.Name, 1)
					require.ErrorIs(t, err, ErrRevisionUnpublished)
					summaries, err := restarted.ListRevisionSummaries(ctx, rls.Name, ListRevisionSummariesOptions{})
					require.NoError(t, err)
					require.Len(t, summaries, 1)
					assert.True(t, summaries[0].Revision.PayloadAbsent)

					maximum, err := restarted.RecoverRelease(ctx, rls.Name, RecoverReleaseOptions{})
					require.NoError(t, err)
					assert.Equal(t, 1, maximum)
					rls.Version = maximum + 1
					require.NoError(t, restarted.Create(ctx, multipartTestAccessor(t, rls)))
					loaded, err := restarted.GetRelease(ctx, rls.Name, rls.Version)
					require.NoError(t, err)
					assert.Equal(t, rls.Config, loaded.Config())
					require.NoError(t, restarted.Delete(ctx, rls.Name, rls.Version))
					t.Log("late reservation is classified as unfinished and native mutation continues automatically")

					return
				case "delayed publication":
					require.Error(t, createErr)

					_, preparing, err := directBackend.readMultipartState(ctx, revision)
					require.NoError(t, err)
					assert.Equal(t, multipartPhasePreparing, preparing.Phase)

					maximum, err := restarted.RecoverRelease(ctx, rls.Name, RecoverReleaseOptions{})
					require.NoError(t, err)
					assert.Equal(t, 1, maximum)

					var delayed runtime.Object
					select {
					case delayed = <-pending:
					default:
						t.Fatal("publication was not captured")
					}

					switch object := delayed.(type) {
					case *corev1.Secret:
						_, err = actualClient.CoreV1().Secrets(namespace.Name).Update(ctx, object, metav1.UpdateOptions{})
					case *corev1.ConfigMap:
						_, err = actualClient.CoreV1().ConfigMaps(namespace.Name).Update(ctx, object, metav1.UpdateOptions{})
					}

					require.True(t, apierrors.IsConflict(err), "late real API publication must lose to the confirmed fence")
					_, aborted, err := directBackend.readMultipartState(ctx, revision)
					require.NoError(t, err)
					assert.Equal(t, multipartPhaseAborted, aborted.Phase)
					parts, err := directBackend.snapshotMultipartParts(ctx, aborted, namespace.Name)
					require.NoError(t, err)
					assert.Empty(t, parts)
				default:
					require.NoError(t, createErr)
					assert.True(t, dropped.Load())

					rel, err := restarted.GetRelease(ctx, rls.Name, 1)
					require.NoError(t, err)
					assert.Equal(t, rls.Config, rel.Config())
				}

				require.NoError(t, restarted.Delete(ctx, rls.Name, 1))
			})
		}
	}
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
			require.NoError(t, storage.Create(ctx, multipartTestAccessor(t, rls)))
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
			require.NoError(t, storage.Delete(ctx, rls.Name, 1))
		})
	}
}
