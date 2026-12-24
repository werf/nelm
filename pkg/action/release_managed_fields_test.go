package action

import (
	"encoding/json"
	"net/http"
	"path"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/werf/nelm/v2/pkg/common"
	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

func TestReleaseInstall_FixesManagedFields(t *testing.T) {
	helmApply := newTestManagedFields("helm", metav1.ManagedFieldsOperationApply, `{"f:data":{"f:key":{}}}`)
	status := newTestManagedFields("controller", metav1.ManagedFieldsOperationUpdate, `{"f:data":{"f:key":{}}}`)
	status.Subresource = "status"

	tests := []struct {
		name                  string
		live                  []metav1.ManagedFieldsEntry
		dryRunPrevious        []metav1.ManagedFieldsEntry
		noRemoveManualChanges bool
		// wantPatch are the managed fields that are set by the fix, none if they are not changed.
		wantPatch []metav1.ManagedFieldsEntry
	}{
		{
			name: "no managed fields",
		},
		{
			name: "only fields of Nelm",
			live: []metav1.ManagedFieldsEntry{helmApply},
		},
		{
			name:      "Nelm takes over fields changed manually",
			live:      []metav1.ManagedFieldsEntry{helmApply, newTestManagedFields("kubectl-edit", metav1.ManagedFieldsOperationUpdate, `{"f:data":{"f:manual":{}}}`)},
			wantPatch: []metav1.ManagedFieldsEntry{newTestManagedFields("helm", metav1.ManagedFieldsOperationApply, `{"f:data":{"f:key":{},"f:manual":{}}}`)},
		},
		{
			name:                  "manual changes are kept",
			live:                  []metav1.ManagedFieldsEntry{helmApply, newTestManagedFields("kubectl-edit", metav1.ManagedFieldsOperationUpdate, `{"f:data":{"f:manual":{}}}`)},
			noRemoveManualChanges: true,
		},
		{
			name:      "Nelm takes over fields of old werf managers",
			live:      []metav1.ManagedFieldsEntry{newTestManagedFields("werf-1.2", metav1.ManagedFieldsOperationApply, `{"f:data":{"f:key":{},"f:old":{}}}`)},
			wantPatch: []metav1.ManagedFieldsEntry{newTestManagedFields("helm", metav1.ManagedFieldsOperationApply, `{"f:data":{"f:key":{},"f:old":{}}}`)},
		},
		{
			name:      "another manager keeps only its own fields",
			live:      []metav1.ManagedFieldsEntry{helmApply, newTestManagedFields("controller", metav1.ManagedFieldsOperationUpdate, `{"f:data":{"f:key":{},"f:other":{}}}`), status},
			wantPatch: []metav1.ManagedFieldsEntry{status, newTestManagedFields("controller", metav1.ManagedFieldsOperationUpdate, `{"f:data":{"f:other":{}}}`), helmApply},
		},
		{
			name:           "client-side apply of Helm becomes server-side apply with the fields of the previous manifest",
			live:           []metav1.ManagedFieldsEntry{newTestManagedFields("helm", metav1.ManagedFieldsOperationUpdate, `{"f:data":{"f:key":{}}}`)},
			dryRunPrevious: []metav1.ManagedFieldsEntry{newTestManagedFields("helm", metav1.ManagedFieldsOperationApply, `{"f:data":{"f:previous":{}}}`)},
			wantPatch:      []metav1.ManagedFieldsEntry{newTestManagedFields("helm", metav1.ManagedFieldsOperationApply, `{"f:data":{"f:key":{},"f:previous":{}}}`)},
		},
	}

	for _, planOnly := range []bool{false, true} {
		for _, tt := range tests {
			name := "install: " + tt.name
			if planOnly {
				name = "plan: " + tt.name
			}

			t.Run(name, func(t *testing.T) {
				api := newProgressPhasesAPI(t)
				chartPath := newManagedFieldsTestChart(t, api, tt.live)

				api.state.RWTransaction(func(s *progressPhasesAPIState) {
					s.allowApply = !planOnly

					if tt.dryRunPrevious != nil {
						s.dryRunManagedFields = map[string][]metav1.ManagedFieldsEntry{"progress-resource": tt.dryRunPrevious}
					}
				})

				if planOnly {
					_, err := ReleasePlanInstall(newStuckRevisionContext(t), "progress-release", "progress-ns", ReleasePlanInstallOptions{
						KubeConnectionOptions: api.kubeOpts, Chart: chartPath, TempDirPath: t.TempDir(),
						ReleaseInstallRuntimeOptions: common.ReleaseInstallRuntimeOptions{ReleaseStorageDriver: "configmap", NoRemoveManualChanges: tt.noRemoveManualChanges},
					})
					require.NoError(t, err)
				} else {
					opts := newStuckRevisionInstallOptions(t, api)
					opts.Chart = chartPath
					opts.NoRemoveManualChanges = tt.noRemoveManualChanges

					result, err := ReleaseInstall(newStuckRevisionContext(t), "progress-release", "progress-ns", opts)
					require.NoError(t, err)
					assert.Equal(t, helmreleasestatus.StatusDeployed, result.Release.Status)
				}

				var got []metav1.ManagedFieldsEntry
				api.state.RTransaction(func(s *progressPhasesAPIState) {
					if tt.wantPatch == nil {
						assert.Empty(t, s.mergePatches)

						return
					}

					require.Len(t, s.mergePatches, 1)

					var patch metav1.PartialObjectMetadata
					require.NoError(t, json.Unmarshal([]byte(s.mergePatches[0]), &patch))
					got = patch.ManagedFields
				})

				for i := range got {
					got[i].Time = nil
				}

				assert.Equal(t, tt.wantPatch, got)
			})
		}
	}
}

func TestReleaseInstall_FixesManagedFieldsBeforeApply(t *testing.T) {
	api := newProgressPhasesAPI(t)
	manifest := addReleaseConfigMap(t, api, "progress-resource", nil)
	addProgressPhaseRevision(t, api, 1, manifest)
	api.state.RWTransaction(func(s *progressPhasesAPIState) { s.allowApply = true })
	editTestResourceManually(api)

	opts := newStuckRevisionInstallOptions(t, api)
	opts.Chart = newDeleteCandidatesChart(t, strings.Replace(manifest, `"key":"value"`, `"key":"changed"`, 1))

	var (
		mu     sync.Mutex
		writes []string
	)

	api.onRequest = func(r *http.Request) {
		if r.Method == http.MethodPatch && r.URL.Query().Get("dryRun") == "" {
			mu.Lock()
			defer mu.Unlock()

			writes = append(writes, r.Header.Get("Content-Type")+" "+path.Base(r.URL.Path))
		}
	}

	_, err := ReleaseInstall(newStuckRevisionContext(t), "progress-release", "progress-ns", opts)
	require.NoError(t, err)
	assert.Equal(t, []string{
		string(types.MergePatchType) + " progress-resource", string(types.ApplyYAMLPatchType) + " progress-resource",
	}, writes)
	api.state.RTransaction(func(s *progressPhasesAPIState) {
		assert.Equal(t, map[string]string{"key": "changed"}, s.configMaps["progress-resource"].Data)
	})
}

func TestReleaseInstall_ManagedFieldsPatchErrors(t *testing.T) {
	tests := []struct {
		name    string
		err     metav1.Status
		wantErr string
	}{
		{
			name: "resource deleted meanwhile",
			err:  metav1.Status{Code: http.StatusNotFound, Reason: metav1.StatusReasonNotFound, Message: "not found"},
		},
		{
			name: "webhook unavailable",
			err:  metav1.Status{Code: http.StatusInternalServerError, Reason: metav1.StatusReasonInternalError, Message: `failed calling webhook "example.com": connection refused`},
		},
		{
			name:    "forbidden",
			err:     metav1.Status{Code: http.StatusForbidden, Reason: metav1.StatusReasonForbidden, Message: "denied"},
			wantErr: "patch managed fields",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newProgressPhasesAPI(t)
			opts := newStuckRevisionInstallOptions(t, api)
			opts.Chart = newManagedFieldsTestChart(t, api, []metav1.ManagedFieldsEntry{
				newTestManagedFields("kubectl-edit", metav1.ManagedFieldsOperationUpdate, `{"f:data":{"f:key":{}}}`),
			})

			tt.err.TypeMeta = metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}
			tt.err.Status = metav1.StatusFailure

			api.state.RWTransaction(func(s *progressPhasesAPIState) {
				s.allowApply = true
				s.mergePatchErrs = map[string]metav1.Status{"progress-resource": tt.err}
			})

			ctx := newStuckRevisionContext(t)

			_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.Equal(t, map[int]helmreleasestatus.Status{1: helmreleasestatus.StatusDeployed}, progressPhaseRevisionStatuses(t, ctx, api), "no revision is created")
				api.state.RTransaction(func(s *progressPhasesAPIState) { assert.Empty(t, s.appliedConfigMaps) })

				return
			}

			require.NoError(t, err)
			assert.Equal(t, map[int]helmreleasestatus.Status{
				1: helmreleasestatus.StatusSuperseded, 2: helmreleasestatus.StatusDeployed,
			}, progressPhaseRevisionStatuses(t, ctx, api))
			api.state.RTransaction(func(s *progressPhasesAPIState) {
				assert.Len(t, s.appliedConfigMaps, 1, "the resource with unfixed managed fields is applied")
			})
		})
	}
}

// newManagedFieldsTestChart returns a chart with the ConfigMap of the deployed revision 1, which is
// in the cluster with the managed fields.
func newManagedFieldsTestChart(t *testing.T, api *progressPhasesAPI, managedFields []metav1.ManagedFieldsEntry) string {
	t.Helper()

	manifest := addReleaseConfigMap(t, api, "progress-resource", nil)
	addProgressPhaseRevision(t, api, 1, manifest)
	api.state.RWTransaction(func(s *progressPhasesAPIState) {
		cm := s.configMaps["progress-resource"]
		cm.ManagedFields = managedFields
		s.configMaps["progress-resource"] = cm
	})

	return newDeleteCandidatesChart(t, "# changed\n"+manifest)
}

func newTestManagedFields(manager string, operation metav1.ManagedFieldsOperationType, fields string) metav1.ManagedFieldsEntry {
	return metav1.ManagedFieldsEntry{
		APIVersion: "v1", FieldsType: "FieldsV1", FieldsV1: &metav1.FieldsV1{Raw: []byte(fields)}, Manager: manager, Operation: operation,
	}
}
