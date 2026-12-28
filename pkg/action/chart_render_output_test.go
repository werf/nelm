package action

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func TestChartRender_Output(t *testing.T) {
	outputPath := filepath.Join(t.TempDir(), "manifests.yaml")

	_, err := ChartRender(context.Background(), ChartRenderOptions{
		Chart:                   "./testdata/render-pipeline/chart",
		ExtraAnnotations:        map[string]string{"caller-annotation": "a", "shared-annotation": "caller"},
		ExtraLabels:             map[string]string{"caller-label": "l"},
		ExtraRuntimeAnnotations: map[string]string{"caller-runtime-annotation": "r"},
		ExtraRuntimeLabels:      map[string]string{"caller-runtime-label": "r"},
		LegacyPatches: spec.Patches{Render: []spec.Patch{{
			Match: spec.ResourceMatcher{Kinds: []string{"Secret"}},
			Patch: `.stringData.patched = "yes"`,
		}}},
		OutputFilePath:     outputPath,
		ReleaseName:        "pipeline",
		ReleaseNamespace:   "prod",
		ShowStandaloneCRDs: true,
	})
	require.NoError(t, err)

	got, err := os.ReadFile(outputPath)
	require.NoError(t, err)

	want, err := os.ReadFile("testdata/render-pipeline/manifests.golden")
	require.NoError(t, err)

	assert.Equal(t, string(want), string(got))
}
