package action

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/gookit/color"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/werf/nelm/v2/pkg/common"
	helmchartv3 "github.com/werf/nelm/v2/pkg/helm/intern/chart/v3"
	helmreleasev2 "github.com/werf/nelm/v2/pkg/helm/intern/release/v2"
	helmchart "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmreleasev1 "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

func TestBuildReleaseGetResult(t *testing.T) {
	ctx := context.Background()
	deployedAt := time.Date(2026, time.October, 5, 12, 30, 45, 0, time.UTC)
	labels := map[string]string{
		"owner":   "helm",
		"name":    "myrel",
		"status":  "deployed",
		"version": "3",
		"team":    "platform",
	}
	annotations := map[string]string{
		"nelm.werf.io/release-format": "v1",
		"example.com/managed-by":      "platform",
	}
	relAccessor, err := helmrelease.NewAccessor(&helmreleasev1.Release{
		Name:      "myrel",
		Namespace: "ns",
		Version:   3,
		Labels:    labels,
		Info: &helmreleasev1.Info{
			LastDeployed: deployedAt,
			Status:       helmreleasestatus.StatusDeployed,
			Notes:        "Release notes",
			Annotations:  annotations,
		},
		Chart: &helmchart.Chart{
			Metadata: &helmchart.Metadata{Name: "mychart", Version: "1.2.3", AppVersion: "4.5.6"},
			Values:   map[string]any{"default": "value", "override": "default"},
		},
		Config: map[string]any{"override": "configured"},
		Manifest: `apiVersion: v1
kind: ConfigMap
metadata:
  name: myconfig
  namespace: ns
`,
	})
	require.NoError(t, err)

	result, err := buildReleaseGetProjectionResult(ctx, newTestReleaseGetData(t, relAccessor), "ns", true)
	require.NoError(t, err)
	require.NotNil(t, result.Release)
	assert.Equal(t, "v3", result.APIVersion)
	assert.Equal(t, &ReleaseGetResultRelease{
		Name:        "myrel",
		Namespace:   "ns",
		Revision:    3,
		Status:      helmreleasestatus.StatusDeployed,
		DeployedAt:  &ReleaseGetResultDeployedAt{Human: deployedAt.String(), Unix: int(deployedAt.Unix())},
		Annotations: annotations,
		Labels:      labels,
	}, result.Release)
	assert.Equal(t, &ReleaseGetResultChart{Name: "mychart", Version: "1.2.3", AppVersion: "4.5.6"}, result.Chart)
	assert.Equal(t, "Release notes", result.Notes)
	assert.Equal(t, map[string]any{"default": "value", "override": "configured"}, result.Values)
	require.Len(t, result.ResourceSpecs, 1)

	for _, format := range []string{"json", "yaml"} {
		t.Run(format, func(t *testing.T) {
			var (
				data []byte
				err  error
			)
			switch format {
			case "json":
				data, err = json.Marshal(result)
			case "yaml":
				data, err = yaml.MarshalContext(ctx, result)
			}

			require.NoError(t, err)

			var output map[string]any
			switch format {
			case "json":
				require.NoError(t, json.Unmarshal(data, &output))
			case "yaml":
				require.NoError(t, yaml.UnmarshalContext(ctx, data, &output))
			}

			assert.Equal(t, "v3", output["apiVersion"])
			releaseOutput, ok := output["release"].(map[string]any)
			require.True(t, ok)
			assert.NotContains(t, releaseOutput, "storageLabels")
			assert.Equal(t, map[string]any{
				"owner": "helm", "name": "myrel", "status": "deployed", "version": "3", "team": "platform",
			}, releaseOutput["labels"])
			assert.Equal(t, map[string]any{
				"nelm.werf.io/release-format": "v1", "example.com/managed-by": "platform",
			}, releaseOutput["annotations"])
			assert.Contains(t, output, "chart")
			assert.Equal(t, "Release notes", output["notes"])
			assert.Contains(t, output, "values")
			assert.Contains(t, output, "resourceSpecs")
		})
	}
}

