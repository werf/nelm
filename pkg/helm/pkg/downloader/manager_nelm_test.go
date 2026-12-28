package downloader

import (
	"context"
	"fmt"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	chart "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	"github.com/werf/nelm/v2/pkg/helm/pkg/cli"
	"github.com/werf/nelm/v2/pkg/helm/pkg/getter"
	"github.com/werf/nelm/v2/pkg/log"
)

type infoRecorder struct {
	log.Logger

	messages []string
}

func (l *infoRecorder) Info(_ context.Context, format string, a ...interface{}) {
	l.messages = append(l.messages, fmt.Sprintf(format, a...))
}

func TestManager_DependencyDownloadLogsThroughTheLoggerOfTheContext(t *testing.T) {
	srv, registryClient := newPinTestRegistry(t)
	pushPinTestChart(t, registryClient, srv.RegistryURL+"/u/test/app:1.2.3", "1.2.3", false)

	contentCache := t.TempDir()
	m := &Manager{
		Out:            io.Discard,
		ChartPath:      t.TempDir(),
		Getters:        getter.All(&cli.EnvSettings{ContentCache: contentCache}),
		ContentCache:   contentCache,
		RegistryClient: registryClient,
	}

	logger := &infoRecorder{Logger: log.Default}

	require.NoError(t, m.downloadAll(log.ContextWithLogger(context.Background(), logger), []*chart.Dependency{
		{Name: "app", Version: "1.2.3", Repository: "oci://" + srv.RegistryURL + "/u/test"},
	}))

	require.Len(t, logger.messages, 1)
	assert.Contains(t, logger.messages[0], "Resolved chart ")
}
