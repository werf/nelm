package action

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/werf/logboek"
	"github.com/werf/nelm/v2/pkg/common"
	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/release"
)

func TestApplyReleaseListOptionsDefaultsRejectsInvalidSelector(t *testing.T) {
	_, err := applyReleaseListOptionsDefaults(ReleaseListOptions{TempDirPath: t.TempDir(), ReleaseLabelSelector: "team in ("}, t.TempDir())
	require.ErrorContains(t, err, "selector")
}

func TestBuildReleaseHistoryOutputTable_RevisionWithoutDetails(t *testing.T) {
	result := &ReleaseHistoryResultV1{Releases: []*ReleaseHistoryResultRelease{
		{Name: "a", Namespace: "ns", Revision: 1, Status: helmreleasestatus.StatusFailed},
	}}
	require.NotPanics(t, func() { buildReleaseHistoryOutputTable(context.Background(), result).Render() })
}

func TestBuildReleaseHistoryResult(t *testing.T) {
	ctx := logboek.NewContext(context.Background(), logboek.NewLogger(io.Discard, io.Discard))
	withoutChart := newLatestRevisionSummary("ns", "myrel", 2)
	withoutChart.ChartName, withoutChart.ChartVersion, withoutChart.AppVersion = "", "", ""
	storage := &latestReleaseListStorager{historySummaries: []release.MetadataWithSummary{
		newLatestRevisionSummary("ns", "myrel", 1),
		withoutChart,
		{Metadata: release.Metadata{Namespace: "ns", Name: "myrel", Version: 3, Status: "failed"}, DecodeErr: release.ErrReleaseUndecodable},
	}}

	result, err := buildReleaseHistoryResult(ctx, storage, "myrel", "ns", 5)
	require.NoError(t, err)
	assert.Equal(t, "myrel", storage.historyName)
	assert.Equal(t, 5, storage.historyLimit)
	require.Len(t, result.Releases, 3)

	assert.Equal(t, &ReleaseHistoryResultChart{AppVersion: "4.5.6", Name: "mychart", Version: "1.2.3"}, result.Releases[0].Chart)
	assert.Equal(t, map[string]string{"managed-by": "deckhouse"}, result.Releases[0].Annotations)
	require.NotNil(t, result.Releases[0].DeployedAt)

	assert.Nil(t, result.Releases[1].Chart)
	require.NotNil(t, result.Releases[1].DeployedAt)

	assert.Equal(t, &ReleaseHistoryResultRelease{Name: "myrel", Namespace: "ns", Revision: 3, Status: helmreleasestatus.StatusFailed}, result.Releases[2])
	require.NotPanics(t, func() { buildReleaseHistoryOutputTable(ctx, result).Render() })

	_, err = buildReleaseHistoryResult(ctx, &latestReleaseListStorager{err: errors.New("connection refused")}, "myrel", "ns", 0)
	require.ErrorContains(t, err, "connection refused")
}

func TestBuildReleaseHistoryResultEmptySelection(t *testing.T) {
	storage := &latestReleaseListStorager{}
	_, err := buildReleaseHistoryResult(t.Context(), storage, "myrel", "ns", 1)
	require.Equal(t, &ReleaseNotFoundError{ReleaseName: "myrel", ReleaseNamespace: "ns"}, err)

	storage.historySummaries = []release.MetadataWithSummary{}
	result, err := buildReleaseHistoryResult(t.Context(), storage, "myrel", "ns", 1)
	require.NoError(t, err)
	assert.Equal(t, []*ReleaseHistoryResultRelease{}, result.Releases)
}

func TestBuildReleaseListResultBackendError(t *testing.T) {
	backendErr := errors.New("connection refused")
	_, err := buildReleaseListResult(context.Background(), &latestReleaseListStorager{err: backendErr}, "")
	require.ErrorIs(t, err, backendErr)

	_, err = buildReleaseListResultFromMetadata(context.Background(), &latestReleaseListStorager{err: backendErr}, ReleaseListOptions{OutputNoPrint: true})
	require.ErrorIs(t, err, backendErr)
}

func TestBuildReleaseListResultEmpty(t *testing.T) {
	result, err := buildReleaseListResult(context.Background(), &latestReleaseListStorager{}, "")
	require.NoError(t, err)

	data, err := json.Marshal(result)
	require.NoError(t, err)
	assert.JSONEq(t, `{"apiVersion":"v2","releases":[]}`, string(data))
}

