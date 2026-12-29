package chart

import (
	"bytes"
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/werf/logboek"
	"github.com/werf/nelm/v2/pkg/common"
	"github.com/werf/nelm/v2/pkg/helm/pkg/chart/loader"
)

func TestRenderChart_DependencyLogWriterIsNotWrittenConcurrently(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	loader.SetLocalCacheDir("")
	loader.SetServiceDir("")

	writer := &overlapWriter{}
	ctx := logboek.NewContext(context.Background(), logboek.DefaultLogger())

	result, err := RenderChart(ctx, newTestChartWithRemoteDependencies(t, "a", "b"), "rel", "ns", 1, common.DeployTypeInitial, nil, nil, RenderChartOptions{
		DependencyLogWriter: writer,
		LocalKubeVersion:    "1.30.0",
		TempDirPath:         t.TempDir(),
	})
	require.NoError(t, err)

	assert.ElementsMatch(t, []string{"cm-a", "cm-b"}, renderedConfigMapNames(result))
	assert.GreaterOrEqual(t, writer.updates.Load(), int32(2), "an update of each repository is reported")
	assert.False(t, writer.overlapped.Load(), "the repositories of the chart are updated in parallel")
}

func TestRenderChart_ParallelDependencyLoadsOnColdCaches(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	loader.SetLocalCacheDir("")
	loader.SetServiceDir("")

	type render struct {
		chartDir string
		output   bytes.Buffer
	}

	renders := map[string]*render{}
	for _, name := range []string{"a", "b"} {
		renders[name] = &render{chartDir: newTestChartWithRemoteDependencies(t, name)}
	}

	var wg sync.WaitGroup
	for name, r := range renders {
		wg.Add(1)

		go func() {
			defer wg.Done()

			ctx := logboek.NewContext(context.Background(), logboek.DefaultLogger())

			result, err := RenderChart(ctx, r.chartDir, "rel", "ns", 1, common.DeployTypeInitial, nil, nil, RenderChartOptions{
				DependencyLogWriter: &r.output,
				LocalKubeVersion:    "1.30.0",
				TempDirPath:         t.TempDir(),
			})
			if !assert.NoError(t, err) {
				return
			}

			assert.Equal(t, []string{"cm-" + name}, renderedConfigMapNames(result))
		}()
	}

	wg.Wait()

	for name, other := range map[string]string{"a": "b", "b": "a"} {
		assert.Contains(t, renders[name].output.String(), "dep-"+name)
		assert.NotContains(t, renders[name].output.String(), "dep-"+other)
	}
}
