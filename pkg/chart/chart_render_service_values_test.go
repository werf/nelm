package chart

import (
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenderChart_ValuesSchemaWithExtraValues(t *testing.T) {
	const (
		imageSchema       = `{"type":"object","required":["image"],"properties":{"image":{"type":"object","required":["repository"],"properties":{"repository":{"type":"string"},"tag":{"type":"string"}}}}}`
		strictImageSchema = `{"type":"object","additionalProperties":false,"required":["image"],"properties":{"global":{"type":"object"},"image":{"type":"object","additionalProperties":false,"required":["repository"],"properties":{"repository":{"type":"string"},"tag":{"type":"string"}}}}}`
		strictRootSchema  = `{"type":"object","additionalProperties":false,"properties":{"sub":{"type":"object"}}}`
		exportImage       = "  export-values:\n  - parent: global.werf.images.app.repository\n    child: subsub.image.repository\n"
	)

	tests := []struct {
		name                     string
		chart                    map[string]string
		extraValues              string
		noDeployExtraValues      bool
		noValuesSchemaValidation bool
		values                   string
		wantErr                  string
	}{
		{
			name: "whole image map exported from extra values into subchart schema without additional properties fails",
			chart: mergeTestFiles(
				werfServiceValuesTestChart("  export-values:\n  - parent: global.werf.images.app\n    child: subsub.image\n", "", ""),
				map[string]string{
					"charts/sub/charts/subsub/values.yaml":        "image:\n  repository: default/app\n",
					"charts/sub/charts/subsub/values.schema.json": strictImageSchema,
				},
			),
			wantErr: `subsub:\n- at '/image': additional properties ('registry', 'image'|'image', 'registry') not allowed\n`,
		},
		{
			name: "whole image map exported from extra values into subchart schema without additional properties renders without values schema validation",
			chart: mergeTestFiles(
				werfServiceValuesTestChart("  export-values:\n  - parent: global.werf.images.app\n    child: subsub.image\n", "", ""),
				map[string]string{"charts/sub/charts/subsub/values.schema.json": strictImageSchema},
			),
			noValuesSchemaValidation: true,
		},
		{
			name: "root chart schema requiring werf is met when subchart misses image",
			chart: mergeTestFiles(
				werfServiceValuesTestChart("", "", ""),
				map[string]string{
					"values.schema.json":                          `{"type":"object","required":["werf"],"properties":{"werf":{"type":"object","required":["image"]}}}`,
					"charts/sub/charts/subsub/values.schema.json": imageSchema,
				},
			),
			wantErr: `subsub:\n- at '': missing property 'image'\n`,
		},
		{
			name: "aliased subchart with image exported from extra values is valid when its aliased subchart misses image",
			chart: map[string]string{
				"Chart.yaml":                                  "apiVersion: v2\nname: root\nversion: 1.0.0\ndependencies:\n- name: sub\n  alias: backend\n  version: 1.0.0\n  export-values:\n  - parent: global.werf.images.app.repository\n    child: image.repository\n",
				"charts/sub/Chart.yaml":                       "apiVersion: v2\nname: sub\nversion: 1.0.0\ndependencies:\n- name: subsub\n  alias: worker\n  version: 1.0.0\n",
				"charts/sub/values.schema.json":               imageSchema,
				"charts/sub/charts/subsub/Chart.yaml":         "apiVersion: v2\nname: subsub\nversion: 1.0.0\n",
				"charts/sub/charts/subsub/values.schema.json": imageSchema,
			},
			wantErr: `worker:\n- at '': missing property 'image'\n`,
		},
		{
			name: "root chart schema without additional properties renders when subchart gets image only from extra values",
			chart: mergeTestFiles(
				werfServiceValuesTestChart(exportImage, "", ""),
				map[string]string{
					"values.schema.json":                          strictRootSchema,
					"charts/sub/charts/subsub/values.schema.json": strictImageSchema,
				},
			),
		},
		{
			name: "root chart schema without additional properties reports only unknown keys from values",
			chart: mergeTestFiles(
				werfServiceValuesTestChart(exportImage, "", ""),
				map[string]string{"values.schema.json": strictRootSchema},
			),
			values:  "fooo: typo\nglobal:\n  team: a\n",
			wantErr: `root:\n- at '': additional properties ('fooo', 'global'|'global', 'fooo') not allowed\n`,
		},
		{
			name: "subchart schema without additional properties not allowing global fails like without service values",
			chart: mergeTestFiles(
				werfServiceValuesTestChart(exportImage, "", ""),
				map[string]string{"charts/sub/charts/subsub/values.schema.json": `{"type":"object","additionalProperties":false,"properties":{"image":{"type":"object"}}}`},
			),
			wantErr: `subsub:\n- at '': additional properties 'global' not allowed\n`,
		},
		{
			name: "v3 chart schemas without additional properties report only unknown keys from values",
			chart: mergeTestFiles(werfDataVersionedChart("v3"), map[string]string{
				"values.schema.json":            `{"type":"object","additionalProperties":false,"properties":{"a":{"type":"string"},"b":{"type":"string"},"sub":{"type":"object"}}}`,
				"charts/sub/values.schema.json": `{"type":"object","additionalProperties":false,"properties":{"x":{"type":"string"},"global":{"type":"object"}}}`,
			}),
			values:  "fooo: typo\n",
			wantErr: `root:\n- at '': additional properties 'fooo' not allowed\n`,
		},
		{
			name: "empty maps of extra values are tolerated by root chart schema without additional properties",
			chart: mergeTestFiles(
				werfServiceValuesTestChart("", "", ""),
				map[string]string{"values.schema.json": strictRootSchema},
			),
			extraValues: "werf:\n  name: proj\n  image: {}\n  tag: {}\nglobal:\n  werf:\n    name: proj\n    images: {}\n",
		},
		{
			name: "extra values image named global is tolerated by root chart schema without additional properties",
			chart: mergeTestFiles(
				werfServiceValuesTestChart("", "", ""),
				map[string]string{"values.schema.json": strictRootSchema},
			),
			extraValues: "werf:\n  name: proj\n  image:\n    global: REPO:TAG\nglobal:\n  werf:\n    name: proj\n",
		},
		{
			name: "extra values of disabled published subchart don't hide violation of equal values",
			chart: mergeTestFiles(
				werfServiceValuesTestChart("  condition: sub.enabled\n", "", ""),
				prefixTestFiles("charts/sub/", werfDataFlagsAsFiles(t, werfDataFlags{ExtraValues: "mode: b\n"})),
				map[string]string{"values.schema.json": `{"type":"object","properties":{"sub":{"type":"object","properties":{"mode":{"enum":["a"]}}}}}`},
			),
			values:  "sub:\n  enabled: false\n  mode: b\n",
			wantErr: `root:\n- at '/sub/mode': value must be 'a'\n`,
		},
		{
			name: "subchart without global values because of scalar global values fails schema requiring them",
			chart: mergeTestFiles(
				werfServiceValuesTestChart("", "", ""),
				prefixTestFiles("charts/sub/", werfDataFlagsAsFiles(t, werfDataFlags{ExtraValues: "mode: b\n"})),
				map[string]string{
					"values.yaml":                   "global: local\n",
					"charts/sub/values.schema.json": `{"type":"object","required":["global"]}`,
				},
			),
			noDeployExtraValues: true,
			wantErr:             `sub:\n- at '': missing property 'global'\n`,
		},
		{
			name: "subchart extra values global is tolerated without global values from scalar parent global values",
			chart: mergeTestFiles(
				werfServiceValuesTestChart("", "", ""),
				prefixTestFiles("charts/sub/", werfDataFlagsAsFiles(t, werfDataFlags{ExtraValues: "global:\n  env: staging\n"})),
				map[string]string{
					"values.yaml":                   "global: local\n",
					"charts/sub/values.schema.json": `{"type":"object","properties":{"global":false}}`,
				},
			),
			noDeployExtraValues: true,
		},
		{
			name: "list item error is reported when its location is wrong",
			chart: mergeTestFiles(
				werfServiceValuesTestChart("", "", ""),
				map[string]string{"values.schema.json": `{"type":"object","properties":{"rows":{"type":"array","prefixItems":[{}],"items":{"properties":{"x":{"type":"integer"}}}}}}`},
			),
			values:  "rows:\n- {}\n- x: bad\n",
			wantErr: `root:\n- at '/rows/0/x': got string, want integer\n`,
		},
		{
			name: "global extra values of root chart override those of published subchart in its subchart",
			chart: mergeTestFiles(
				werfServiceValuesTestChart("", "", ""),
				prefixTestFiles("charts/sub/", werfDataFlagsAsFiles(t, werfDataFlags{ExtraValues: "global:\n  env: staging\n"})),
				map[string]string{"charts/sub/charts/subsub/values.schema.json": `{"type":"object","properties":{"global":{"type":"object","additionalProperties":false}}}`},
			),
			extraValues: "global:\n  env: production\n",
		},
		{
			name: "published subchart extra values are tolerated by schemas of the subchart and its subchart",
			chart: mergeTestFiles(
				werfServiceValuesTestChart("", "", ""),
				prefixTestFiles("charts/sub/", werfDataFlagsAsFiles(t, werfDataFlags{ExtraValues: "werf:\n  repo: published\nglobal:\n  werf:\n    repo: published\n"})),
				map[string]string{
					"charts/sub/values.schema.json":               `{"type":"object","additionalProperties":false,"properties":{"subsub":{"type":"object"},"global":{"type":"object","additionalProperties":false}}}`,
					"charts/sub/charts/subsub/values.schema.json": `{"type":"object","additionalProperties":false,"properties":{"global":{"type":"object","additionalProperties":false}}}`,
				},
			),
			noDeployExtraValues: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			flags := werfDataFlags{Values: tt.values}
			if !tt.noDeployExtraValues {
				flags.ExtraValues = lo.CoalesceOrEmpty(tt.extraValues, werfStubServiceValues(""))
			}

			opts := werfDataFlagsAsOptions(t, flags, RenderChartOptions{NoValuesSchemaValidation: tt.noValuesSchemaValidation})

			_, err := renderWerfDataTestChart(t, writeWerfDataTestChart(t, tt.chart), opts)
			if tt.wantErr == "" {
				require.NoError(t, err)

				return
			}

			require.Error(t, err)
			assert.Regexp(t, `in the following chart\(s\):\n`+tt.wantErr+`$`, err.Error())
		})
	}
}