func TestBuildReleaseListResultFromMetadataCachesUndecodable(t *testing.T) {
	ctx := context.Background()
	storage := newMetadataReleaseListStorager([]release.Metadata{{Namespace: "ns", Name: "a", Version: 1}}, nil, fmt.Errorf("decode: %w", release.ErrReleaseUndecodable))

	result, err := buildReleaseListResultFromMetadata(ctx, storage, ReleaseListOptions{OutputNoPrint: true})
	require.NoError(t, err)

	for range 2 {
		_, err = result.Releases[0].Chart(ctx)
		require.ErrorIs(t, err, release.ErrReleaseUndecodable)
	}

	assert.Len(t, storage.loadedRevisions(), 1)
}

func TestBuildReleaseListResultFromMetadataLoadsOnce(t *testing.T) {
	ctx := context.Background()
	storage := newMetadataReleaseListStorager([]release.Metadata{
		{Namespace: "ns", Name: "a", Version: 2, Status: "deployed"},
		{Namespace: "ns", Name: "b", Version: 1, Status: "failed"},
	}, map[string]*release.ReleaseSummary{"ns/a": newTestReleaseSummary(), "ns/b": newTestReleaseSummary()})

	result, err := buildReleaseListResultFromMetadata(ctx, storage, ReleaseListOptions{OutputNoPrint: true, ReleaseLabelSelector: "packageChecksum"})
	require.NoError(t, err)
	assert.Equal(t, "packageChecksum", storage.selector)
	assert.Empty(t, storage.loadedRevisions())

	data, err := json.Marshal(result)
	require.NoError(t, err)
	assert.JSONEq(t, `{"apiVersion":"v2","releases":[{"name":"a","namespace":"ns","revision":2,"status":"deployed","deployedAt":null,"annotations":null,"chart":null},{"name":"b","namespace":"ns","revision":1,"status":"failed","deployedAt":null,"annotations":null,"chart":null}]}`, string(data))
	assert.Empty(t, storage.loadedRevisions())

	rel := result.Releases[0]

	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			annotations, err := rel.Annotations(ctx)
			assert.NoError(t, err)
			assert.Equal(t, map[string]string{"managed-by": "deckhouse"}, annotations)
		}()
	}

	wg.Wait()

	_, err = rel.Chart(ctx)
	require.NoError(t, err)
	_, err = rel.DeployedAt(ctx)
	require.NoError(t, err)
	assert.Equal(t, []release.Metadata{{Namespace: "ns", Name: "a", Version: 2, Status: "deployed"}}, storage.loadedRevisions())

	annotations, err := rel.Annotations(ctx)
	require.NoError(t, err)

	annotations["managed-by"] = "changed"

	data, err = json.Marshal(rel)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"managed-by":"deckhouse"`)
}

func TestBuildReleaseListResultFromMetadataRetriesTransientErrors(t *testing.T) {
	ctx := context.Background()
	transient := errors.New("connection refused")
	storage := newMetadataReleaseListStorager([]release.Metadata{{Namespace: "ns", Name: "a", Version: 1}}, map[string]*release.ReleaseSummary{"ns/a": newTestReleaseSummary()}, transient, release.ErrReleaseNotFound)

	result, err := buildReleaseListResultFromMetadata(ctx, storage, ReleaseListOptions{OutputNoPrint: true})
	require.NoError(t, err)

	rel := result.Releases[0]

	_, err = rel.Annotations(ctx)
	require.ErrorIs(t, err, transient)
	_, err = rel.Annotations(ctx)
	require.ErrorIs(t, err, release.ErrReleaseNotFound)
	_, err = rel.Annotations(ctx)
	require.NoError(t, err)
	_, err = rel.Annotations(ctx)
	require.NoError(t, err)
	assert.Len(t, storage.loadedRevisions(), 3)
}

func TestBuildReleaseListResultMetadataAnnotationsOnlyForLibrary(t *testing.T) {
	for _, outputNoPrint := range []bool{true, false} {
		name := "table"
		if outputNoPrint {
			name = "library"
		}

		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			annotations := map[string]string{"werf.io/release-version": "v1", "team": "platform"}
			storage := newMetadataReleaseListStorager([]release.Metadata{{Name: "app", Namespace: "ns", Version: 1, Status: "deployed", Annotations: annotations}}, nil)
			result, err := buildReleaseListResultFromMetadata(ctx, storage, ReleaseListOptions{
				OutputFormat: common.OutputFormatTable, OutputNoPrint: outputNoPrint, LegacyMetadataOnly: true, ReleaseLabelSelector: "packageChecksum",
			})
			require.NoError(t, err)
			require.Len(t, result.Releases, 1)
			assert.Equal(t, !outputNoPrint, storage.skipAnnotations)
			assert.Equal(t, "packageChecksum", storage.selector)
			assert.Empty(t, storage.loadedRevisions())
			assert.Equal(t, "app", result.Releases[0].Name)
			assert.Equal(t, "ns", result.Releases[0].Namespace)
			assert.Equal(t, 1, result.Releases[0].Revision)
			assert.Equal(t, helmreleasestatus.StatusDeployed, result.Releases[0].Status)

			if outputNoPrint {
				actual, err := result.Releases[0].Annotations(ctx)
				require.NoError(t, err)
				assert.Equal(t, annotations, actual)
				assert.Empty(t, storage.loadedRevisions())
			} else {
				data, err := json.Marshal(result.Releases[0])
				require.NoError(t, err)

				var output map[string]any
				require.NoError(t, json.Unmarshal(data, &output))
				assert.Nil(t, output["annotations"])
				assert.Empty(t, storage.loadedRevisions())
			}
		})
	}
}

func TestBuildReleaseListResultProjectsStorageSummaries(t *testing.T) {
	ctx := context.Background()
	storage := &latestReleaseListStorager{latestSummaries: []release.MetadataWithSummary{
		newLatestRevisionSummary("a", "other", 1),
		newLatestRevisionSummary("a", "same", 10),
		newLatestRevisionSummary("z", "same", 3),
	}}

	result, err := buildReleaseListResult(ctx, storage, "packageChecksum")
	require.NoError(t, err)
	assert.Equal(t, "packageChecksum", storage.selector)
	assert.Equal(t, "v2", result.APIVersion)
	require.Len(t, result.Releases, 3)
	assert.Equal(t, []string{"a/other/1", "a/same/10", "z/same/3"}, lo.Map(result.Releases, func(rel *ReleaseListResultRelease, _ int) string {
		return fmt.Sprintf("%s/%s/%d", rel.Namespace, rel.Name, rel.Revision)
	}))

	for _, rel := range result.Releases {
		annotations, err := rel.Annotations(ctx)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"managed-by": "deckhouse"}, annotations)

		chart, err := rel.Chart(ctx)
		require.NoError(t, err)
		assert.Equal(t, &ReleaseListResultChart{AppVersion: "4.5.6", Name: "mychart", Version: "1.2.3"}, chart)

		deployedAt, err := rel.DeployedAt(ctx)
		require.NoError(t, err)
		assert.Equal(t, 0, deployedAt.Unix-int(time.Time{}.Unix()))
	}

	assert.Empty(t, storage.loadedRevisions())
}

func TestBuildReleaseListResultUndecodableLatest(t *testing.T) {
	ctx := logboek.NewContext(context.Background(), logboek.NewLogger(io.Discard, io.Discard))
	storage := &latestReleaseListStorager{latestSummaries: []release.MetadataWithSummary{
		{Metadata: release.Metadata{Namespace: "ns", Name: "myrel", Version: 2, Status: "failed"}, DecodeErr: release.ErrReleaseUndecodable},
	}}

	result, err := buildReleaseListResult(ctx, storage, "")
	require.NoError(t, err)
	require.Len(t, result.Releases, 1)

	rel := result.Releases[0]
	assert.Equal(t, 2, rel.Revision)
	assert.Equal(t, helmreleasestatus.StatusFailed, rel.Status)

	_, err = rel.Annotations(ctx)
	require.ErrorIs(t, err, release.ErrReleaseUndecodable)
	_, err = rel.Chart(ctx)
	require.ErrorIs(t, err, release.ErrReleaseUndecodable)
	_, err = rel.DeployedAt(ctx)
	require.ErrorIs(t, err, release.ErrReleaseUndecodable)

	data, err := json.Marshal(rel)
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"myrel","namespace":"ns","revision":2,"status":"failed","deployedAt":null,"annotations":null,"chart":null}`, string(data))
}

