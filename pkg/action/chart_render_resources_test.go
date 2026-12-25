package action

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/werf/nelm/v2/pkg/common"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func TestChartRender_ResourcesFallbackMatchesTwoPassRender(t *testing.T) {
	sizedExpr := func(workload string) string {
		return fmt.Sprintf(`[$Resources[] | select(.kind == "VerticalPodAutoscaler" and .metadata.annotations["helm.sh/hook"] == null and .spec.targetRef.kind == "Deployment" and .spec.targetRef.name == %q and .spec.updatePolicy.updateMode != "Off") | .spec.resourcePolicy.containerPolicies[]? | .containerName] | unique`, workload)
	}
	scaledExpr := func(workload string) string {
		return fmt.Sprintf(`any($Resources[] | select(.kind == "HorizontalPodAutoscaler" and .metadata.annotations["helm.sh/hook"] == null and .spec.scaleTargetRef.kind == "Deployment" and .spec.scaleTargetRef.name == %q))`, workload)
	}

	base := []spec.Patch{
		{
			Match: spec.ResourceMatcher{Kinds: []string{"Deployment"}, Names: []string{"web"}},
			Patch: `.spec.template.spec.containers |= map(if .name == "app" then .resources.requests = {"cpu": "50m", "memory": "64Mi"} else . end)`,
		},
		{
			Match: spec.ResourceMatcher{Groups: []string{"autoscaling"}, Kinds: []string{"HorizontalPodAutoscaler"}},
			Patch: `if .spec.scaleTargetRef.kind == "Deployment" and .spec.scaleTargetRef.name == "web" then .spec.minReplicas = 2 | .spec.maxReplicas = 4 else . end`,
		},
		{
			Match: spec.ResourceMatcher{Groups: []string{"autoscaling.k8s.io"}, Kinds: []string{"VerticalPodAutoscaler"}},
			Patch: `if .spec.targetRef.kind == "Deployment" and .spec.targetRef.name == "web" then .spec.resourcePolicy.containerPolicies |= map(if .containerName == "sidecar" then .minAllowed = {"cpu": "100m", "memory": "128Mi"} | .maxAllowed = {"cpu": "200m", "memory": "256Mi"} else . end) else . end`,
		},
		{
			Match: spec.ResourceMatcher{Kinds: []string{"Secret"}},
			Patch: `if ((.metadata.labels // {}) | has("packages.deckhouse.io/initial-secret")) then .metadata.annotations["werf.io/resource-policy"] |= (if . == null or . == "" then "skip-update" elif (split(",") | index("skip-update")) then . else . + ",skip-update" end) else . end`,
		},
		{
			Match: spec.ResourceMatcher{Kinds: []string{"Deployment"}, Names: []string{"web"}},
			Patch: `.metadata.annotations["sized-before"] = (` + sizedExpr("web") + ` | join(","))`,
		},
		{
			Match: spec.ResourceMatcher{Kinds: []string{"VerticalPodAutoscaler"}, Names: []string{"web"}},
			Patch: `.spec.updatePolicy.updateMode = "Off"`,
		},
	}

	sidecarRange := map[string][4]string{"sidecar": {"100m", "128Mi", "200m", "256Mi"}}

	onePass := renderResourcesChart(t, append(slices.Clone(base),
		fallbackPatch("web", 2, sidecarRange, sizedExpr("web"), scaledExpr("web")),
		fallbackPatch("worker", 1, nil, sizedExpr("worker"), scaledExpr("worker")),
	))

	firstPass := renderResourcesChart(t, base)
	sizedContainers, scaledWorkloads := readAutoscaled(t, firstPass.Resources)

	secondPass := renderResourcesChart(t, append(slices.Clone(base),
		fallbackPatch("web", 2, sidecarRange, mustJSON(t, sizedContainers["Deployment/web"]), mustJSON(t, scaledWorkloads["Deployment/web"])),
		fallbackPatch("worker", 1, nil, mustJSON(t, sizedContainers["Deployment/worker"]), mustJSON(t, scaledWorkloads["Deployment/worker"])),
	))

	requireResourceMapsEqual(t, secondPass.Resources, onePass.Resources)

	web := resourceByName(t, onePass.Resources, "web").Unstruct.Object
	require.Equal(t, "sidecar", web["metadata"].(map[string]interface{})["annotations"].(map[string]interface{})["sized-before"], "the rule before the VPA change still sees the VPA sizing the sidecar")

	containers, _, err := unstructured.NestedSlice(web, "spec", "template", "spec", "containers")
	require.NoError(t, err)
	require.Equal(t, map[string]interface{}{
		"requests": map[string]interface{}{"cpu": "50m", "memory": "64Mi"},
	}, containers[0].(map[string]interface{})["resources"])
	require.Equal(t, map[string]interface{}{
		"limits":   map[string]interface{}{"cpu": "200m", "memory": "256Mi"},
		"requests": map[string]interface{}{"cpu": "100m", "memory": "128Mi"},
	}, containers[1].(map[string]interface{})["resources"], "the VPA was switched off by an earlier rule, so the sidecar range falls back to fixed values")

	worker, _, err := unstructured.NestedInt64(resourceByName(t, onePass.Resources, "worker").Unstruct.Object, "spec", "replicas")
	require.NoError(t, err)
	require.Equal(t, int64(1), worker, "no HPA scales the worker, so its replicas range falls back to the minimum")
}