func TestRenderChart_WerfServiceValuesInSubcharts(t *testing.T) {
	const (
		imageSchema       = `{"type":"object","required":["image"],"properties":{"image":{"type":"object","required":["repository"],"properties":{"repository":{"type":"string"},"tag":{"type":"string"}}}}}`
		strictImageSchema = `{"type":"object","additionalProperties":false,"required":["image"],"properties":{"global":{"type":"object"},"image":{"type":"object","additionalProperties":false,"required":["repository"],"properties":{"repository":{"type":"string"},"tag":{"type":"string"}}}}}`
		subsubCondition   = "  condition: subsub.enabled\n"
		subsubDisabled    = "subsub:\n  enabled: false\n"
	)

	tests := []struct {
		name       string
		chart      map[string]string
		env        string
		values     string
		wantCharts []string
		wantValues map[string]interface{}
	}{
		{
			name: "global.werf.images exported from root chart to nested subchart satisfy its schema",
			chart: mergeTestFiles(
				werfServiceValuesTestChart("  export-values:\n  - parent: global.werf.images.app.repository\n    child: subsub.image.repository\n  - parent: global.werf.images.app.tag\n    child: subsub.image.tag\n", "", ""),
				map[string]string{"charts/sub/charts/subsub/values.schema.json": imageSchema},
			),
			wantCharts: []string{"root", "sub", "subsub"},
			wantValues: map[string]interface{}{"sub.subsub.image.repository": "NAMESPACE/NAME", "sub.subsub.image.tag": "TAG"},
		},
		{
			name: "global.werf.images exported from root chart to nested subchart satisfy its schema with additionalProperties false",
			chart: mergeTestFiles(
				werfServiceValuesTestChart("  export-values:\n  - parent: global.werf.images.app.repository\n    child: subsub.image.repository\n  - parent: global.werf.images.app.tag\n    child: subsub.image.tag\n", "", ""),
				map[string]string{"charts/sub/charts/subsub/values.schema.json": strictImageSchema},
			),
			wantCharts: []string{"root", "sub", "subsub"},
			wantValues: map[string]interface{}{"sub.subsub.image.repository": "NAMESPACE/NAME", "sub.subsub.image.tag": "TAG"},
		},
		{
			name: "legacy werf.image exported from root chart to nested subchart",
			chart: mergeTestFiles(
				werfServiceValuesTestChart("  export-values:\n  - parent: werf.image.app\n    child: subsub.image.repository\n", "", ""),
				map[string]string{"charts/sub/charts/subsub/values.schema.json": imageSchema},
			),
			wantCharts: []string{"root", "sub", "subsub"},
			wantValues: map[string]interface{}{"sub.subsub.image.repository": "REPO:TAG"},
		},
		{
			name: "legacy werf.image exported from root chart through subchart to nested subchart overrides subchart default",
			chart: mergeTestFiles(
				werfServiceValuesTestChart(
					"  export-values:\n  - parent: werf.image.app\n    child: appImage\n",
					"  export-values:\n  - parent: appImage\n    child: image.repository\n",
					"appImage: default/app:latest\n",
				),
				map[string]string{"charts/sub/charts/subsub/values.schema.json": imageSchema},
			),
			wantCharts: []string{"root", "sub", "subsub"},
			wantValues: map[string]interface{}{"sub.appImage": "REPO:TAG", "sub.subsub.image.repository": "REPO:TAG"},
		},
		{
			name:       "nested subchart disabled in subchart values stays disabled without export",
			chart:      werfServiceValuesTestChart("", subsubCondition, subsubDisabled),
			wantCharts: []string{"root", "sub"},
			wantValues: map[string]interface{}{"sub.subsub.enabled": false},
		},
		{
			name:       "global.werf.is_stub exported from root chart enables nested subchart disabled in subchart values",
			chart:      werfServiceValuesTestChart("  export-values:\n  - parent: global.werf.is_stub\n    child: subsub.enabled\n", subsubCondition, subsubDisabled),
			wantCharts: []string{"root", "sub", "subsub"},
			wantValues: map[string]interface{}{"sub.subsub.enabled": true},
		},
		{
			name:       "value from values file exported from root chart enables nested subchart disabled in subchart values",
			chart:      werfServiceValuesTestChart("  export-values:\n  - parent: flag\n    child: subsub.enabled\n", subsubCondition, subsubDisabled),
			values:     "flag: true",
			wantCharts: []string{"root", "sub", "subsub"},
			wantValues: map[string]interface{}{"sub.subsub.enabled": true},
		},
		{
			name:       "non-bool werf.env exported from root chart leaves nested subchart condition ignored",
			chart:      werfServiceValuesTestChart("  export-values:\n  - parent: werf.env\n    child: subsub.enabled\n", subsubCondition, subsubDisabled),
			env:        "production",
			wantCharts: []string{"root", "sub", "subsub"},
			wantValues: map[string]interface{}{"sub.subsub.enabled": "production"},
		},
		{
			name:       "condition on global.werf.is_stub takes precedence over nested subchart disabled in subchart values",
			chart:      werfServiceValuesTestChart("", "  condition: global.werf.is_stub,subsub.enabled\n", subsubDisabled),
			wantCharts: []string{"root", "sub", "subsub"},
			wantValues: map[string]interface{}{"sub.subsub.enabled": false},
		},
		{
			name: "global.werf.is_stub exported from root chart enables direct subchart disabled in root chart values",
			chart: mergeTestFiles(
				werfServiceValuesTestChart("  condition: sub.enabled\n  export-values:\n  - parent: global.werf.is_stub\n    child: enabled\n", "", ""),
				map[string]string{"values.yaml": "sub:\n  enabled: false\n"},
			),
			wantCharts: []string{"root", "sub", "subsub"},
			wantValues: map[string]interface{}{"sub.enabled": true},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := werfDataFlagsAsOptions(t, werfDataFlags{Values: tt.values, ExtraValues: werfStubServiceValues(tt.env)}, RenderChartOptions{})

			result, err := renderWerfDataTestChart(t, writeWerfDataTestChart(t, tt.chart), opts)
			require.NoError(t, err)

			assert.Equal(t, tt.wantCharts, renderedConfigMapNames(result))

			vals := renderedChartValues(t, result)
			for path, want := range tt.wantValues {
				assert.Equal(t, want, valueAtPath(t, vals, path), path)
			}
		})
	}
}