func TestListsReleasesByMetadata(t *testing.T) {
	for _, tt := range []struct {
		opts     ReleaseListOptions
		expected bool
	}{
		{opts: ReleaseListOptions{OutputFormat: common.OutputFormatTable}, expected: true},
		{opts: ReleaseListOptions{OutputFormat: common.OutputFormatJSON}, expected: false},
		{opts: ReleaseListOptions{OutputFormat: common.OutputFormatYAML}, expected: false},
		{opts: ReleaseListOptions{OutputFormat: common.OutputFormatTable, OutputNoPrint: true}, expected: false},
		{opts: ReleaseListOptions{OutputFormat: common.OutputFormatJSON, LegacyMetadataOnly: true}, expected: false},
		{opts: ReleaseListOptions{OutputFormat: common.OutputFormatYAML, LegacyMetadataOnly: true}, expected: false},
		{opts: ReleaseListOptions{OutputFormat: common.OutputFormatTable, LegacyMetadataOnly: true}, expected: true},
		{opts: ReleaseListOptions{OutputFormat: common.OutputFormatTable, OutputNoPrint: true, LegacyMetadataOnly: true}, expected: true},
	} {
		assert.Equal(t, tt.expected, listsReleasesByMetadata(tt.opts), "%+v", tt.opts)
	}
}

