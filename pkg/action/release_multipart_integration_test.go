package action

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/werf/logboek"
	"github.com/werf/nelm/v2/pkg/common"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/kube"
	"github.com/werf/nelm/v2/pkg/release"
)

func TestMultipartProxyAuthentication(t *testing.T) {
	forwarded := 0

	credential := cryptorand.Text()

	handler := authenticatedMultipartProxy(credential, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded++

		assert.Empty(t, r.Header.Values("Authorization"))
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, token := range []string{"", "wrong", credential} {
		r := httptest.NewRequest(http.MethodGet, "/version", nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}

		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)

		if token == credential {
			require.Equal(t, http.StatusNoContent, w.Code)
		} else {
			require.Equal(t, http.StatusUnauthorized, w.Code)
		}
	}

	require.Equal(t, 1, forwarded)
}

func TestMultipartRollbackAfterOrdinaryHelmRevisionsKubernetesAPI(t *testing.T) {
	kubeconfig := os.Getenv("NELM_MULTIPART_KUBECONFIG")
	if kubeconfig == "" {
		t.Skip("NELM_MULTIPART_KUBECONFIG is not set")
	}

	config, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	require.NoError(t, err)
	client, err := kubernetes.NewForConfig(config)
	require.NoError(t, err)

	ctx := context.Background()
	for _, backend := range []string{"secret", "configmap"} {
		for _, sourceHead := range []string{"linked", "missing", "ordinary", "incomplete"} {
			t.Run(backend+"/"+sourceHead, func(t *testing.T) {
				namespace, err := client.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "nelm-multipart-rollback-"}}, metav1.CreateOptions{})
				require.NoError(t, err)
				t.Cleanup(func() {
					require.NoError(t, client.CoreV1().Namespaces().Delete(ctx, namespace.Name, metav1.DeleteOptions{}))
				})

				connection := common.KubeConnectionOptions{KubeConfigPaths: []string{kubeconfig}}
				chart := t.TempDir()
				require.NoError(t, os.WriteFile(filepath.Join(chart, "Chart.yaml"), []byte("apiVersion: v2\nname: app\nversion: 0.1.0\n"), 0o600))

				payload := make([]byte, 1600000)
				_, err = rand.NewChaCha8([32]byte{42}).Read(payload)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(chart, "payload.bin"), payload, 0o600))
				actionCtx := logboek.NewContext(t.Context(), logboek.NewLogger(io.Discard, io.Discard))
				installOptions := ReleaseInstallOptions{Chart: chart, KubeConnectionOptions: connection, TrackingOptions: common.TrackingOptions{NoProgressTablePrint: true}, NoCreateNamespace: true, NoShowNotes: true, ReleaseInstallRuntimeOptions: common.ReleaseInstallRuntimeOptions{ReleaseStorageDriver: backend}, TempDirPath: t.TempDir()}
				installOptions.ValuesSet = []string{"variant=multipart", "exact=9007199254740993"}
				_, err = ReleaseInstall(actionCtx, "probe", namespace.Name, installOptions)
				require.NoError(t, err)
				kc, err := kube.NewKubeConfig(ctx, kube.KubeConfigOptions{KubeConnectionOptions: connection, KubeContextNamespace: namespace.Name})
				require.NoError(t, err)
				factory, err := kube.NewClientFactory(ctx, kc)
				require.NoError(t, err)
				storage, err := release.NewReleaseStorage(ctx, namespace.Name, backend, factory, release.ReleaseStorageOptions{})
				require.NoError(t, err)
				source, err := getTestRelease(ctx, storage, namespace.Name, "probe", 1)
				require.NoError(t, err)
				foreign, err := release.ReleaserToV1Release(source.Releaser())
				require.NoError(t, err)

				sourceManifest := source.Manifest()
				sourceConfig := source.Config()
				require.Equal(t, json.Number("9007199254740993"), sourceConfig["exact"])

				foreign.Chart.Files, foreign.Chart.Templates = nil, nil
				foreign.Config = map[string]any{"variant": "ordinary"}

				for _, status := range []string{"pending-rollback", "deployed"} {
					foreign.Version++
					foreign.Info.Status = helmreleasecommon.Status(status)
					body, err := json.Marshal(foreign)
					require.NoError(t, err)

					encoded := base64.StdEncoding.EncodeToString(body)

					meta := metav1.ObjectMeta{Name: fmt.Sprintf("sh.helm.release.v1.probe.v%d", foreign.Version), Namespace: namespace.Name, Labels: map[string]string{"owner": "helm", "name": "probe", "version": fmt.Sprint(foreign.Version), "status": status}}
					if backend == "secret" {
						_, err = client.CoreV1().Secrets(namespace.Name).Create(ctx, &corev1.Secret{ObjectMeta: meta, Type: "helm.sh/release.v1", Data: map[string][]byte{"release": []byte(encoded)}}, metav1.CreateOptions{})
					} else {
						_, err = client.CoreV1().ConfigMaps(namespace.Name).Create(ctx, &corev1.ConfigMap{ObjectMeta: meta, Data: map[string]string{"release": encoded}}, metav1.CreateOptions{})
					}

					require.NoError(t, err)

					if status == "pending-rollback" {
						_, err = ReleasePlanInstall(actionCtx, "probe", namespace.Name, ReleasePlanInstallOptions{Chart: chart, KubeConnectionOptions: connection, ReleaseInstallRuntimeOptions: installOptions.ReleaseInstallRuntimeOptions, TempDirPath: t.TempDir()})
						require.NoError(t, err)
						rendered, err := ChartRender(actionCtx, ChartRenderOptions{Chart: chart, Remote: true, OutputNoPrint: true, ReleaseName: "probe", ReleaseNamespace: namespace.Name, ReleaseStorageDriver: backend, KubeConnectionOptions: connection, TempDirPath: t.TempDir()})
						require.NoError(t, err)
						require.NotNil(t, rendered.installable)
						assert.Equal(t, 3, rendered.installable.Revision, "the pending Helm rollback occupies revision 2")

						revs, err := storage.Revisions(ctx, "probe")
						require.NoError(t, err)
						require.Len(t, revs, 2)
						assert.Equal(t, "pending-rollback", revs[1].Status)
					}
				}

				if sourceHead == "missing" || sourceHead == "ordinary" {
					key := "sh.helm.release.v1.probe.v1"
					if backend == "secret" {
						err = client.CoreV1().Secrets(namespace.Name).Delete(ctx, key, metav1.DeleteOptions{})
					} else {
						err = client.CoreV1().ConfigMaps(namespace.Name).Delete(ctx, key, metav1.DeleteOptions{})
					}

					require.NoError(t, err)

					if sourceHead == "ordinary" {
						foreign.Version = 1
						foreign.Info.Status = helmreleasecommon.StatusFailed
						foreign.Config = map[string]any{"variant": "replacement"}
						foreign.Manifest = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: replacement-workload\n"
						body, err := json.Marshal(foreign)
						require.NoError(t, err)

						encoded := base64.StdEncoding.EncodeToString(body)

						meta := metav1.ObjectMeta{Name: key, Labels: map[string]string{"owner": "helm", "name": "probe", "version": "1", "status": "failed"}}
						if backend == "secret" {
							_, err = client.CoreV1().Secrets(namespace.Name).Create(ctx, &corev1.Secret{ObjectMeta: meta, Type: "helm.sh/release.v1", Data: map[string][]byte{"release": []byte(encoded)}}, metav1.CreateOptions{})
						} else {
							_, err = client.CoreV1().ConfigMaps(namespace.Name).Create(ctx, &corev1.ConfigMap{ObjectMeta: meta, Data: map[string]string{"release": encoded}}, metav1.CreateOptions{})
						}

						require.NoError(t, err)
					}
				}

				rollbackOpts := ReleaseRollbackOptions{Revision: 1, KubeConnectionOptions: connection, ReleaseStorageDriver: backend, TrackingOptions: common.TrackingOptions{NoProgressTablePrint: true}, TempDirPath: t.TempDir()}
				sourceParts := metav1.ListOptions{LabelSelector: "owner=nelm,name=probe,version=1"}
				countSourceParts := func() int {
					if backend == "secret" {
						items, err := client.CoreV1().Secrets(namespace.Name).List(ctx, sourceParts)
						require.NoError(t, err)

						return len(items.Items)
					}

					items, err := client.CoreV1().ConfigMaps(namespace.Name).List(ctx, sourceParts)
					require.NoError(t, err)

					return len(items.Items)
				}

				switch sourceHead {
				case "missing":
					orphans := countSourceParts()
					require.NotZero(t, orphans)
					require.ErrorIs(t, ReleaseRollback(actionCtx, "probe", namespace.Name, rollbackOpts), release.ErrReleaseNotFound)
					_, err = ReleaseInstall(actionCtx, "probe", namespace.Name, installOptions)
					require.NoError(t, err)
					assert.Equal(t, orphans, countSourceParts(), "parts without a head outside the created revision stay until pruning")

					return
				case "ordinary":
					require.NoError(t, ReleaseRollback(actionCtx, "probe", namespace.Name, rollbackOpts))
					latest, err := getTestRelease(ctx, storage, namespace.Name, "probe", 0)
					require.NoError(t, err)
					require.Equal(t, foreign.Config, latest.Config())

					_, err = client.CoreV1().ConfigMaps(namespace.Name).Get(ctx, "replacement-workload", metav1.GetOptions{})
					require.NoError(t, err)

					return
				}

				if sourceHead == "incomplete" {
					filter := metav1.ListOptions{LabelSelector: "owner=nelm,name=probe,version=1,werf.io/release-group=archive"}
					if backend == "secret" {
						err = client.CoreV1().Secrets(namespace.Name).DeleteCollection(ctx, metav1.DeleteOptions{}, filter)
					} else {
						err = client.CoreV1().ConfigMaps(namespace.Name).DeleteCollection(ctx, metav1.DeleteOptions{}, filter)
					}

					require.NoError(t, err)
					require.Error(t, ReleaseRollback(actionCtx, "probe", namespace.Name, rollbackOpts))

					latest, err := getTestRelease(ctx, storage, namespace.Name, "probe", 0)
					require.NoError(t, err)
					assert.Equal(t, 3, latest.Version())

					headKey := "sh.helm.release.v1.probe.v1"
					if backend == "secret" {
						_, err = client.CoreV1().Secrets(namespace.Name).Get(ctx, headKey, metav1.GetOptions{})
					} else {
						_, err = client.CoreV1().ConfigMaps(namespace.Name).Get(ctx, headKey, metav1.GetOptions{})
					}

					require.NoError(t, err)

					return
				}

				require.NoError(t, ReleaseRollback(actionCtx, "probe", namespace.Name, rollbackOpts))

				latest, err := getTestRelease(ctx, storage, namespace.Name, "probe", 0)
				require.NoError(t, err)
				assert.Equal(t, sourceConfig, latest.Config())
				assert.Equal(t, sourceManifest, latest.Manifest())
				assert.Equal(t, 4, latest.Version())

				_, err = ReleaseInstall(actionCtx, "probe", namespace.Name, installOptions)
				require.NoError(t, err)
				require.NoError(t, ReleaseUninstall(actionCtx, "probe", namespace.Name, ReleaseUninstallOptions{KubeConnectionOptions: connection, ReleaseStorageDriver: backend, TrackingOptions: common.TrackingOptions{NoProgressTablePrint: true}, TempDirPath: t.TempDir()}))
			})
		}
	}
}

