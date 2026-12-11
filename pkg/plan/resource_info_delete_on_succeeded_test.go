package plan

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/dominikbraun/graph"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/werf/logboek"
	"github.com/werf/nelm/v2/pkg/common"
	"github.com/werf/nelm/v2/pkg/kube/fake"
	"github.com/werf/nelm/v2/pkg/resource"
)

func TestBuildPlanDeletesNamespaceHookAfterPreInstallHooks(t *testing.T) {
	ctx := logboek.NewContext(context.Background(), logboek.NewLogger(&bytes.Buffer{}, &bytes.Buffer{}))

	nsObj := deleteOnSucceededTestNamespace("extra", map[string]any{
		"helm.sh/hook":               "pre-install",
		"helm.sh/hook-weight":        "-10",
		"helm.sh/hook-delete-policy": "hook-succeeded",
	})
	jobObj := map[string]any{
		"apiVersion": "batch/v1",
		"kind":       "Job",
		"metadata": map[string]any{
			"name":      "migrate",
			"namespace": "extra",
			"annotations": map[string]any{
				"helm.sh/hook":               "pre-install",
				"helm.sh/hook-delete-policy": "hook-succeeded",
			},
		},
		"spec": map[string]any{},
	}
	cmObj := map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata":   map[string]any{"name": "app"},
	}

	objs := []map[string]any{nsObj, jobObj, cmObj}

	var instResources []*resource.InstallableResource
	for i, obj := range objs {
		instResources = append(instResources, newDeleteOnSucceededTestResource(t, obj, lo.Filter(objs, func(_ map[string]any, j int) bool {
			return j != i
		})))
	}

	clientFactory, err := fake.NewClientFactory(ctx)
	require.NoError(t, err)

	instInfos, delInfos, err := BuildResourceInfos(ctx, common.DeployTypeInstall, "test-release", "test-namespace", instResources, nil, false, clientFactory, BuildResourceInfosOptions{NetworkParallelism: 1})
	require.NoError(t, err)

	p, err := BuildPlan(ctx, instInfos, delInfos, nil, "test-namespace", BuildPlanOptions{})
	require.NoError(t, err)

	findInfo := func(obj map[string]any) *InstallableResourceInfo {
		info, found := lo.Find(instInfos, func(info *InstallableResourceInfo) bool {
			return info.GroupVersionKind.Kind == obj["kind"] && info.Name == obj["metadata"].(map[string]any)["name"]
		})
		require.True(t, found)

		return info
	}

	opID := func(opType OperationType, opVersion OperationVersion, obj map[string]any) string {
		return OperationID(opType, opVersion, OperationIteration(0), findInfo(obj).ID())
	}

	nsCreate := opID(OperationTypeCreate, OperationVersionCreate, nsObj)
	nsDelete := opID(OperationTypeDelete, OperationVersionDelete, nsObj)
	nsTrackAbsence := opID(OperationTypeTrackAbsence, OperationVersionTrackAbsence, nsObj)
	jobCreate := opID(OperationTypeCreate, OperationVersionCreate, jobObj)
	jobTrackReadiness := opID(OperationTypeTrackReadiness, OperationVersionTrackReadiness, jobObj)
	jobDelete := opID(OperationTypeDelete, OperationVersionDelete, jobObj)
	jobTrackAbsence := opID(OperationTypeTrackAbsence, OperationVersionTrackAbsence, jobObj)
	cmCreate := opID(OperationTypeCreate, OperationVersionCreate, cmObj)

	for _, path := range [][2]string{
		{nsCreate, jobCreate},
		{jobTrackReadiness, nsDelete},
		{jobTrackReadiness, jobDelete},
		{nsTrackAbsence, cmCreate},
		{jobTrackAbsence, cmCreate},
	} {
		_, err := graph.ShortestPath(p.Graph, path[0], path[1])
		require.NoError(t, err, "no path from %q to %q", path[0], path[1])
	}

	cmJSON, err := json.Marshal(findInfo(cmObj))
	require.NoError(t, err)
	assert.NotContains(t, string(cmJSON), "requestedDeployConditions")
}