func TestReleaseListKeepsHealthyReleaseWithDeletingLatest(t *testing.T) {
	api := newProgressPhasesAPI(t)

	const namespace = "progress-ns"

	ctx := logboek.NewContext(t.Context(), logboek.NewLogger(io.Discard, io.Discard))

	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		for _, name := range []string{"healthy", "held"} {
			key := fmt.Sprintf("sh.helm.release.v1.%s.v1", name)
			body := fmt.Sprintf(`{"name":%q,"namespace":%q,"version":1,"info":{"status":"deployed"},"chart":{"metadata":{"name":"chart"}}}`, name, namespace)

			cm := corev1.ConfigMap{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
				ObjectMeta: metav1.ObjectMeta{
					Name: key, Namespace: namespace,
					Labels: map[string]string{"owner": "helm", "name": name, "version": "1", "status": "deployed"},
				},
				Data: map[string]string{"release": base64.StdEncoding.EncodeToString([]byte(body))},
			}
			if name == "held" {
				cm.DeletionTimestamp = lo.ToPtr(metav1.Now())
				cm.Finalizers = []string{"test.nelm.io/hold"}
			}

			s.configMaps[key] = cm
		}
	})

	const (
		healthyGet = "GET /api/v1/namespaces/progress-ns/configmaps/sh.helm.release.v1.healthy.v1"
		heldGet    = "GET /api/v1/namespaces/progress-ns/configmaps/sh.helm.release.v1.held.v1"
	)
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("metadata-only=%t", legacy), func(t *testing.T) {
			api.state.RWTransaction(func(s *progressPhasesAPIState) { s.requests = nil })
			result, err := ReleaseList(ctx, ReleaseListOptions{
				KubeConnectionOptions: api.kubeOpts,
				LegacyMetadataOnly:    legacy,
				OutputNoPrint:         true,
				ReleaseNamespace:      namespace,
				ReleaseStorageDriver:  common.ReleaseStorageDriverConfigMaps,
				TempDirPath:           t.TempDir(),
			})
			require.NoError(t, err)
			require.Len(t, result.Releases, 2)
			assert.Equal(t, "healthy", result.Releases[0].Name)
			assert.Equal(t, "held", result.Releases[1].Name)

			api.state.RTransaction(func(s *progressPhasesAPIState) {
				assert.NotContains(t, s.requests, healthyGet)
			})

			chart, err := result.Releases[0].Chart(ctx)
			require.NoError(t, err)
			assert.Equal(t, "chart", chart.Name)

			_, err = result.Releases[1].Chart(ctx)
			require.ErrorIs(t, err, release.ErrRevisionDeleting)
			require.ErrorContains(t, err, "sh.helm.release.v1.held.v1")
			api.state.RTransaction(func(s *progressPhasesAPIState) {
				assert.Equal(t, legacy, lo.Contains(s.requests, healthyGet))
				assert.NotContains(t, s.requests, heldGet)
			})
		})
	}
}

