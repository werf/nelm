package resource_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/werf/nelm/v2/pkg/common"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource"
	"github.com/werf/nelm/v2/pkg/resource/schemas"
	"github.com/werf/nelm/v2/pkg/resource/spec"
	"github.com/werf/nelm/v2/pkg/test"
)

const (
	schemaURLTemplate    = "/{{ .NormalizedKubernetesVersion }}-standalone{{ .StrictSuffix }}/{{ .ResourceKind }}{{ .KindSuffix }}.json"
	testReleaseNamespace = "test-namespace"
)

// setupDefaultSchemaServer sets up the test environment and returns a schema URL for the default schemas.
func setupDefaultSchemaServer(t *testing.T) string {
	t.Helper()
	setupTestEnvironment(t)

	schemas := getDefaultSchemas(t, testKubeVersion(t))
	server := setupSchemaServer(t, schemas)

	return server.URL + schemaURLTemplate
}

func getDefaultSchemas(t *testing.T, kubeVersion string) map[string]string {
	t.Helper()

	version := "v" + kubeVersion

	return map[string]string{
		version + "-standalone/deployment-apps-v1.json":            loadSchema(t, "deployment"),
		version + "-standalone/configmap-" + kubeVersion + ".json": loadSchema(t, "configmap"),
		version + "-standalone/service-" + kubeVersion + ".json":   loadSchema(t, "service"),
		version + "-standalone/pod-" + kubeVersion + ".json":       loadSchema(t, "pod"),
	}
}

func buildTestResources(t *testing.T, deployType common.DeployType, prev, newSpecs []*spec.ResourceSpec) ([]*resource.InstallableResource, []*resource.DeletableResource, error) {
	t.Helper()

	resources, err := resource.BuildResources(t.Context(), deployType, testRelease(t, deployType), prev, newSpecs, nil, resource.BuildResourcesOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("build resources: %w", err)
	}

	return resources.Installable, resources.Deletable, nil
}

func loadSchema(t *testing.T, name string) string {
	t.Helper()

	path := filepath.Join(getTestdataPath(), "schemas", name+".json")
	data, err := os.ReadFile(path)
	require.NoError(t, err)

	return string(data)
}

func setupSchemaServer(t *testing.T, schemas map[string]string) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(newSchemaHandler(schemas))
	t.Cleanup(server.Close)

	return server
}

func setupSchemaServerWithCounter(t *testing.T, schemas map[string]string) (*httptest.Server, *int) {
	t.Helper()

	requestCount := new(int)
	baseHandler := newSchemaHandler(schemas)

	countingHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*requestCount++

		baseHandler.ServeHTTP(w, r)
	})

	server := httptest.NewServer(countingHandler)
	t.Cleanup(server.Close)

	return server, requestCount
}

// validationResources wraps installable resources into a carrier the way BuildResources would.
func validationResources(t *testing.T, installable []*resource.InstallableResource) *resource.Resources {
	t.Helper()

	return &resource.Resources{
		Release:     testRelease(t, common.DeployTypeInstall),
		Installable: installable,
	}
}

func assertValidationError(t *testing.T, err error, expectedSubstring string) {
	t.Helper()
	require.Error(t, err)
	require.Contains(t, err.Error(), expectedSubstring)
}

func getTestdataPath() string {
	_, filename, _, _ := runtime.Caller(0)

	return filepath.Join(filepath.Dir(filename), "testdata")
}

func makeInstallableResource(t *testing.T, obj map[string]interface{}, releaseNamespace string) *resource.InstallableResource {
	t.Helper()

	unstruct := &unstructured.Unstructured{Object: obj}
	resSpec := spec.NewResourceSpec(unstruct, releaseNamespace, spec.ResourceSpecOptions{})

	instRes, err := resource.NewInstallableResource(context.Background(), resSpec, nil, releaseNamespace, resource.InstallableResourceOptions{})
	require.NoError(t, err)

	return instRes
}

func makeValidationOptions(schemaURLs []string) common.ResourceValidationOptions {
	return common.ResourceValidationOptions{
		ValidationSchemaCacheLifetime: 1 * time.Hour,
		ValidationExtraSchemas:        schemaURLs,
	}
}

func newSchemaHandler(schemas map[string]string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")

		if schema, ok := schemas[path]; ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(schema))

			return
		}

		w.WriteHeader(http.StatusNotFound)
	})
}

func setupLocalSchemaDir(t *testing.T, schemas map[string]string) string {
	t.Helper()

	schemaDir := t.TempDir()

	for relPath, content := range schemas {
		fullPath := filepath.Join(schemaDir, relPath)
		parentDir := filepath.Dir(fullPath)
		require.NoError(t, os.MkdirAll(parentDir, 0o755))
		require.NoError(t, os.WriteFile(fullPath, []byte(content), 0o644))
	}

	return schemaDir
}

// setupTestEnvironment redirects the cache directory, which holds both the downloaded schemas and
// the unpacked embedded ones, at a temporary directory. Without it, tests read and write the real
// user cache, which makes cache assertions depend on machine state. Note that the vendored helmpath
// only honors XDG_CACHE_HOME, not HELM_CACHE_HOME.
func setupTestEnvironment(t *testing.T) {
	t.Helper()

	t.Setenv("XDG_CACHE_HOME", t.TempDir())
}

func singleDeleteDependency(t *testing.T, delResources []*resource.DeletableResource, name string) *resource.Dependency {
	t.Helper()

	for _, delRes := range delResources {
		if delRes.Name == name {
			require.Len(t, delRes.ManualDependencies, 1)

			return delRes.ManualDependencies[0]
		}
	}

	require.FailNow(t, "deletable resource not found", name)

	return nil
}

// testKubeVersion is the version the "{{ .NormalizedKubernetesVersion }}" placeholder of a configured
// schema source resolves to. It is not configurable: it comes from the schemas embedded into the
// binary, and test servers have to lay their schemas out under it, or nothing ever finds them.
func testKubeVersion(t *testing.T) string {
	t.Helper()

	kubeVersion, err := schemas.KubeVersion()
	require.NoError(t, err)
	require.NotEmpty(t, kubeVersion, "the embedded schemas record no Kubernetes version")

	return kubeVersion
}

// testRelease is a release whose pending status matches the deploy type.
func testRelease(t *testing.T, deployType common.DeployType) *release.Release {
	t.Helper()

	status := map[common.DeployType]helmreleasecommon.Status{
		common.DeployTypeInitial:   helmreleasecommon.StatusPendingInstall,
		common.DeployTypeInstall:   helmreleasecommon.StatusPendingInstall,
		common.DeployTypeUpgrade:   helmreleasecommon.StatusPendingUpgrade,
		common.DeployTypeRollback:  helmreleasecommon.StatusPendingRollback,
		common.DeployTypeUninstall: helmreleasecommon.StatusUninstalling,
	}[deployType]

	return test.NewRelease(t.Context(), t, &helmrelease.Release{
		Name:      "test-release",
		Namespace: testReleaseNamespace,
		Version:   1,
		Info:      &helmrelease.Info{Status: status},
	})
}