func TestMultipartUninstallKubernetesAPI(t *testing.T) {
	kubeconfig := os.Getenv("NELM_MULTIPART_KUBECONFIG")
	if kubeconfig == "" {
		t.Skip("NELM_MULTIPART_KUBECONFIG is not set")
	}

	config, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	require.NoError(t, err)
	client, err := kubernetes.NewForConfig(config)
	require.NoError(t, err)

	headName := regexp.MustCompile(`^sh\.helm\.release\.v1\.probe\.v[1-9][0-9]*$`)

	ctx := context.Background()
	for _, backend := range []string{"secret", "configmap"} {
		t.Run(backend, func(t *testing.T) {
			namespace, err := client.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{
				ObjectMeta: metav1.ObjectMeta{GenerateName: "nelm-multipart-uninstall-"},
			}, metav1.CreateOptions{})
			require.NoError(t, err)
			t.Cleanup(func() {
				require.NoError(t, client.CoreV1().Namespaces().Delete(ctx, namespace.Name, metav1.DeleteOptions{}))
			})

			target, err := url.Parse(config.Host)
			require.NoError(t, err)

			proxy := &httputil.ReverseProxy{Rewrite: func(request *httputil.ProxyRequest) { request.SetURL(target) }}
			proxy.Transport, err = rest.TransportFor(config)
			require.NoError(t, err)

			var failHead, failResource atomic.Bool

			type requestEvent struct {
				accept string
				method string
				path   string
				status string
			}

			events := make(chan requestEvent, 10000)
			token := cryptorand.Text()
			server := httptest.NewTLSServer(authenticatedMultipartProxy(token, http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				event := requestEvent{accept: request.Header.Get("Accept"), method: request.Method, path: request.URL.Path}
				if (request.Method == http.MethodPut || request.Method == http.MethodPost) && request.Body != nil {
					body, readErr := io.ReadAll(request.Body)
					if readErr != nil {
						http.Error(writer, readErr.Error(), http.StatusBadRequest)

						return
					}

					request.Body = io.NopCloser(bytes.NewReader(body))

					// Helm and Nelm both keep the revision status in the head label.
					if decoded, _, decodeErr := scheme.Codecs.UniversalDeserializer().Decode(body, nil, nil); decodeErr == nil {
						if object, accessorErr := apimeta.Accessor(decoded); accessorErr == nil && headName.MatchString(object.GetName()) {
							event.status = object.GetLabels()["status"]
						}
					}
				}

				events <- event

				if (failHead.Load() && event.status == "uninstalling") || (failResource.Load() && request.Method == http.MethodDelete && strings.HasSuffix(request.URL.Path, "/configmaps/probe-b")) {
					writer.Header().Set("Content-Type", "application/json")
					writer.WriteHeader(http.StatusForbidden)

					if err := json.NewEncoder(writer).Encode(&metav1.Status{
						TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
						Status:   "Failure",
						Reason:   metav1.StatusReasonForbidden,
						Code:     http.StatusForbidden,
						Message:  "injected test failure",
					}); err != nil {
						t.Error(err)
					}

					return
				}

				proxy.ServeHTTP(writer, request)
			})))
			t.Cleanup(server.Close)
			proxyConfig := filepath.Join(t.TempDir(), "config")
			require.NoError(t, os.WriteFile(proxyConfig, []byte(fmt.Sprintf("apiVersion: v1\nkind: Config\nclusters:\n- name: test\n  cluster:\n    server: %s\n    certificate-authority-data: %s\ncontexts:\n- name: test\n  context:\n    cluster: test\n    user: test\ncurrent-context: test\nusers:\n- name: test\n  user:\n    token: %s\n", server.URL, base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})), token)), 0o600))
			connection := common.KubeConnectionOptions{KubeConfigPaths: []string{proxyConfig}}
			chart := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(chart, "templates"), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(chart, "Chart.yaml"), []byte("apiVersion: v2\nname: app\nversion: 0.1.0\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(chart, "templates", "resources.yaml"), []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: probe-a\n---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: probe-b\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(chart, "patches.yaml"), []byte("diffPatches:\n- patch: 'del(.metadata.annotations.test)'\n"), 0o600))

			payload := make([]byte, 1600000)
			_, err = rand.NewChaCha8([32]byte{42}).Read(payload)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(chart, "payload.bin"), payload, 0o600))
			t.Setenv("XDG_CACHE_HOME", t.TempDir())
			actionCtx := logboek.NewContext(t.Context(), logboek.NewLogger(io.Discard, io.Discard))
			_, err = ReleaseInstall(actionCtx, "probe", namespace.Name, ReleaseInstallOptions{
				Chart:                        chart,
				KubeConnectionOptions:        connection,
				TrackingOptions:              common.TrackingOptions{NoProgressTablePrint: true},
				NoCreateNamespace:            true,
				NoShowNotes:                  true,
				ReleaseInstallRuntimeOptions: common.ReleaseInstallRuntimeOptions{ReleaseStorageDriver: backend},
				TempDirPath:                  t.TempDir(),
			})
			require.NoError(t, err)

			for _, mode := range []string{"lint", "preview", "install", "artifact"} {
				for len(events) > 0 {
					<-events
				}

				var expected []string
				switch mode {
				case "lint":
					err = ChartLint(actionCtx, ChartLintOptions{Chart: chart, ReleaseName: "probe", ReleaseNamespace: namespace.Name, ReleaseStorageDriver: backend, KubeConnectionOptions: connection, Remote: true, TempDirPath: t.TempDir()})
					expected = []string{"resources"}
				case "preview", "artifact":
					planOpts := ReleasePlanInstallOptions{Chart: chart, KubeConnectionOptions: connection, ReleaseInstallRuntimeOptions: common.ReleaseInstallRuntimeOptions{ReleaseStorageDriver: backend}, SkipPlanArtifact: true, TempDirPath: t.TempDir()}

					expected = []string{"resources"}
					if mode == "artifact" {
						planOpts.PlanArtifactPath = filepath.Join(t.TempDir(), "install.gz")

						expected = append(expected, "archive")
					}

					_, err = ReleasePlanInstall(actionCtx, "probe", namespace.Name, planOpts)
					require.NoError(t, err)

					if mode == "artifact" {
						saved, err := ReadPlanArtifact(actionCtx, planOpts.PlanArtifactPath, "", t.TempDir())
						require.NoError(t, err)
						require.Equal(t, "v2", saved.APIVersion)
						require.NotNil(t, saved.Data.Plan)

						for _, info := range saved.Data.ReleaseInfos {
							require.NotNil(t, info.Release)
							infoRelease, err := info.Release.Release(actionCtx)
							require.NoError(t, err)
							full, err := release.ReleaserToV1Release(infoRelease.Releaser())
							require.NoError(t, err)
							require.NotNil(t, full.Chart)

							var archived []byte
							for _, f := range full.Chart.Files {
								if f.Name == "payload.bin" {
									archived = f.Data
								}
							}

							require.Equal(t, payload, archived)
						}
					}
				case "install":
					_, err = ReleaseInstall(actionCtx, "probe", namespace.Name, ReleaseInstallOptions{Chart: chart, KubeConnectionOptions: connection, TrackingOptions: common.TrackingOptions{NoProgressTablePrint: true}, NoCreateNamespace: true, NoShowNotes: true, ReleaseInstallRuntimeOptions: common.ReleaseInstallRuntimeOptions{ReleaseStorageDriver: backend}, TempDirPath: t.TempDir()})
					expected = []string{"resources"}
				}

				require.NoError(t, err, mode)

				seen := map[string]bool{}

				groups := map[string]bool{}
				for len(events) > 0 {
					event := <-events
					if event.method != http.MethodGet || !strings.Contains(event.path, ".part-") || strings.Contains(event.accept, "PartialObjectMetadata") {
						continue
					}

					assert.False(t, seen[event.path], "%s read %s more than once", mode, event.path)

					seen[event.path] = true
					for _, g := range []string{"resources", "archive"} {
						if strings.Contains(event.path, "."+g+".") {
							groups[g] = true
						}
					}
				}

				assert.ElementsMatch(t, expected, slices.Collect(maps.Keys(groups)), mode)
				t.Logf("%s: %d part GETs, groups %v", mode, len(seen), slices.Sorted(maps.Keys(groups)))
			}

			t.Run("distinct predecessors", func(t *testing.T) {
				ctx := logboek.NewContext(ctx, logboek.NewLogger(io.Discard, io.Discard))
				kc, err := kube.NewKubeConfig(ctx, kube.KubeConfigOptions{KubeConnectionOptions: connection, KubeContextNamespace: namespace.Name})
				require.NoError(t, err)
				factory, err := kube.NewClientFactory(ctx, kc)
				require.NoError(t, err)
				store, err := release.NewReleaseStorage(ctx, namespace.Name, backend, factory, release.ReleaseStorageOptions{})
				require.NoError(t, err)
				original, err := getTestRelease(ctx, store, namespace.Name, "probe", 1)
				require.NoError(t, err)
				prev, err := release.ReleaserToV1Release(original.Releaser())
				require.NoError(t, err)

				history, err := release.BuildHistory(ctx, "probe", store, release.BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
				require.NoError(t, err)

				for i, status := range []helmreleasecommon.Status{helmreleasecommon.StatusPendingUpgrade, helmreleasecommon.StatusDeployed, helmreleasecommon.StatusFailed} {
					prev.Version = i + 2
					prev.Info.Status = status

					require.NoError(t, history.CreateRelease(ctx, release.NewLazyRelease(original)))
				}

				for _, autoRollback := range []bool{false, true} {
					for len(events) > 0 {
						<-events
					}

					history, err := release.BuildHistory(ctx, "probe", store, release.BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
					require.NoError(t, err)
					last, deployed, err := selectLastReleases(ctx, history)
					require.NoError(t, err)
					require.Equal(t, 4, last.Version())
					require.Equal(t, 3, deployed.Version())

					if autoRollback {
						_, err = deployed.Data(ctx, release.LoadRevisionOptions{Resources: true, Archive: true})
						require.NoError(t, err)
					} else {
						_, err = last.Data(ctx, release.LoadRevisionOptions{Resources: true})
						require.NoError(t, err)
						_, err = deployed.Data(ctx, release.LoadRevisionOptions{Resources: true})
						require.NoError(t, err)
					}

					rels, err := loadDeployedAndPendingReleases(ctx, history, []*release.LazyRelease{last, deployed}, previousReleaseOptions{})
					require.NoError(t, err)
					require.Len(t, rels, 3)

					var (
						heads []string
						parts []string
					)
					for len(events) > 0 {
						event := <-events
						if event.method != http.MethodGet || strings.Contains(event.accept, "PartialObjectMetadata") {
							continue
						}

						name := filepath.Base(event.path)
						if headName.MatchString(name) {
							heads = append(heads, name)
						}

						if strings.Contains(name, ".part-") {
							parts = append(parts, strings.Join(strings.Split(name, ".")[:6], "."))
						}
					}

					expected := []string{"nelm.release.v1.probe.v3.resources", "nelm.release.v1.probe.v4.resources"}

					expectedHeads := []string{"sh.helm.release.v1.probe.v1", "sh.helm.release.v1.probe.v2", "sh.helm.release.v1.probe.v3", "sh.helm.release.v1.probe.v4"}
					if autoRollback {
						expected = append(expected[:1], "nelm.release.v1.probe.v3.archive", "nelm.release.v1.probe.v3.archive")

						// Nothing of the failed latest revision is needed to execute a plan.
						expectedHeads = expectedHeads[:3]
						deployedRelease, err := deployed.Release(ctx)
						require.NoError(t, err)
						full, err := release.ReleaserToV1Release(deployedRelease.Releaser())
						require.NoError(t, err)
						require.NotNil(t, full.Chart)
						assert.NotEmpty(t, full.Chart.Files)
					}

					assert.ElementsMatch(t, expected, parts)
					assert.ElementsMatch(t, expectedHeads, heads, "each needed head is read once")
					t.Logf("distinct predecessors, autoRollback=%t: %v, head reads %v", autoRollback, parts, heads)
				}

				for v := 2; v <= 4; v++ {
					require.NoError(t, history.DeleteRelease(ctx, "probe", v))
				}
			})

			selector := "owner=nelm,werf.io/release-group=archive"
			if backend == "secret" {
				parts, err := client.CoreV1().Secrets(namespace.Name).List(ctx, metav1.ListOptions{LabelSelector: selector})
				require.NoError(t, err)

				for _, part := range parts.Items {
					require.NoError(t, client.CoreV1().Secrets(namespace.Name).Delete(ctx, part.Name, metav1.DeleteOptions{}))
				}
			} else {
				parts, err := client.CoreV1().ConfigMaps(namespace.Name).List(ctx, metav1.ListOptions{LabelSelector: selector})
				require.NoError(t, err)

				for _, part := range parts.Items {
					require.NoError(t, client.CoreV1().ConfigMaps(namespace.Name).Delete(ctx, part.Name, metav1.DeleteOptions{}))
				}
			}

			for len(events) > 0 {
				<-events
			}

			uninstallOptions := ReleaseUninstallOptions{
				KubeConnectionOptions: connection,
				TrackingOptions:       common.TrackingOptions{NoProgressTablePrint: true},
				ReleaseStorageDriver:  backend,
				TempDirPath:           t.TempDir(),
			}

			failHead.Store(true)
			require.Error(t, ReleaseUninstall(actionCtx, "probe", namespace.Name, uninstallOptions))

			for _, name := range []string{"probe-a", "probe-b"} {
				_, err := client.CoreV1().ConfigMaps(namespace.Name).Get(ctx, name, metav1.GetOptions{})
				require.NoError(t, err)
			}

			for len(events) > 0 {
				event := <-events
				if event.method == http.MethodDelete {
					assert.False(t, strings.HasSuffix(event.path, "/probe-a") || strings.HasSuffix(event.path, "/probe-b"))
				}
			}

			failHead.Store(false)
			failResource.Store(true)
			require.Error(t, ReleaseUninstall(actionCtx, "probe", namespace.Name, uninstallOptions))
			result, err := ReleaseGet(actionCtx, "probe", namespace.Name, ReleaseGetOptions{
				KubeConnectionOptions: connection,
				ReleaseStorageDriver:  backend,
				OutputNoPrint:         true,
				SkipValues:            true,
				TempDirPath:           t.TempDir(),
			})
			require.NoError(t, err)
			assert.Equal(t, "failed", string(result.Release.Status))
			failResource.Store(false)
			require.NoError(t, ReleaseUninstall(actionCtx, "probe", namespace.Name, uninstallOptions))

			sawUninstalling := false
			for len(events) > 0 {
				event := <-events
				if event.status == "uninstalling" {
					sawUninstalling = true
				}

				if event.method == http.MethodDelete && (strings.HasSuffix(event.path, "/probe-a") || strings.HasSuffix(event.path, "/probe-b")) {
					assert.True(t, sawUninstalling, "uninstalling must precede resource mutation")
				}

				if event.method == http.MethodGet && strings.Contains(event.path, ".archive.") {
					assert.Contains(t, event.accept, "PartialObjectMetadata", "uninstall must not load the archive group")
				}
			}

			assert.True(t, sawUninstalling)

			for _, name := range []string{"probe-a", "probe-b"} {
				_, err := client.CoreV1().ConfigMaps(namespace.Name).Get(ctx, name, metav1.GetOptions{})
				require.True(t, apierrors.IsNotFound(err))
			}

			_, err = ReleaseInstall(actionCtx, "probe", namespace.Name, ReleaseInstallOptions{Chart: chart, KubeConnectionOptions: connection, TrackingOptions: common.TrackingOptions{NoProgressTablePrint: true}, NoCreateNamespace: true, NoShowNotes: true, ReleaseInstallRuntimeOptions: common.ReleaseInstallRuntimeOptions{ReleaseStorageDriver: backend}, TempDirPath: t.TempDir()})
			require.NoError(t, err)

			if backend == "secret" {
				require.NoError(t, client.CoreV1().Secrets(namespace.Name).Delete(ctx, "sh.helm.release.v1.probe.v1", metav1.DeleteOptions{}))
			} else {
				require.NoError(t, client.CoreV1().ConfigMaps(namespace.Name).Delete(ctx, "sh.helm.release.v1.probe.v1", metav1.DeleteOptions{}))
			}

			require.NoError(t, ReleaseUninstall(actionCtx, "probe", namespace.Name, uninstallOptions))

			var orphans []metav1.ObjectMeta

			listOpts := metav1.ListOptions{LabelSelector: "owner=nelm,name=probe"}
			if backend == "secret" {
				items, err := client.CoreV1().Secrets(namespace.Name).List(ctx, listOpts)
				require.NoError(t, err)

				for _, item := range items.Items {
					orphans = append(orphans, item.ObjectMeta)
				}
			} else {
				items, err := client.CoreV1().ConfigMaps(namespace.Name).List(ctx, listOpts)
				require.NoError(t, err)

				for _, item := range items.Items {
					orphans = append(orphans, item.ObjectMeta)
				}
			}

			require.NotEmpty(t, orphans, "uninstall of a release without heads must not remove parts it cannot attribute")

			for _, orphan := range orphans {
				assert.Equal(t, "part", orphan.Labels["werf.io/release-role"], orphan.Name)
				assert.Equal(t, "1", orphan.Labels["version"], orphan.Name)
			}
		})
	}
}