func TestReleaseListResultMarshalsEagerDetails(t *testing.T) {
	entry := newLatestRevisionSummary("ns", "myrel", 1)
	entry.DeployedAt = time.Unix(1735689600, 0).UTC()

	result, err := buildReleaseListResult(context.Background(), &latestReleaseListStorager{latestSummaries: []release.MetadataWithSummary{entry}}, "")
	require.NoError(t, err)

	data, err := json.Marshal(result)
	require.NoError(t, err)
	assert.JSONEq(t, `{"apiVersion":"v2","releases":[{"name":"myrel","namespace":"ns","revision":1,"status":"deployed","deployedAt":{"human":"2025-01-01 00:00:00 +0000 UTC","unix":1735689600},"annotations":{"managed-by":"deckhouse"},"chart":{"name":"mychart","version":"1.2.3","appVersion":"4.5.6"}}]}`, string(data))

	yamlData, err := yaml.Marshal(result)
	require.NoError(t, err)
	assert.Contains(t, string(yamlData), "managed-by: deckhouse")
	assert.Contains(t, string(yamlData), "appVersion: 4.5.6")
	assert.Contains(t, string(yamlData), "apiVersion: v2")
}

func TestReleaseListResultReleaseCancelledReaderLetsWaiterRead(t *testing.T) {
	storage := newMetadataReleaseListStorager([]release.Metadata{{Namespace: "ns", Name: "a", Version: 1}}, map[string]*release.ReleaseSummary{"ns/a": newTestReleaseSummary()})
	storage.loadGate, storage.loadStarted = make(chan struct{}), make(chan struct{}, 10)

	result, err := buildReleaseListResultFromMetadata(context.Background(), storage, ReleaseListOptions{OutputNoPrint: true})
	require.NoError(t, err)

	rel := result.Releases[0]

	readerCtx, cancelReader := context.WithCancel(context.Background())

	readerDone := make(chan error, 1)
	go func() {
		_, err := rel.Chart(readerCtx)
		readerDone <- err
	}()

	<-storage.loadStarted

	waiterDone := make(chan error, 1)
	go func() {
		_, err := rel.Annotations(context.Background())
		waiterDone <- err
	}()

	cancelReader()
	require.ErrorIs(t, <-readerDone, context.Canceled)

	<-storage.loadStarted
	close(storage.loadGate)
	require.NoError(t, <-waiterDone)
}

func TestReleaseListResultReleaseEmptyMetadataAnnotationsReadNoBody(t *testing.T) {
	ctx := context.Background()
	annotations := map[string]string{"werf.io/release-version": "v1"}
	storage := newMetadataReleaseListStorager([]release.Metadata{{Namespace: "ns", Name: "a", Version: 1, Annotations: annotations}}, nil)
	result, err := buildReleaseListResultFromMetadata(ctx, storage, ReleaseListOptions{OutputNoPrint: true})
	require.NoError(t, err)

	actual, err := result.Releases[0].Annotations(ctx)
	require.NoError(t, err)
	assert.Equal(t, annotations, actual)
	assert.Empty(t, storage.loadedRevisions())
}

func TestReleaseListResultReleaseMarshalsByValue(t *testing.T) {
	entry := newLatestRevisionSummary("ns", "myrel", 1)
	result, err := buildReleaseListResult(context.Background(), &latestReleaseListStorager{latestSummaries: []release.MetadataWithSummary{entry}}, "")
	require.NoError(t, err)

	byPointer, err := json.Marshal(result.Releases[0])
	require.NoError(t, err)

	byValue, err := json.Marshal(*result.Releases[0])
	require.NoError(t, err)
	assert.JSONEq(t, string(byPointer), string(byValue))
	assert.Contains(t, string(byValue), `"managed-by":"deckhouse"`)

	yamlByValue, err := yaml.Marshal(*result.Releases[0])
	require.NoError(t, err)
	assert.Contains(t, string(yamlByValue), "managed-by: deckhouse")
}

