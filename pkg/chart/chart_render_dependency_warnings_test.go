package chart

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/werf/logboek"
	"github.com/werf/nelm/v2/pkg/common"
	"github.com/werf/nelm/v2/pkg/log"
)

func TestRenderChart_DependencyWarningsGoToTheLoggerOfTheContext(t *testing.T) {
	for _, apiVersion := range []string{"v2", "v3"} {
		t.Run(apiVersion, func(t *testing.T) {
			chartPath := writeWerfDataTestChart(t, map[string]string{
				"Chart.yaml":            "apiVersion: " + apiVersion + "\nname: root\nversion: 1.0.0\ndependencies:\n- name: sub\n  version: 1.0.0\n  condition: sub.enabled\n",
				"values.yaml":           "sub:\n  enabled: notabool\n",
				"charts/sub/Chart.yaml": "apiVersion: " + apiVersion + "\nname: sub\nversion: 1.0.0\n",
			})

			logger := &warningsLogger{Logger: log.Default}
			ctx := log.ContextWithLogger(logboek.NewContext(context.Background(), logboek.DefaultLogger()), logger)

			_, err := RenderChart(ctx, chartPath, "rel", "ns", 1, common.DeployTypeInitial, nil, nil, RenderChartOptions{
				LocalKubeVersion: "1.30.0",
				TempDirPath:      t.TempDir(),
			})
			require.NoError(t, err)

			assert.Contains(t, logger.warnings, "returned non-bool value path=sub.enabled chart=sub")
		})
	}
}
