package action

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/werf/nelm/v2/pkg/log"
)

func TestReleaseInstall_ParallelInstallsKeepTheirLoggerAndIdentity(t *testing.T) {
	api := newProgressPhasesAPI(t)
	api.state.RWTransaction(func(s *progressPhasesAPIState) { s.allowApply = true })

	var (
		mu    sync.Mutex
		users = map[string]map[string]bool{}
	)

	api.onRequest = func(r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		for _, name := range []string{"a", "b"} {
			if strings.Contains(r.URL.String(), "-"+name) {
				if users[name] == nil {
					users[name] = map[string]bool{}
				}

				users[name][r.Header.Get("Impersonate-User")] = true
			}
		}
	}

	defaultLogger := newCapturingLogger()
	originalLogger := log.Default
	log.Default = defaultLogger
	t.Cleanup(func() { log.Default = originalLogger })

	loggers := map[string]*capturingLogger{"a": newCapturingLogger(), "b": newCapturingLogger()}

	var wg sync.WaitGroup
	for name, logger := range loggers {
		chartDir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(chartDir, "templates"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(chartDir, "Chart.yaml"), []byte("apiVersion: v2\nname: chart-"+name+"\nversion: 0.1.0\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(chartDir, "templates", "cm.yaml"), []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: resource-"+name+"\n"), 0o600))

		opts := newStuckRevisionInstallOptions(t, api)
		opts.Chart = chartDir
		opts.KubeImpersonateUser = "user-" + name

		wg.Add(1)

		go func() {
			defer wg.Done()

			ctx := log.ContextWithLogger(context.Background(), logger)
			_, err := ReleaseInstall(ctx, "release-"+name, "progress-ns", opts)
			assert.NoError(t, err)
		}()
	}

	wg.Wait()

	for name, other := range map[string]string{"a": "b", "b": "a"} {
		output := loggers[name].output()
		assert.Contains(t, output, "release-"+name)
		assert.Contains(t, output, "resource-"+name)
		assert.NotContains(t, output, "release-"+other)
		assert.NotContains(t, output, "resource-"+other)

		assert.Equal(t, map[string]bool{"user-" + name: true}, users[name], "identities of the requests of release-%s", name)
	}

	assert.Empty(t, defaultLogger.output())
}
