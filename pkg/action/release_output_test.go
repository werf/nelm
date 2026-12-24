package action

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/werf/logboek"
	"github.com/werf/nelm/v2/pkg/common"
	helmchart "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/release"
)

func TestReleaseGet_NotFound(t *testing.T) {
	api := newProgressPhasesAPI(t)
	ctx := newStuckRevisionContext(t)
	opts := ReleaseGetOptions{KubeConnectionOptions: api.kubeOpts, OutputNoPrint: true, ReleaseStorageDriver: "configmap", TempDirPath: t.TempDir()}

	for _, revision := range []int{0, 1} {
		opts.Revision = revision

		_, err := ReleaseGet(ctx, "progress-release", "progress-ns", opts)

		var notFoundErr *ReleaseNotFoundError
		require.ErrorAs(t, err, &notFoundErr)
		assert.Equal(t, &ReleaseNotFoundError{ReleaseName: "progress-release", ReleaseNamespace: "progress-ns"}, notFoundErr)
	}

	addProgressPhaseRevision(t, api, 2, "")

	_, err := ReleaseGet(ctx, "progress-release", "progress-ns", opts)

	var revisionNotFoundErr *ReleaseRevisionNotFoundError
	require.ErrorAs(t, err, &revisionNotFoundErr)
	assert.Equal(t, &ReleaseRevisionNotFoundError{ReleaseName: "progress-release", ReleaseNamespace: "progress-ns", Revision: 1}, revisionNotFoundErr)

	corruptTestRevision(t, api, 2)

	opts.Revision = 0
	_, err = ReleaseGet(ctx, "progress-release", "progress-ns", opts)
	require.ErrorIs(t, err, release.ErrReleaseUndecodable)
	require.ErrorContains(t, err, "check the stored revision before retrying")
}

func TestReleaseGet_Output(t *testing.T) {
	api := newProgressPhasesAPI(t)
	addOutputTestRevisions(t, api)

	for _, format := range []string{common.OutputFormatJSON, common.OutputFormatYAML} {
		for _, printValues := range []bool{false, true} {
			name := lo.Ternary(printValues, "get-values.", "get.") + format

			t.Run(name, func(t *testing.T) {
				output := captureTestStdout(t, func() {
					result, err := ReleaseGet(newStuckRevisionContext(t), "progress-release", "progress-ns", ReleaseGetOptions{
						KubeConnectionOptions: api.kubeOpts, OutputFormat: format, PrintValues: printValues, ReleaseStorageDriver: "configmap",
						Revision: 1, TempDirPath: t.TempDir(),
					})
					require.NoError(t, err)
					assert.Equal(t, map[string]any{"default": "chart", "nested": map[string]any{"number": int64(42)}}, result.Values, "the result has the values even if they are not printed")
				})
				assertTestOutput(t, name, output)
			})
		}
	}

	_, err := ReleaseGet(newStuckRevisionContext(t), "progress-release", "progress-ns", ReleaseGetOptions{
		KubeConnectionOptions: api.kubeOpts, OutputFormat: "table", ReleaseStorageDriver: "configmap", Revision: 1, TempDirPath: t.TempDir(),
	})
	require.ErrorContains(t, err, `unknown output format "table"`)
}

func TestReleaseHistory_NotFound(t *testing.T) {
	api := newProgressPhasesAPI(t)

	_, err := ReleaseHistory(newStuckRevisionContext(t), "progress-release", "progress-ns", ReleaseHistoryOptions{
		KubeConnectionOptions: api.kubeOpts, ReleaseStorageDriver: "configmap", TempDirPath: t.TempDir(),
	})

	var notFoundErr *ReleaseNotFoundError
	require.ErrorAs(t, err, &notFoundErr)
	assert.Equal(t, &ReleaseNotFoundError{ReleaseName: "progress-release", ReleaseNamespace: "progress-ns"}, notFoundErr)
}

func TestReleaseHistory_Output(t *testing.T) {
	api := newProgressPhasesAPI(t)
	addOutputTestRevisions(t, api)

	for _, format := range []string{common.OutputFormatTable, common.OutputFormatJSON, common.OutputFormatYAML} {
		t.Run(format, func(t *testing.T) {
			output := captureTestStdout(t, func() {
				result, err := ReleaseHistory(newOutputTestContext(t), "progress-release", "progress-ns", ReleaseHistoryOptions{
					KubeConnectionOptions: api.kubeOpts, OutputFormat: format, ReleaseStorageDriver: "configmap", TempDirPath: t.TempDir(),
				})
				require.NoError(t, err)
				assert.Len(t, result.Releases, 3)
			})

			if format != common.OutputFormatTable {
				assertTestOutput(t, "history."+format, output)

				return
			}

			// The table has local time, so the width of its columns depends on the time zone.
			deployedAt := func(revision int) string {
				return time.Date(2026, time.October, revision, 10, 0, 0, 0, time.UTC).Local().Format(time.RFC822) //nolint:gosmopolitan
			}

			assert.Equal(t, []string{
				"REVISION STATUS DEPLOYED CHART CHART VERSION APP VERSION",
				"1 superseded " + deployedAt(1) + " progress-chart 1.0.0 2.0.0",
				"2 deployed " + deployedAt(2) + " progress-chart 1.0.0 2.0.0",
				"3 failed",
			}, lo.Map(strings.Split(strings.TrimSpace(output), "\n"), func(line string, _ int) string {
				return strings.Join(strings.Fields(line), " ")
			}))
		})
	}

	result, err := ReleaseHistory(newStuckRevisionContext(t), "progress-release", "progress-ns", ReleaseHistoryOptions{
		KubeConnectionOptions: api.kubeOpts, OutputNoPrint: true, ReleaseStorageDriver: "configmap", RevisionsLimit: 2, TempDirPath: t.TempDir(),
	})
	require.NoError(t, err)
	assert.Equal(t, []int{2, 3}, lo.Map(result.Releases, func(r *ReleaseHistoryResultRelease, _ int) int { return r.Revision }))
}