func TestBuildResourceInfosDeleteOnSucceededCRDAndNamespace(t *testing.T) {
	const crdWarning = `Ignoring "succeeded" delete policy for resource`

	hookSucceeded := func(hook string) map[string]any {
		return map[string]any{"helm.sh/hook": hook, "helm.sh/hook-delete-policy": "hook-succeeded"}
	}
	werfSucceeded := map[string]any{"werf.io/delete-policy": "succeeded"}
	keep := map[string]any{"helm.sh/resource-policy": "keep"}

	tests := []struct {
		name         string
		obj          map[string]any
		deployType   common.DeployType
		inCluster    bool
		expectDelete bool
		expectStage  common.Stage
		expectWarn   bool
	}{
		{
			name:       "CRD hook with hook-succeeded is kept",
			obj:        deleteOnSucceededTestCRD(hookSucceeded("pre-install,pre-upgrade")),
			deployType: common.DeployTypeInstall,
			expectWarn: true,
		},
		{
			name:       "CRD with werf.io/delete-policy succeeded is kept",
			obj:        deleteOnSucceededTestCRD(werfSucceeded),
			deployType: common.DeployTypeInstall,
			expectWarn: true,
		},
		{
			name:       "CRD pre-delete hook with hook-succeeded is kept on uninstall",
			obj:        deleteOnSucceededTestCRD(hookSucceeded("pre-delete")),
			deployType: common.DeployTypeUninstall,
			expectWarn: true,
		},
		{
			name: "CRD hook with werf.io/delete-policy overriding hook-succeeded does not warn",
			obj: deleteOnSucceededTestCRD(lo.Assign(hookSucceeded("pre-install"), map[string]any{
				"werf.io/delete-policy": "before-creation",
			})),
			deployType: common.DeployTypeInstall,
		},
		{
			name:       "CRD hook with hook-succeeded and resource-policy keep does not warn",
			obj:        deleteOnSucceededTestCRD(lo.Assign(hookSucceeded("pre-install"), keep)),
			deployType: common.DeployTypeInstall,
		},
		{
			name:         "Namespace pre-install hook with hook-succeeded is deleted after pre-install hooks",
			obj:          deleteOnSucceededTestNamespace("extra", hookSucceeded("pre-install,pre-upgrade")),
			deployType:   common.DeployTypeInstall,
			expectDelete: true,
			expectStage:  common.StagePreUninstall,
		},
		{
			name:         "Namespace pre-install hook with hook-succeeded is deleted after pre-install hooks on initial install",
			obj:          deleteOnSucceededTestNamespace("extra", hookSucceeded("pre-install")),
			deployType:   common.DeployTypeInitial,
			expectDelete: true,
			expectStage:  common.StagePreUninstall,
		},
		{
			name:         "Namespace pre-upgrade hook with hook-succeeded is deleted after pre-upgrade hooks",
			obj:          deleteOnSucceededTestNamespace("extra", hookSucceeded("pre-install,pre-upgrade")),
			deployType:   common.DeployTypeUpgrade,
			expectDelete: true,
			expectStage:  common.StagePreUninstall,
		},
		{
			name:         "Namespace pre-rollback hook with hook-succeeded is deleted after pre-rollback hooks",
			obj:          deleteOnSucceededTestNamespace("extra", hookSucceeded("pre-rollback")),
			deployType:   common.DeployTypeRollback,
			expectDelete: true,
			expectStage:  common.StagePreUninstall,
		},
		{
			name:         "Namespace pre-rollback and post-rollback hook with hook-succeeded is deleted after post-rollback hooks",
			obj:          deleteOnSucceededTestNamespace("extra", hookSucceeded("pre-rollback,post-rollback")),
			deployType:   common.DeployTypeRollback,
			expectDelete: true,
			expectStage:  common.StagePostUninstall,
		},
		{
			name:         "Namespace post-install hook with hook-succeeded is deleted after post-install hooks",
			obj:          deleteOnSucceededTestNamespace("extra", hookSucceeded("post-install")),
			deployType:   common.DeployTypeInstall,
			expectDelete: true,
			expectStage:  common.StagePostUninstall,
		},
		{
			name:         "Namespace pre-install and post-install hook with hook-succeeded is deleted after post-install hooks",
			obj:          deleteOnSucceededTestNamespace("extra", hookSucceeded("pre-install,post-install")),
			deployType:   common.DeployTypeInstall,
			expectDelete: true,
			expectStage:  common.StagePostUninstall,
		},
		{
			name:         "Namespace post-install and pre-install hook with hook-succeeded is deleted after post-install hooks",
			obj:          deleteOnSucceededTestNamespace("extra", hookSucceeded("post-install,pre-install")),
			deployType:   common.DeployTypeInstall,
			expectDelete: true,
			expectStage:  common.StagePostUninstall,
		},
		{
			name:         "Namespace with werf.io/delete-policy succeeded is deleted after the install stage",
			obj:          deleteOnSucceededTestNamespace("extra", werfSucceeded),
			deployType:   common.DeployTypeInstall,
			expectDelete: true,
			expectStage:  common.StageUninstall,
		},
		{
			name:         "Namespace that exists in the cluster with werf.io/delete-policy succeeded is deleted after the install stage",
			obj:          deleteOnSucceededTestNamespace("extra", werfSucceeded),
			deployType:   common.DeployTypeUpgrade,
			inCluster:    true,
			expectDelete: true,
			expectStage:  common.StageUninstall,
		},
		{
			name:       "release Namespace with werf.io/delete-policy succeeded is kept",
			obj:        deleteOnSucceededTestNamespace("test-namespace", werfSucceeded),
			deployType: common.DeployTypeInstall,
		},
		{
			name:       "Namespace with werf.io/delete-policy succeeded and resource-policy keep is kept",
			obj:        deleteOnSucceededTestNamespace("extra", lo.Assign(werfSucceeded, keep)),
			deployType: common.DeployTypeInstall,
		},
		{
			name: "Namespace with werf.io/deploy-on pre-install and werf.io/delete-policy succeeded is deleted after the pre-install stage",
			obj: deleteOnSucceededTestNamespace("extra", lo.Assign(werfSucceeded, map[string]any{
				"werf.io/deploy-on": "pre-install",
			})),
			deployType:   common.DeployTypeInstall,
			expectDelete: true,
			expectStage:  common.StagePreUninstall,
		},
		{
			name: "Namespace with werf.io/deploy-on install,post-upgrade and werf.io/delete-policy succeeded is deleted after the post-upgrade stage on upgrade",
			obj: deleteOnSucceededTestNamespace("extra", lo.Assign(werfSucceeded, map[string]any{
				"werf.io/deploy-on": "install,post-upgrade",
			})),
			deployType:   common.DeployTypeUpgrade,
			expectDelete: true,
			expectStage:  common.StagePostUninstall,
		},
		{
			name:         "Namespace pre-delete hook with hook-succeeded is deleted after pre-delete hooks on uninstall",
			obj:          deleteOnSucceededTestNamespace("extra", hookSucceeded("pre-delete")),
			deployType:   common.DeployTypeUninstall,
			expectDelete: true,
			expectStage:  common.StagePreUninstall,
		},
		{
			name:         "Namespace post-delete hook with hook-succeeded is deleted after post-delete hooks on uninstall",
			obj:          deleteOnSucceededTestNamespace("extra", hookSucceeded("post-delete")),
			deployType:   common.DeployTypeUninstall,
			expectDelete: true,
			expectStage:  common.StagePostUninstall,
		},
		{
			name: "Namespace hook with werf.io/delete-policy overriding hook-succeeded is kept",
			obj: deleteOnSucceededTestNamespace("extra", lo.Assign(hookSucceeded("pre-install"), map[string]any{
				"werf.io/delete-policy": "before-creation",
			})),
			deployType: common.DeployTypeInstall,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var output bytes.Buffer

			ctx := logboek.NewContext(context.Background(), logboek.NewLogger(&output, &output))

			instRes := newDeleteOnSucceededTestResource(t, tt.obj, nil)

			clientFactory, err := fake.NewClientFactory(ctx)
			require.NoError(t, err)

			if tt.inCluster {
				createDeleteOnSucceededTestResourceInCluster(t, clientFactory, instRes)
			}

			var infos []*InstallableResourceInfo
			require.NotPanics(t, func() {
				infos, _, err = BuildResourceInfos(ctx, tt.deployType, "test-release", "test-namespace", []*resource.InstallableResource{instRes}, nil, false, clientFactory, BuildResourceInfosOptions{NetworkParallelism: 1})
			})
			require.NoError(t, err)
			require.Len(t, infos, 1)

			assert.Equal(t, common.StagePrePreInstall, infos[0].Stage)
			assert.Equal(t, tt.expectDelete, infos[0].MustDeleteOnSuccessfulInstall)
			assert.Equal(t, tt.expectStage, infos[0].StageDeleteOnSuccessfulInstall)
			assert.Equal(t, lo.Ternary(tt.expectWarn, 1, 0), strings.Count(output.String(), crdWarning), output.String())

			if tt.inCluster {
				assert.NotEqual(t, ResourceInstallTypeCreate, infos[0].MustInstall)
			}
		})
	}
}