func TestReleaseListResultReleaseMetadataAnnotationsReadNoBody(t *testing.T) {
	ctx := context.Background()
	annotations := map[string]string{"werf.io/release-version": "v1", "team": "platform"}
	storage := newMetadataReleaseListStorager([]release.Metadata{{Namespace: "ns", Name: "a", Version: 1, Annotations: annotations}}, nil, release.ErrReleaseUndecodable)
	result, err := buildReleaseListResultFromMetadata(ctx, storage, ReleaseListOptions{OutputNoPrint: true})
	require.NoError(t, err)

	actual, err := result.Releases[0].Annotations(ctx)
	require.NoError(t, err)
	assert.Equal(t, annotations, actual)
	assert.Empty(t, storage.loadedRevisions())

	actual["team"] = "changed"

	_, err = result.Releases[0].Chart(ctx)
	require.ErrorIs(t, err, release.ErrReleaseUndecodable)
	actual, err = result.Releases[0].Annotations(ctx)
	require.NoError(t, err)
	assert.Equal(t, "platform", actual["team"])
	assert.Len(t, storage.loadedRevisions(), 1)

	data, err := json.Marshal(result)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"team":"platform"`)
	assert.Contains(t, string(data), `"chart":null`)
}

func TestReleaseListResultReleaseMetadataAnnotationsSurviveBrokenBody(t *testing.T) {
	ctx := logboek.NewContext(context.Background(), logboek.NewLogger(io.Discard, io.Discard))
	annotations := map[string]string{"werf.io/release-version": "v1", "team": "platform"}
	summary := release.MetadataWithSummary{Metadata: release.Metadata{Namespace: "ns", Name: "a", Version: 1, Annotations: annotations}, DecodeErr: release.ErrReleaseUndecodable}
	storage := &latestReleaseListStorager{latestSummaries: []release.MetadataWithSummary{summary}, historySummaries: []release.MetadataWithSummary{summary}}
	result, err := buildReleaseListResult(ctx, storage, "")
	require.NoError(t, err)

	actual, err := result.Releases[0].Annotations(ctx)
	require.NoError(t, err)
	assert.Equal(t, annotations, actual)

	_, err = result.Releases[0].DeployedAt(ctx)
	require.ErrorIs(t, err, release.ErrReleaseUndecodable)

	history, err := buildReleaseHistoryResult(ctx, storage, "a", "ns", 0)
	require.NoError(t, err)
	require.Len(t, history.Releases, 1)
	assert.Equal(t, annotations, history.Releases[0].Annotations)
	assert.Nil(t, history.Releases[0].Chart)
}

func TestReleaseListResultReleaseNotFromList(t *testing.T) {
	rel := &ReleaseListResultRelease{Name: "a", Namespace: "ns"}

	_, err := rel.Annotations(context.Background())
	require.ErrorContains(t, err, "not returned by ReleaseList")

	data, err := json.Marshal(rel)
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"a","namespace":"ns","revision":0,"status":"","deployedAt":null,"annotations":null,"chart":null}`, string(data))
}

func TestReleaseListResultReleaseWaiterHonoursItsContext(t *testing.T) {
	storage := newMetadataReleaseListStorager([]release.Metadata{{Namespace: "ns", Name: "a", Version: 1}}, map[string]*release.ReleaseSummary{"ns/a": newTestReleaseSummary()})
	storage.loadGate, storage.loadStarted = make(chan struct{}), make(chan struct{}, 10)

	result, err := buildReleaseListResultFromMetadata(context.Background(), storage, ReleaseListOptions{OutputNoPrint: true})
	require.NoError(t, err)

	rel := result.Releases[0]

	loaderDone := make(chan error, 1)
	go func() {
		_, err := rel.Chart(context.Background())
		loaderDone <- err
	}()

	<-storage.loadStarted

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	started := time.Now()
	_, err = rel.Annotations(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(started), time.Second)

	data, err := json.Marshal(rel)
	require.NoError(t, err, "marshaling must not wait for the running read")
	assert.Contains(t, string(data), `"chart":null`)

	close(storage.loadGate)
	require.NoError(t, <-loaderDone)

	annotations, err := rel.Annotations(context.Background())
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"managed-by": "deckhouse"}, annotations)
	assert.Len(t, storage.loadedRevisions(), 1)
}

func TestReleaseListResultReleaseWithoutChart(t *testing.T) {
	ctx := context.Background()
	entry := newLatestRevisionSummary("ns", "myrel", 1)
	entry.ChartName, entry.ChartVersion, entry.AppVersion = "", "", ""

	result, err := buildReleaseListResult(ctx, &latestReleaseListStorager{latestSummaries: []release.MetadataWithSummary{entry}}, "")
	require.NoError(t, err)

	_, err = result.Releases[0].Chart(ctx)
	require.ErrorContains(t, err, "no chart metadata")

	annotations, err := result.Releases[0].Annotations(ctx)
	require.NoError(t, err)
	assert.Equal(t, entry.Annotations, annotations)
}