func TestBuildReleaseGetResultDeployedAt(t *testing.T) {
	for _, releaseCase := range []struct {
		name       string
		newRelease func() helmrelease.Releaser
	}{
		{name: "v1", newRelease: func() helmrelease.Releaser {
			return &helmreleasev1.Release{Name: "app", Namespace: "ns", Version: 1, Info: &helmreleasev1.Info{Status: helmreleasestatus.StatusDeployed}, Chart: &helmchart.Chart{Metadata: &helmchart.Metadata{Name: "chart", Version: "1.0.0"}}}
		}},
		{name: "v2", newRelease: func() helmrelease.Releaser {
			return &helmreleasev2.Release{Name: "app", Namespace: "ns", Version: 1, Info: &helmreleasev2.Info{Status: helmreleasestatus.StatusDeployed}, Chart: &helmchartv3.Chart{Metadata: &helmchartv3.Metadata{Name: "chart", Version: "1.0.0"}}}
		}},
	} {
		t.Run(releaseCase.name, func(t *testing.T) {
			for name, deployedAt := range map[string]time.Time{
				"zero":   {},
				"UTC":    time.Date(2026, time.October, 5, 12, 30, 45, 0, time.UTC),
				"offset": time.Date(2026, time.October, 5, 12, 30, 45, 0, time.FixedZone("UTC+3", 3*60*60)),
			} {
				t.Run(name, func(t *testing.T) {
					ctx := context.Background()
					accessor, err := helmrelease.NewAccessor(releaseCase.newRelease())
					require.NoError(t, err)
					accessor.SetLastDeployed(deployedAt)
					result, err := buildReleaseGetProjectionResult(ctx, newTestReleaseGetData(t, accessor), "ns", true)
					require.NoError(t, err)
					require.NotNil(t, result.Release.DeployedAt)
					assert.Equal(t, deployedAt.String(), result.Release.DeployedAt.Human)
					assert.Equal(t, int(deployedAt.Unix()), result.Release.DeployedAt.Unix)

					for _, format := range []string{"json", "yaml"} {
						t.Run(format, func(t *testing.T) {
							var (
								data []byte
								err  error
							)

							switch format {
							case "json":
								data, err = json.Marshal(result)
							case "yaml":
								data, err = yaml.MarshalContext(ctx, result)
							}

							require.NoError(t, err)

							var output map[string]any
							switch format {
							case "json":
								require.NoError(t, json.Unmarshal(data, &output))
							case "yaml":
								require.NoError(t, yaml.UnmarshalContext(ctx, data, &output))
							}

							releaseOutput, ok := output["release"].(map[string]any)
							require.True(t, ok)
							dateOutput, ok := releaseOutput["deployedAt"].(map[string]any)
							require.True(t, ok)
							assert.Equal(t, deployedAt.String(), dateOutput["human"])
							assert.EqualValues(t, deployedAt.Unix(), dateOutput["unix"])
						})
					}
				})
			}
		})
	}
}

func TestReleaseGetPrintsExactNumbers(t *testing.T) {
	const (
		defaults = `"chart":{"metadata":{"name":"chart"},"values":{"number":3,"string":"3"}}`
		config   = `"config":{"nested":[1.25,9007199254740993,1e3,2E-3]}`
	)

	body := base64.StdEncoding.EncodeToString([]byte(`{"name":"app","namespace":"progress-ns","version":1,"info":{"status":"deployed"},` + defaults + "," + config + "}"))
	api := newProgressPhasesAPI(t)
	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		const key = "sh.helm.release.v1.app.v1"

		s.configMaps[key] = corev1.ConfigMap{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
			ObjectMeta: metav1.ObjectMeta{Name: key, Namespace: "progress-ns"},
			Data:       map[string]string{"release": body},
		}
	})

	colorEnabled := color.Enable
	color.Enable = false
	t.Cleanup(func() { color.Enable = colorEnabled })

	for _, format := range []string{common.OutputFormatJSON, common.OutputFormatYAML} {
		t.Run(format, func(t *testing.T) {
			directory := t.TempDir()
			output, err := os.CreateTemp(directory, "output")
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, output.Close()) })

			stdout := os.Stdout
			os.Stdout = output
			t.Cleanup(func() { os.Stdout = stdout })

			result, err := ReleaseGet(t.Context(), "app", "progress-ns", ReleaseGetOptions{
				KubeConnectionOptions: api.kubeOpts,
				OutputFormat:          format,
				PrintValues:           true,
				ReleaseStorageDriver:  common.ReleaseStorageDriverConfigMaps,
				Revision:              1,
				TempDirPath:           directory,
			})
			require.NoError(t, err)
			assert.Equal(t, map[string]any{
				"number": json.Number("3"), "string": "3",
				"nested": []any{json.Number("1.25"), json.Number("9007199254740993"), json.Number("1e3"), json.Number("2E-3")},
			}, result.Values)

			skipped, err := ReleaseGet(t.Context(), "app", "progress-ns", ReleaseGetOptions{
				KubeConnectionOptions: api.kubeOpts,
				OutputNoPrint:         true,
				ReleaseStorageDriver:  common.ReleaseStorageDriverConfigMaps,
				Revision:              1,
				SkipValues:            true,
				TempDirPath:           directory,
			})
			require.NoError(t, err)
			assert.Empty(t, skipped.Values)

			printed, err := os.ReadFile(output.Name())
			require.NoError(t, err)

			if format == common.OutputFormatJSON {
				var decoded struct {
					Values map[string]json.RawMessage `json:"values"`
				}
				require.NoError(t, json.Unmarshal(printed, &decoded))
				assert.Equal(t, "3", string(decoded.Values["number"]))
				assert.Equal(t, `"3"`, string(decoded.Values["string"]))

				var nested []json.RawMessage
				require.NoError(t, json.Unmarshal(decoded.Values["nested"], &nested))
				assert.Equal(t, []json.RawMessage{[]byte("1.25"), []byte("9007199254740993"), []byte("1e3"), []byte("2E-3")}, nested)

				return
			}

			var decoded struct {
				Values map[string]any `yaml:"values"`
			}
			require.NoError(t, yaml.Unmarshal(printed, &decoded))
			assert.Equal(t, uint64(3), decoded.Values["number"])
			assert.Equal(t, "3", decoded.Values["string"])
			assert.Equal(t, []any{1.25, uint64(9007199254740993), 1000.0, 0.002}, decoded.Values["nested"])
		})
	}
}
