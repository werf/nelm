package release

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	helmstatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

func TestMultipartUpgradeOnlyReadsPredecessorData(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			rel.Chart.Files = []*chartcommon.File{{Name: "archive", Data: []byte(rel.Config["large"].(string))}}
			rel.Config = map[string]any{"value": "previous configuration"}
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			s.client.ClearActions()
			s.metadataClient.ClearActions()

			history, err := BuildHistory(ctx, rel.Name, s.storage)
			require.NoError(t, err)
			_, err = history.CheckMutation(ctx, CheckMutationOptions{})
			require.NoError(t, err)
			data, found, err := history.LoadLastRevision(ctx, LoadRevisionOptions{Resources: true, CompareDeployed: true})
			require.NoError(t, err)
			require.True(t, found)
			require.NotNil(t, data.Resources)
			assert.Equal(t, rel.Config, data.Config)
			require.NoError(t, history.CreateRelease(ctx, multipartTestAccessor(t, multipartTestRelease(t, 2))))
			require.NoError(t, history.UpdateReleaseState(ctx, history.Revisions()[0], RevisionState{Status: helmstatus.StatusSuperseded}, UpdateReleaseStateOptions{}))
			require.NoError(t, history.UpdateReleaseState(ctx, history.Revisions()[1], RevisionState{Status: helmstatus.StatusDeployed}, UpdateReleaseStateOptions{}))

			assert.Zero(t, countActions(s.metadataClient.Actions(), "get"))
			assert.Equal(t, 3, countActions(s.metadataClient.Actions(), "list"))
			assert.Equal(t, 3, countActions(s.client.Actions(), "get"), "first read of state, resources and config")
		})
	}
}

func TestMultipartCreateGuardsGenerationCleanupAgainstHiddenHead(t *testing.T) {
	ctx := t.Context()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rel := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
	_, state, err := s.backend.readMultipartState(ctx, revisionFromRelease(rel))
	require.NoError(t, err)

	obsoletePart := multipartPartName(state, "config", state.Groups["config"].Generation, 0)
	rel.Config = map[string]any{"value": "new configuration"}
	require.NoError(t, s.storage.Update(ctx, multipartTestAccessor(t, rel)))

	next := multipartTestRelease(t, 2)
	head := newTestStoredObject(t, next)
	delete(head.Labels, storageLabelOwner)
	head.Body = []byte("not a Nelm release")
	require.NoError(t, s.backend.create(ctx, head))

	history, err := BuildHistory(ctx, rel.Name, s.storage)
	require.NoError(t, err)
	require.Len(t, history.Revisions(), 1)
	s.client.ClearActions()
	require.ErrorIs(t, history.CreateRelease(ctx, multipartTestAccessor(t, next)), ErrReleaseExists)
	assert.Zero(t, countActions(s.client.Actions(), "update"), "no cleanup fence before a collision is ruled out")
	assert.Zero(t, countActions(s.client.Actions(), "delete"))
	_, err = s.backend.getObjectMetadata(ctx, testNamespace, obsoletePart)
	require.NoError(t, err)
}

func TestNonMutatingHistoryStillReadsLiveMultipartHead(t *testing.T) {
	for _, checked := range []bool{false, true} {
		t.Run(fmt.Sprintf("readOnlyCheck=%t", checked), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kubeStorageKindSecret)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			history, err := BuildHistory(ctx, rel.Name, s.storage)
			require.NoError(t, err)

			if checked {
				_, err = history.CheckMutation(ctx, CheckMutationOptions{ReadOnly: true})
				require.NoError(t, err)
			}

			s.metadataClient.ClearActions()

			_, err = history.LoadRevision(ctx, history.Revisions()[0], LoadRevisionOptions{})
			require.NoError(t, err)
			assert.Equal(t, 1, countActions(s.metadataClient.Actions(), "get"))
		})
	}
}

func TestHistoryDoesNotReuseHeadAfterDeletionReadbackError(t *testing.T) {
	ctx := t.Context()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rel := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
	history, err := BuildHistory(ctx, rel.Name, s.storage)
	require.NoError(t, err)
	_, err = history.CheckMutation(ctx, CheckMutationOptions{})
	require.NoError(t, err)

	revision := history.Revisions()[0]
	_, err = history.LoadRevision(ctx, revision, LoadRevisionOptions{})
	require.NoError(t, err)

	failed := false
	s.metadataClient.PrependReactor("get", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		if !failed && action.(k8stesting.GetAction).GetName() == storageKey(rel.Name, 1) {
			failed = true
			return true, nil, apierrors.NewTooManyRequests("retry metadata read", 1)
		}

		return false, nil, nil
	})

	err = history.DeleteRelease(ctx, rel.Name, 1)
	require.ErrorContains(t, err, "confirm deletion")
	require.True(t, failed)

	_, err = history.LoadRevision(ctx, revision, LoadRevisionOptions{})
	require.ErrorIs(t, err, ErrReleaseNotFound)
}
