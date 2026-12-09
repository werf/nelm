package action

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/werf/nelm/v2/pkg/common"
	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

// Plan artifacts of scheme v2 carry a full release in every release operation. Here all of them
// but the created one are stale, and the stored revisions change after planning.
func TestReleaseInstall_SavedPlanArtifactWithStaleReleasesChangesOnlyStatusesAndDates(t *testing.T) {
	for _, payloadVersion := range []string{"v1", "v2"} {
		for _, failing := range []bool{false, true} {
			t.Run(fmt.Sprintf("helm %s payload, failing %t", payloadVersion, failing), func(t *testing.T) {
				api := newProgressPhasesAPI(t)

				statuses := map[int]helmreleasestatus.Status{1: helmreleasestatus.StatusDeployed, 2: helmreleasestatus.StatusPendingUpgrade, 3: helmreleasestatus.StatusDeployed}
				for revision, status := range statuses {
					addProgressPhaseRevisionWithStatus(t, api, revision, "", status)
				}

				chartPath := newStuckRevisionChart(t, api)
				if failing {
					chartPath = newStuckRevisionFailingChart(t, api)
				}

				ctx := newStuckRevisionContext(t)
				opts := newStuckRevisionInstallOptions(t, api)
				opts.PlanArtifactPath, opts.PlanArtifactLifetime = filepath.Join(t.TempDir(), "plan.gz"), time.Hour

				_, err := ReleasePlanInstall(ctx, "progress-release", "progress-ns", ReleasePlanInstallOptions{
					KubeConnectionOptions: api.kubeOpts, Chart: chartPath, PlanArtifactPath: opts.PlanArtifactPath,
					ReleaseInstallRuntimeOptions: common.ReleaseInstallRuntimeOptions{ReleaseStorageDriver: "configmap"},
					TempDirPath:                  t.TempDir(),
				})
				require.NoError(t, err)
				makeSavedPlanReleasesStale(t, opts.PlanArtifactPath, payloadVersion)

				stored := map[int]map[string]any{}
				for revision, status := range statuses {
					stored[revision] = storeFullRevision(t, api, revision, status)
				}

				startedAt := time.Now().Add(-time.Second)

				api.state.RWTransaction(func(s *progressPhasesAPIState) { s.requests = nil })

				_, err = ReleaseInstall(ctx, "progress-release", "progress-ns", opts)

				api.state.RTransaction(func(s *progressPhasesAPIState) {
					assert.Equal(t, 1, lo.Count(s.requests, "GET /api/v1/namespaces/progress-ns/configmaps/sh.helm.release.v1.progress-release.v3"), "the latest revision read before the plan must not be read again for its update")
				})

				want := map[int]helmreleasestatus.Status{1: helmreleasestatus.StatusSuperseded, 2: helmreleasestatus.StatusFailed, 3: helmreleasestatus.StatusSuperseded, 4: helmreleasestatus.StatusDeployed}

				// Dates of the revisions updated without KeepDeployedTimestamps are set to the update time.
				updatedDates := map[int]bool{1: true, 3: true, 4: true}
				if failing {
					require.Error(t, err)

					want = map[int]helmreleasestatus.Status{1: helmreleasestatus.StatusDeployed, 2: helmreleasestatus.StatusPendingUpgrade, 3: helmreleasestatus.StatusDeployed, 4: helmreleasestatus.StatusFailed}
					updatedDates = map[int]bool{4: true}
				} else {
					require.NoError(t, err)
				}

				assert.Equal(t, want, progressPhaseRevisionStatuses(t, ctx, api))

				for revision := 1; revision <= 4; revision++ {
					var got map[string]any
					api.state.RTransaction(func(s *progressPhasesAPIState) {
						cm := s.configMaps["sh.helm.release.v1.progress-release.v"+strconv.Itoa(revision)]
						require.NoError(t, json.Unmarshal(decodeStoredReleaseBody(t, cm.Data["release"]), &got))
					})

					gotInfo := got["info"].(map[string]any)
					assert.NotEqual(t, "stale plan", gotInfo["description"], "revision %d", revision)
					assert.NotEqual(t, map[string]any{"stale": true}, got["config"], "revision %d", revision)

					if updatedDates[revision] {
						firstDeployed, err := time.Parse(time.RFC3339Nano, gotInfo["first_deployed"].(string))
						require.NoError(t, err)
						assert.Equal(t, gotInfo["first_deployed"], gotInfo["last_deployed"], "revision %d", revision)
						assert.True(t, firstDeployed.After(startedAt), "revision %d", revision)
					}

					if revision == 4 {
						continue
					}

					wantBody, wantInfo := stored[revision], stored[revision]["info"].(map[string]any)
					for _, info := range []map[string]any{wantInfo, gotInfo} {
						delete(info, "status")

						if updatedDates[revision] {
							delete(info, "first_deployed")
							delete(info, "last_deployed")
						}
					}

					assert.Equal(t, wantBody, got, "revision %d may change only its status and dates", revision)
				}
			})
		}
	}
}

