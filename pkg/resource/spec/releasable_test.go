package spec_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/werf/kubedog/pkg/dyntracker/statestore"
	"github.com/werf/nelm/v2/pkg/common"
	helmchart "github.com/werf/nelm/v2/pkg/helm/pkg/chart"
	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	v2chart "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func TestBuildReleasableResourceSpecs_ChartMetadata(t *testing.T) {
	chart, err := helmchart.NewAccessor(&v2chart.Chart{
		Metadata: &v2chart.Metadata{Name: "app"},
		WerfDataFiles: []*chartcommon.File{{Name: ".werf-data/metadata.yaml", Data: []byte(`apiVersion: v2
extraAnnotations: {published: chart, shared: chart}
extraLabels: {published-label: chart}
`)}},
	})
	require.NoError(t, err)

	resources := []*spec.ResourceSpec{spec.NewResourceSpec(&unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata":   map[string]interface{}{"name": "test"},
	}}, "prod", spec.ResourceSpecOptions{})}

	releasable, _, err := spec.BuildReleasableResourceSpecs(context.Background(), "prod", resources, spec.BuildReleasableResourceSpecsOptions{
		Chart:            chart,
		ExtraAnnotations: map[string]string{"shared": "caller"},
	})
	require.NoError(t, err)

	require.Len(t, releasable, 1)
	require.Equal(t, map[string]string{"published": "chart", "shared": "caller"}, releasable[0].Unstruct.GetAnnotations())
	require.Equal(t, map[string]string{"published-label": "chart"}, releasable[0].Unstruct.GetLabels())
	require.Empty(t, resources[0].Unstruct.GetAnnotations())
}

func TestSetHelmCompatibleTracking(t *testing.T) {
	defaultFailMode := string(statestore.IgnoreAndContinueDeployProcess)
	defaultTrackTermination := string(statestore.NonBlocking)

	tests := []struct {
		name     string
		input    map[string]string
		expected map[string]string
	}{
		{
			name:  "injects both defaults when neither key is set",
			input: nil,
			expected: map[string]string{
				common.AnnotationKeyHumanFailMode:             defaultFailMode,
				common.AnnotationKeyHumanTrackTerminationMode: defaultTrackTermination,
			},
		},
		{
			name: "preserves both user-set values",
			input: map[string]string{
				common.AnnotationKeyHumanFailMode:             string(statestore.FailWholeDeployProcessImmediately),
				common.AnnotationKeyHumanTrackTerminationMode: string(statestore.WaitUntilResourceReady),
			},
			expected: map[string]string{
				common.AnnotationKeyHumanFailMode:             string(statestore.FailWholeDeployProcessImmediately),
				common.AnnotationKeyHumanTrackTerminationMode: string(statestore.WaitUntilResourceReady),
			},
		},
		{
			name: "preserves fail-mode override and injects track-termination default",
			input: map[string]string{
				common.AnnotationKeyHumanFailMode: string(statestore.FailWholeDeployProcessImmediately),
			},
			expected: map[string]string{
				common.AnnotationKeyHumanFailMode:             string(statestore.FailWholeDeployProcessImmediately),
				common.AnnotationKeyHumanTrackTerminationMode: defaultTrackTermination,
			},
		},
		{
			name: "preserves track-termination override and injects fail-mode default",
			input: map[string]string{
				common.AnnotationKeyHumanTrackTerminationMode: string(statestore.WaitUntilResourceReady),
			},
			expected: map[string]string{
				common.AnnotationKeyHumanFailMode:             defaultFailMode,
				common.AnnotationKeyHumanTrackTerminationMode: string(statestore.WaitUntilResourceReady),
			},
		},
		{
			name: "treats empty values as user overrides",
			input: map[string]string{
				common.AnnotationKeyHumanFailMode:             "",
				common.AnnotationKeyHumanTrackTerminationMode: "",
			},
			expected: map[string]string{
				common.AnnotationKeyHumanFailMode:             "",
				common.AnnotationKeyHumanTrackTerminationMode: "",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			obj := &unstructured.Unstructured{Object: map[string]interface{}{
				"apiVersion": "v1",
				"kind":       "ConfigMap",
				"metadata": map[string]interface{}{
					"name": "test",
				},
			}}
			if tt.input != nil {
				obj.SetAnnotations(tt.input)
			}

			spec.SetHelmCompatibleTracking(obj)

			annos := obj.GetAnnotations()
			require.Equal(t, tt.expected[common.AnnotationKeyHumanFailMode], annos[common.AnnotationKeyHumanFailMode])
			require.Equal(t, tt.expected[common.AnnotationKeyHumanTrackTerminationMode], annos[common.AnnotationKeyHumanTrackTerminationMode])
		})
	}
}

func TestSetHelmCompatibleTracking_Hooks(t *testing.T) {
	for _, tt := range []struct {
		kind       string
		hook       bool
		wantExempt bool
	}{
		{kind: "Job", hook: true, wantExempt: true},
		{kind: "Pod", hook: true, wantExempt: true},
		{kind: "ConfigMap", hook: true},
		{kind: "Job"},
	} {
		t.Run(fmt.Sprintf("%s hook=%v", tt.kind, tt.hook), func(t *testing.T) {
			obj := &unstructured.Unstructured{Object: map[string]interface{}{
				"apiVersion": "v1",
				"kind":       tt.kind,
				"metadata":   map[string]interface{}{"name": "test"},
			}}
			if tt.hook {
				obj.SetAnnotations(map[string]string{"helm.sh/hook": "pre-install"})
			}

			spec.SetHelmCompatibleTracking(obj)

			require.Equal(t, tt.wantExempt, !lo.HasKey(obj.GetAnnotations(), common.AnnotationKeyHumanTrackTerminationMode))
			require.Equal(t, tt.wantExempt, !lo.HasKey(obj.GetAnnotations(), common.AnnotationKeyHumanFailMode))
		})
	}
}
