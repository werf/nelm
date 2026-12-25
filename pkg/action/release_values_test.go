package action

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/werf/nelm/v2/pkg/common"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

// Each source of values has its own key, so no source can be lost between the action and the render.
func TestReleaseActions_PassAllValues(t *testing.T) {
	type valuesOptions struct {
		common.SecretValuesOptions
		common.ValuesOptions

		extraValues map[string]any
	}

	tests := []struct {
		name string
		run  func(t *testing.T, ctx context.Context, api *progressPhasesAPI, chartPath string, opts valuesOptions) []*spec.ResourceSpec
	}{
		{
			name: "install",
			run: func(t *testing.T, ctx context.Context, api *progressPhasesAPI, chartPath string, opts valuesOptions) []*spec.ResourceSpec {
				api.state.RWTransaction(func(s *progressPhasesAPIState) { s.allowApply = true })

				installOpts := newStuckRevisionInstallOptions(t, api)
				installOpts.Chart = chartPath
				installOpts.SecretValuesOptions = opts.SecretValuesOptions
				installOpts.ValuesOptions = opts.ValuesOptions
				installOpts.LegacyExtraValues = opts.extraValues

				_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", installOpts)
				require.NoError(t, err)

				return getTestReleaseResult(t, ctx, api, 1).ResourceSpecs
			},
		},
		{
			name: "plan",
			run: func(t *testing.T, ctx context.Context, api *progressPhasesAPI, chartPath string, opts valuesOptions) []*spec.ResourceSpec {
				artifact, err := ReleasePlanInstall(ctx, "progress-release", "progress-ns", ReleasePlanInstallOptions{
					KubeConnectionOptions: api.kubeOpts, SecretValuesOptions: opts.SecretValuesOptions, ValuesOptions: opts.ValuesOptions,
					Chart: chartPath, LegacyExtraValues: opts.extraValues, TempDirPath: t.TempDir(),
					ReleaseInstallRuntimeOptions: newStuckRevisionInstallOptions(t, api).ReleaseInstallRuntimeOptions,
				})
				require.NoError(t, err)

				specs, err := artifact.Data.Release.ResourceSpecs(ctx)
				require.NoError(t, err)

				return specs
			},
		},
		{
			name: "render",
			run: func(t *testing.T, ctx context.Context, api *progressPhasesAPI, chartPath string, opts valuesOptions) []*spec.ResourceSpec {
				renderOpts := newChartRenderInstallRenderOptions(t, api, chartPath, "progress-release")
				renderOpts.SecretValuesOptions = opts.SecretValuesOptions
				renderOpts.ValuesOptions = opts.ValuesOptions
				renderOpts.LegacyExtraValues = opts.extraValues

				result, err := ChartRender(ctx, renderOpts)
				require.NoError(t, err)

				return result.Resources
			},
		},
	}

	for _, tt := range tests {
		for _, defaultsDisabled := range []bool{false, true} {
			t.Run(tt.name+lo.Ternary(defaultsDisabled, " without chart values", ""), func(t *testing.T) {
				t.Setenv("WERF_SECRET_KEY", "")

				chartPath := newDeleteCandidatesChart(t, `apiVersion: v1
kind: ConfigMap
metadata:
  name: progress-resource
  annotations:
    werf.io/track-termination-mode: NonBlocking
data:
  root: {{ .root | quote }}
{{- range list "chart" "chartSecret" "file" "secretFile" "setJSON" "set" "setString" "setFile" "setLiteral" "extra" }}
  {{ . }}: {{ index $.Values . | default "absent" | quote }}
{{- end }}
  setStringKind: {{ kindOf .Values.setString | quote }}
`)
				addTestChartFile(t, chartPath, "values.yaml", "chart: chart\n")
				encryptTestValues(t, "chartSecret: chartSecret\n", filepath.Join(chartPath, "secret-values.yaml"))

				filesDir := t.TempDir()
				encryptTestValues(t, "secretFile: secretFile\n", filepath.Join(filesDir, "secret-values.yaml"))

				for name, contents := range map[string]string{"values.yaml": "file: file\n", "set-file": "setFile"} {
					require.NoError(t, os.WriteFile(filepath.Join(filesDir, name), []byte(contents), 0o600))
				}

				specs := tt.run(t, newStuckRevisionContext(t), newProgressPhasesAPI(t), chartPath, valuesOptions{
					SecretValuesOptions: common.SecretValuesOptions{
						DefaultSecretValuesDisable: defaultsDisabled,
						SecretKey:                  secretValuesTypesSecretKey,
						SecretValuesFiles:          []string{filepath.Join(filesDir, "secret-values.yaml")},
					},
					ValuesOptions: common.ValuesOptions{
						DefaultValuesDisable: defaultsDisabled,
						RootSetJSON:          []string{`root="root"`},
						ValuesFiles:          []string{filepath.Join(filesDir, "values.yaml")},
						ValuesSet:            []string{"set=set"},
						ValuesSetFile:        []string{"setFile=" + filepath.Join(filesDir, "set-file")},
						ValuesSetJSON:        []string{`setJSON="setJSON"`},
						ValuesSetLiteral:     []string{"setLiteral=a,b=c"},
						ValuesSetString:      []string{"setString=1"},
					},
					extraValues: map[string]any{"extra": "extra"},
				})
				require.Len(t, specs, 1)

				data, found, err := unstructured.NestedStringMap(specs[0].Unstruct.Object, "data")
				require.NoError(t, err)
				require.True(t, found)
				assert.Equal(t, map[string]string{
					"chart":         lo.Ternary(defaultsDisabled, "absent", "chart"),
					"chartSecret":   lo.Ternary(defaultsDisabled, "absent", "chartSecret"),
					"extra":         "extra",
					"file":          "file",
					"root":          "root",
					"secretFile":    "secretFile",
					"set":           "set",
					"setFile":       "setFile",
					"setJSON":       "setJSON",
					"setLiteral":    "a,b=c",
					"setString":     "1",
					"setStringKind": "string",
				}, data)
			})
		}
	}
}

func encryptTestValues(t *testing.T, values, outputPath string) {
	t.Helper()

	plainPath := filepath.Join(t.TempDir(), "values.yaml")
	require.NoError(t, os.WriteFile(plainPath, []byte(values), 0o600))
	require.NoError(t, SecretValuesFileEncrypt(t.Context(), plainPath, SecretValuesFileEncryptOptions{
		OutputFilePath: outputPath, SecretKey: secretValuesTypesSecretKey, TempDirPath: t.TempDir(),
	}))
}