// makeSavedPlanReleasesStale replaces the release of each update-release operation and release info
// with a stale one, in the shape the artifacts of scheme v2 have always had.
func makeSavedPlanReleasesStale(t *testing.T, path, payloadVersion string) {
	t.Helper()

	file, err := os.ReadFile(path)
	require.NoError(t, err)
	reader, err := gzip.NewReader(bytes.NewReader(file))
	require.NoError(t, err)

	var artifact, data map[string]any
	require.NoError(t, json.NewDecoder(reader).Decode(&artifact))
	require.Equal(t, "v2", artifact["apiVersion"])
	require.NoError(t, json.Unmarshal([]byte(artifact["dataRaw"].(string)), &data))

	stale := func(env any) map[string]any {
		planned := env.(map[string]any)["release"].(map[string]any)

		var staleEnv map[string]any
		require.NoError(t, json.Unmarshal(fmt.Appendf(nil, `{"version":%q,"release":{"name":"progress-release","namespace":"progress-ns","version":%v,
			"info":{"status":%q,"description":"stale plan","first_deployed":"2020-01-01T00:00:00Z","last_deployed":"2020-01-01T00:00:00Z"},
			"chart":{"metadata":{"apiVersion":"v2","name":"stale","version":"0.0.1"}},"config":{"stale":true},"manifest":"# stale"}}`,
			payloadVersion, planned["version"], planned["info"].(map[string]any)["status"]), &staleEnv))

		return staleEnv
	}

	for _, op := range data["plan"].(map[string]any)["operations"].([]any) {
		if op := op.(map[string]any); op["type"] == "update-release" {
			config := op["config"].(map[string]any)
			op["config"] = map[string]any{"ignoreNotFound": config["ignoreNotFound"], "keepDeployedTimestamps": config["keepDeployedTimestamps"], "release": stale(config["release"])}
		}
	}

	for _, info := range data["releaseInfos"].([]any) {
		info := info.(map[string]any)
		delete(info, "state")
		info["release"] = stale(info["release"])
	}

	dataRaw, err := json.Marshal(data)
	require.NoError(t, err)

	artifact["dataRaw"] = string(dataRaw)

	var out bytes.Buffer

	writer := gzip.NewWriter(&out)
	require.NoError(t, json.NewEncoder(writer).Encode(artifact))
	require.NoError(t, writer.Close())
	require.NoError(t, os.WriteFile(path, out.Bytes(), 0o600))
}

// storeFullRevision replaces the stored revision as a concurrent operation would and returns its
// body as stored after a write.
func storeFullRevision(t *testing.T, api *progressPhasesAPI, revision int, status helmreleasestatus.Status) map[string]any {
	t.Helper()

	body := fmt.Appendf(nil, `{"name":"progress-release","namespace":"progress-ns","version":%d,
		"info":{"status":%q,"description":"stored %d","notes":"notes","annotations":{"werf.io/release-version":"v1"},
			"first_deployed":"2026-10-0%dT10:00:00Z","last_deployed":"2026-10-0%dT11:00:00Z","deleted":"2027-01-0%dT00:00:00Z"},
		"chart":{"metadata":{"apiVersion":"v2","name":"progress-chart","version":"1.0.0"},"values":{"default":"value"},
			"files":null,"lock":null,"schema":null,"schemamodtime":"0001-01-01T00:00:00Z","templates":null},
		"config":{"stored":%d},"manifest":"# stored"}`, revision, status, revision, revision, revision, revision, revision)

	var stored map[string]any
	require.NoError(t, json.Unmarshal(body, &stored))

	if revision == 2 {
		stored["extension"] = map[string]any{"keep": true}
	}

	var gzipped bytes.Buffer

	writer := gzip.NewWriter(&gzipped)
	require.NoError(t, json.NewEncoder(writer).Encode(stored))
	require.NoError(t, writer.Close())

	key := "sh.helm.release.v1.progress-release.v" + strconv.Itoa(revision)
	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		s.configMaps[key] = corev1.ConfigMap{
			TypeMeta: metav1.TypeMeta{Kind: "ConfigMap", APIVersion: "v1"},
			ObjectMeta: metav1.ObjectMeta{Name: key, Namespace: "progress-ns", UID: types.UID("uid-" + key), ResourceVersion: "2", Annotations: map[string]string{
				"werf.io/release-version": "v1",
			}, Labels: map[string]string{
				"owner": "helm", "name": "progress-release", "version": strconv.Itoa(revision), "status": status.String(),
			}},
			Data: map[string]string{"release": base64.StdEncoding.EncodeToString(gzipped.Bytes())},
		}
	})

	return stored
}
