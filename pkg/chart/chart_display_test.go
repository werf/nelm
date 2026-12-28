package chart

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	helmchart "github.com/werf/nelm/v2/pkg/helm/pkg/chart"
	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	v2chart "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func TestBuildDisplayResourceSpecs(t *testing.T) {
	chrt, err := helmchart.NewAccessor(&v2chart.Chart{
		Metadata: &v2chart.Metadata{Name: "app"},
		WerfDataFiles: []*chartcommon.File{{Name: ".werf-data/metadata.yaml", Data: []byte(`apiVersion: v2
extraAnnotations: {stored: chart}
extraRuntimeAnnotations: {published: chart, shared: chart}
`)}},
	})
	require.NoError(t, err)

	rendered := &RenderChartResult{Chart: chrt, ResourceSpecs: []*spec.ResourceSpec{spec.NewResourceSpec(&unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata":   map[string]interface{}{"name": "test"},
	}}, "prod", spec.ResourceSpecOptions{})}}

	got, err := BuildDisplayResourceSpecs(context.Background(), rendered, "prod", BuildDisplayResourceSpecsOptions{
		RuntimeAnnotations: map[string]string{"shared": "caller"},
		RuntimeLabels:      map[string]string{"caller-label": "caller"},
	})
	require.NoError(t, err)

	require.Len(t, got, 1)
	assert.Equal(t, map[string]string{"published": "chart", "shared": "caller"}, got[0].Unstruct.GetAnnotations())
	assert.Equal(t, map[string]string{"caller-label": "caller"}, got[0].Unstruct.GetLabels())
	assert.Empty(t, rendered.ResourceSpecs[0].Unstruct.GetAnnotations())
	assert.Empty(t, rendered.ResourceSpecs[0].Unstruct.GetLabels())
}
