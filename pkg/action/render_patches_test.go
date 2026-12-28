package action

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func TestActionsApplyRenderPatches(t *testing.T) {
	api := newProgressPhasesAPI(t)
	chartPath := newChartRenderInstallChart(t, api)
	installOpts := newChartRenderInstallOptions(t, api, chartPath, nil)
	patches := spec.Patches{Render: []spec.Patch{{
		Match: spec.ResourceMatcher{Kinds: []string{"ConfigMap"}},
		Patch: `error("render patch applied")`,
	}}}

	t.Run("lint", func(t *testing.T) {
		require.ErrorContains(t, ChartLint(newChartRenderInstallContext(t), ChartLintOptions{
			KubeConnectionOptions:     api.kubeOpts,
			Chart:                     chartPath,
			LegacyPatches:             patches,
			ReleaseName:               "progress-release",
			ReleaseNamespace:          "progress-ns",
			ReleaseStorageDriver:      "configmap",
			Remote:                    true,
			ResourceValidationOptions: installOpts.ResourceValidationOptions,
			TempDirPath:               t.TempDir(),
		}), "render patch applied")
	})

	t.Run("plan install", func(t *testing.T) {
		_, err := ReleasePlanInstall(newChartRenderInstallContext(t), "progress-release", "progress-ns", ReleasePlanInstallOptions{
			KubeConnectionOptions:        api.kubeOpts,
			ReleaseInstallRuntimeOptions: installOpts.ReleaseInstallRuntimeOptions,
			Chart:                        chartPath,
			LegacyPatches:                patches,
			TempDirPath:                  t.TempDir(),
		})
		require.ErrorContains(t, err, "render patch applied")
	})

	t.Run("install", func(t *testing.T) {
		opts := installOpts
		opts.LegacyPatches = patches

		_, err := ReleaseInstall(newChartRenderInstallContext(t), "progress-release", "progress-ns", opts)
		require.ErrorContains(t, err, "render patch applied")
	})
}