func TestReleaseList_Output(t *testing.T) {
	api := newProgressPhasesAPI(t)
	addOutputTestRevisions(t, api)
	addTestFullRevision(t, api, "other-release", 1, helmreleasestatus.StatusPendingInstall)

	for _, tt := range []struct {
		name string
		opts ReleaseListOptions
	}{
		{name: "list.table", opts: ReleaseListOptions{OutputFormat: common.OutputFormatTable}},
		{name: "list-namespace.table", opts: ReleaseListOptions{OutputFormat: common.OutputFormatTable, ReleaseNamespace: "progress-ns"}},
		{name: "list-selector.table", opts: ReleaseListOptions{OutputFormat: common.OutputFormatTable, ReleaseLabelSelector: "team=other-release"}},
		{name: "list.json", opts: ReleaseListOptions{OutputFormat: common.OutputFormatJSON}},
		{name: "list.yaml", opts: ReleaseListOptions{OutputFormat: common.OutputFormatYAML}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tt.opts.KubeConnectionOptions = api.kubeOpts
			tt.opts.ReleaseStorageDriver = "configmap"
			tt.opts.TempDirPath = t.TempDir()

			requests := recordMultipartTestRequests(api)
			output := captureTestStdout(t, func() {
				_, err := ReleaseList(newOutputTestContext(t), tt.opts)
				require.NoError(t, err)
			})
			assertTestOutput(t, tt.name, output)

			var listPaths []string
			for _, request := range requests() {
				if path.Base(request.path) == "configmaps" {
					listPaths = append(listPaths, request.path)
				}
			}

			wantPath := lo.Ternary(tt.opts.ReleaseNamespace == "", "/api/v1/configmaps", testConfigMapsPath)
			assert.Equal(t, []string{wantPath}, lo.Uniq(listPaths))
		})
	}
}

// addOutputTestRevisions adds a superseded, a deployed and an undecodable failed revision.
func addOutputTestRevisions(t *testing.T, api *progressPhasesAPI) {
	t.Helper()

	addTestFullRevision(t, api, "progress-release", 1, helmreleasestatus.StatusSuperseded)
	addTestFullRevision(t, api, "progress-release", 2, helmreleasestatus.StatusDeployed)
	addTestFullRevision(t, api, "progress-release", 3, helmreleasestatus.StatusFailed)
	corruptTestRevision(t, api, 3)
}

func addTestFullRevision(t *testing.T, api *progressPhasesAPI, name string, revision int, status helmreleasestatus.Status) {
	t.Helper()

	body, err := json.Marshal(&helmrelease.Release{
		Name: name, Namespace: "progress-ns", Version: revision,
		Info: &helmrelease.Info{
			Annotations:  map[string]string{"example.com/revision": fmt.Sprint(revision)},
			LastDeployed: time.Date(2026, time.October, revision, 10, 0, 0, 0, time.UTC),
			Notes:        "first line\nsecond line",
			Status:       status,
		},
		Chart: &helmchart.Chart{
			Metadata: &helmchart.Metadata{APIVersion: "v2", AppVersion: "2.0.0", Name: "progress-chart", Version: "1.0.0"},
			Values:   map[string]any{"default": "chart"},
		},
		Config: map[string]any{"nested": map[string]any{"number": 42}},
		Hooks: []*helmrelease.Hook{{
			Events:   []helmrelease.HookEvent{helmrelease.HookPreInstall},
			Kind:     "ConfigMap",
			Manifest: "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: hook\n  annotations:\n    helm.sh/hook: pre-install\n",
			Name:     "hook",
			Path:     "progress-chart/templates/hook.yaml",
		}},
		Manifest: "---\n# Source: progress-chart/templates/cm.yaml\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\ndata:\n  key: value\n",
	})
	require.NoError(t, err)

	key := fmt.Sprintf("sh.helm.release.v1.%s.v%d", name, revision)
	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		s.configMaps[key] = corev1.ConfigMap{
			TypeMeta: metav1.TypeMeta{Kind: "ConfigMap", APIVersion: "v1"},
			ObjectMeta: metav1.ObjectMeta{Name: key, Namespace: "progress-ns", Labels: map[string]string{
				"owner": "helm", "name": name, "version": fmt.Sprint(revision), "status": status.String(), "team": name,
			}},
			Data: map[string]string{"release": base64.StdEncoding.EncodeToString(body)},
		}
	})
}

func assertTestOutput(t *testing.T, name, output string) {
	t.Helper()

	want, err := os.ReadFile(filepath.Join("testdata", "release-output", name+".golden"))
	require.NoError(t, err)
	assert.Equal(t, string(want), output)
}

// newOutputTestContext makes the width of tables independent of the terminal.
func newOutputTestContext(t *testing.T) context.Context {
	t.Helper()

	ctx := newStuckRevisionContext(t)
	logboek.Context(ctx).Streams().SetWidth(140)

	return ctx
}
