package chart

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/werf/logboek"
	"github.com/werf/nelm/v2/pkg/common"
	"github.com/werf/nelm/v2/pkg/helm/intern/resolver"
	"github.com/werf/nelm/v2/pkg/helm/pkg/chart/loader"
	v2chart "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	v2loader "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2/loader"
	v2util "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2/util"
	repo "github.com/werf/nelm/v2/pkg/helm/pkg/repo/v1"
)

// overlapWriter records whether a write started before the previous one returned.
type overlapWriter struct {
	mu         sync.Mutex
	overlapped atomic.Bool
	updates    atomic.Int32
}

func (w *overlapWriter) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("Successfully got an update")) {
		w.updates.Add(1)
	}

	if !w.mu.TryLock() {
		w.overlapped.Store(true)

		return len(p), nil
	}
	defer w.mu.Unlock()

	time.Sleep(100 * time.Millisecond)

	return len(p), nil
}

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

// newTestChartWithRemoteDependencies returns a chart depending on a chart "dep-<name>" for each of
// names, which has a ConfigMap "cm-<name>" and is locked to a chart repository of its own.
func newTestChartWithRemoteDependencies(t *testing.T, names ...string) string {
	t.Helper()

	var deps []*v2chart.Dependency

	requirements, locked := "", ""
	for _, name := range names {
		repoDir := t.TempDir()
		server := httptest.NewServer(http.FileServer(http.Dir(repoDir)))
		t.Cleanup(server.Close)

		depDir := writeWerfDataTestChart(t, map[string]string{
			"Chart.yaml":        "apiVersion: v2\nname: dep-" + name + "\nversion: 0.1.0\n",
			"templates/cm.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm-" + name + "\n",
		})
		depChart, err := v2loader.Load(context.Background(), depDir)
		require.NoError(t, err)
		_, err = v2util.Save(depChart, repoDir)
		require.NoError(t, err)

		index, err := repo.IndexDirectory(repoDir, server.URL)
		require.NoError(t, err)
		require.NoError(t, index.WriteFile(filepath.Join(repoDir, "index.yaml"), 0o644))

		deps = append(deps, &v2chart.Dependency{Name: "dep-" + name, Version: "0.1.0", Repository: server.URL})
		requirements += fmt.Sprintf("- name: dep-%s\n  version: 0.1.0\n  repository: %s\n", name, server.URL)
		locked += fmt.Sprintf("- name: dep-%s\n  repository: %s\n  version: 0.1.0\n", name, server.URL)
	}

	digest, err := resolver.HashReq(deps, deps)
	require.NoError(t, err)

	return writeWerfDataTestChart(t, map[string]string{
		"Chart.yaml": "apiVersion: v2\nname: root\nversion: 1.0.0\ndependencies:\n" + requirements,
		"Chart.lock": fmt.Sprintf("dependencies:\n%sdigest: %s\ngenerated: \"2024-01-01T00:00:00Z\"\n", locked, digest),
	})
}
