package chart

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/werf/logboek"
	"github.com/werf/nelm/v2/pkg/common"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func TestRenderChart_TypeScript(t *testing.T) {
	nodePath := requireTestNode(t)

	chartPath, err := filepath.Abs(filepath.Join("testdata", "ts-chart"))
	require.NoError(t, err)

	ctx := logboek.NewContext(context.Background(), logboek.DefaultLogger())

	result, err := RenderChart(ctx, chartPath, "rel", "ns", 1, common.DeployTypeInitial, nil, nil, RenderChartOptions{
		NodeBinaryPath: nodePath,
		TempDirPath:    t.TempDir(),
	})
	require.NoError(t, err)

	configMap, found := lo.Find(result.ResourceSpecs, func(res *spec.ResourceSpec) bool {
		return res.GroupVersionKind.Kind == "ConfigMap" && res.Name == "ts-chart"
	})
	require.True(t, found, "the manifest rendered by TypeScript must be among the resources")

	assert.Equal(t, "ts-chart/ts/src/index.js", configMap.FilePath)

	input, found, err := unstructured.NestedString(configMap.Unstruct.Object, "data", "input")
	require.NoError(t, err)
	require.True(t, found)
	assert.Contains(t, input, "Name: rel")
	assert.Contains(t, input, "replicas: 2")
}

func TestRenderChart_TypeScriptValuesLayers(t *testing.T) {
	nodePath := requireTestNode(t)
	script := readTestFile(t, filepath.Join("testdata", "ts-chart", "ts", "src", "index.js"))

	chartPath := writeWerfDataTestChart(t,
		werfDataCardChart(
			"- name: sub\n  version: 1.0.0",
			"chart: chart\nsecret: chart\npublished: chart\nfile: chart\nsecretFile: chart\nset: chart\nwerf:\n  env: chart",
			"secret: secret\npublished: secret\nfile: secret\nsecretFile: secret\nset: secret",
			"own: sub\nfromParent: sub",
		),
		map[string]string{
			"ts/src/index.js":            script,
			"charts/sub/ts/src/index.js": strings.Replace(script, "name: 'ts-chart'", "name: 'ts-sub'", 1),
		},
		werfDataFlagsAsFiles(t, werfDataFlags{Values: "published: published\nfile: published\nsecretFile: published\nset: published"}),
	)

	result, err := renderWerfDataTestChart(t, chartPath, werfDataFlagsAsOptions(t, werfDataFlags{
		Values:       "file: file\nsecretFile: file\nset: file\nsub:\n  fromParent: file",
		SecretValues: "secretFile: secret-file\nset: secret-file",
		Set:          []string{"set=set", "werf.env=set"},
		SetRootJSON:  []string{`custom={"key":"root"}`},
		ExtraValues:  "werf:\n  env: service",
	}, RenderChartOptions{NodeBinaryPath: nodePath}))
	require.NoError(t, err)

	root := typeScriptTestInput(t, result, "ts-chart")
	for path, want := range map[string]string{
		"Values.chart": "chart", "Values.secret": "secret", "Values.published": "published", "Values.file": "file",
		"Values.secretFile": "secret-file", "Values.set": "set", "Values.werf.env": "service", "custom.key": "root",
	} {
		assert.Equal(t, want, valueAtPath(t, root, path), path)
	}

	sub := typeScriptTestInput(t, result, "ts-sub")
	assert.Equal(t, "sub", valueAtPath(t, sub, "Values.own"))
	assert.Equal(t, "file", valueAtPath(t, sub, "Values.fromParent"))
	assert.Equal(t, absentValue{}, valueAtPath(t, sub, "Values.chart"), "a subchart gets only its own values")
}

func typeScriptTestInput(t *testing.T, result *RenderChartResult, configMapName string) map[string]interface{} {
	t.Helper()

	configMap, found := lo.Find(result.ResourceSpecs, func(res *spec.ResourceSpec) bool { return res.Name == configMapName })
	require.True(t, found, configMapName)

	input, found, err := unstructured.NestedString(configMap.Unstruct.Object, "data", "input")
	require.NoError(t, err)
	require.True(t, found)

	return parseTestValues(t, input)
}