func TestChartRender_ResourcesHoldsEveryRenderedResource(t *testing.T) {
	res := renderResourcesChart(t, []spec.Patch{{
		Match: spec.ResourceMatcher{Kinds: []string{"ConfigMap"}, Names: []string{"from-list-cm"}},
		Patch: `
			.data.kinds = ($Resources | map(.kind + "/" + .metadata.name) | join(","))
			| .data.namespaces = ($Resources | map(.metadata.namespace // "-") | join(","))
			| .data.labels = ($Resources[] | select(.kind == "Deployment" and .metadata.name == "web") | .metadata.labels | keys | sort | join(","))
		`,
	}})

	data, _, err := unstructured.NestedStringMap(resourceByName(t, res.Resources, "from-list-cm").Unstruct.Object, "data")
	require.NoError(t, err)

	kinds := strings.Split(data["kinds"], ",")
	require.Len(t, kinds, 8)
	require.Equal(t, "CustomResourceDefinition/foos.example.com", kinds[0], "standalone CRDs are rendered first")
	require.ElementsMatch(t, []string{
		"Deployment/web", "Deployment/worker", "HorizontalPodAutoscaler/web", "VerticalPodAutoscaler/web",
		"Job/migrate", "ConfigMap/from-list-cm", "Secret/from-list-secret",
	}, kinds[1:])
	require.Less(t, strings.Index(data["kinds"], "ConfigMap/from-list-cm"), strings.Index(data["kinds"], "Secret/from-list-secret"), "List items follow the order of the List")

	require.Equal(t, "-,-,-,-,-,-,-,-", data["namespaces"], "a release-namespace resource has no namespace, like the input of any rule")
	require.Equal(t, "chartPatch,publishedPatch", data["labels"], "the caller's rule sees the labels the chart-shipped and published rules set")
	require.Equal(t, map[string]string{"chartPatch": "yes", "publishedPatch": "yes"}, resourceByName(t, res.Resources, "web").Unstruct.GetLabels())
}

func fallbackPatch(workload string, minReplicas int64, ranges map[string][4]string, sizedExpr, scaledExpr string) spec.Patch {
	containers := make([]string, 0, len(ranges))
	for _, name := range slices.Sorted(maps.Keys(ranges)) {
		r := ranges[name]
		containers = append(containers, fmt.Sprintf(
			`if .name == %q and ($sized | index(%q)) == null then .resources = {"requests": {"cpu": %q, "memory": %q}, "limits": {"cpu": %q, "memory": %q}} else . end`,
			name, name, r[0], r[1], r[2], r[3],
		))
	}

	program := fmt.Sprintf(`(%s) as $sized | (%s) as $scaled | if $scaled then . else .spec.replicas = %d end`, sizedExpr, scaledExpr, minReplicas)
	if len(containers) > 0 {
		program += ` | .spec.template.spec.containers |= map(` + strings.Join(containers, " | ") + `)`
	}

	return spec.Patch{
		Match: spec.ResourceMatcher{Kinds: []string{"Deployment"}, Names: []string{workload}},
		Patch: program,
	}
}

func readAutoscaled(t *testing.T, resources []*spec.ResourceSpec) (sizedContainers map[string][]string, scaledWorkloads map[string]bool) {
	t.Helper()

	sizedContainers, scaledWorkloads = map[string][]string{}, map[string]bool{}

	for _, res := range resources {
		if res.StoreAs != common.StoreAsRegular {
			continue
		}

		resSpec, found, err := unstructured.NestedMap(res.Unstruct.Object, "spec")
		require.NoError(t, err)

		if !found {
			continue
		}

		switch res.GroupVersionKind.Kind {
		case "HorizontalPodAutoscaler":
			target, _, err := unstructured.NestedString(resSpec, "scaleTargetRef", "name")
			require.NoError(t, err)

			scaledWorkloads["Deployment/"+target] = true
		case "VerticalPodAutoscaler":
			mode, _, err := unstructured.NestedString(resSpec, "updatePolicy", "updateMode")
			require.NoError(t, err)

			if mode == "Off" {
				continue
			}

			target, _, err := unstructured.NestedString(resSpec, "targetRef", "name")
			require.NoError(t, err)
			policies, _, err := unstructured.NestedSlice(resSpec, "resourcePolicy", "containerPolicies")
			require.NoError(t, err)

			for _, policy := range policies {
				name, _, err := unstructured.NestedString(policy.(map[string]interface{}), "containerName")
				require.NoError(t, err)

				sizedContainers["Deployment/"+target] = append(sizedContainers["Deployment/"+target], name)
			}
		}
	}

	return sizedContainers, scaledWorkloads
}

func renderResourcesChart(t *testing.T, patches []spec.Patch) *ChartRenderResultV2 {
	t.Helper()

	chartPath := t.TempDir()
	require.NoError(t, os.CopyFS(chartPath, os.DirFS("testdata/render-resources/chart")))

	res, err := ChartRender(context.Background(), ChartRenderOptions{
		Chart:            chartPath,
		OutputNoPrint:    true,
		ReleaseName:      "render-resources",
		ReleaseNamespace: "prod",
		LegacyPatches:    spec.Patches{Render: patches},
	})
	require.NoError(t, err)

	return res
}

func requireResourceMapsEqual(t *testing.T, expected, actual []*spec.ResourceSpec) {
	t.Helper()

	toMap := func(resources []*spec.ResourceSpec) map[string]any {
		result := map[string]any{}
		for _, res := range resources {
			result[res.ID()] = map[string]any{"storeAs": res.StoreAs, "object": res.Unstruct.Object}
		}

		return result
	}

	require.Equal(t, toMap(expected), toMap(actual))
}

func resourceByName(t *testing.T, resources []*spec.ResourceSpec, name string) *spec.ResourceSpec {
	t.Helper()

	res, found := lo.Find(resources, func(res *spec.ResourceSpec) bool { return res.Name == name })
	require.True(t, found, "resource %q is not rendered", name)

	return res
}
