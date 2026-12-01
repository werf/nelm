package release

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

func TestMultipartCreateDoesNotRewriteExistingRevisions(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
	before, _, err := s.backend.readMultipartState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1})
	require.NoError(t, err)

	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusDeployed))))
	after, _, err := s.backend.readMultipartState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1})
	require.NoError(t, err)
	assert.Equal(t, before.Body, after.Body)
	assert.Equal(t, before.ResourceVersion, after.ResourceVersion)
}

func TestMultipartCreateWritesFinalHeadOnce(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindConfigMap)
	rls := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))

	assert.Zero(t, countActions(s.client.Actions(), "get"), "publication must create the head without probing again")

	created := 0
	for _, action := range s.client.Actions() {
		if action.GetVerb() != "create" && action.GetVerb() != "update" {
			continue
		}

		obj := multipartActionObject(t, kubeStorageKindConfigMap, action)
		if obj.Key != storageKey(rls.Name, rls.Version) {
			continue
		}

		assert.Equal(t, "create", action.GetVerb())

		created++
		stored, err := decodeStoredObject(obj)
		require.NoError(t, err)
		assert.Equal(t, multipartManifest, stored.Manifest)
	}

	assert.Equal(t, 1, created)
}

func TestMultipartHistoryKeepsCreatedRevisionIdentity(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	history, err := BuildHistory(ctx, rls.Name, s.storage)
	require.NoError(t, err)
	require.NoError(t, history.CreateRelease(ctx, multipartTestAccessor(t, rls)))
	revisions := history.Revisions()
	require.Len(t, revisions, 1)
	assert.True(t, revisions[0].Multipart)
}

func TestMultipartInvalidCreatePreservesHistory(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	s.storage.historyLimit = 2
	rls := multipartTestRelease(t, 1)
	rls.Info.Status = helmreleasecommon.StatusSuperseded
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusDeployed))))
	rls.Version = 3
	rls.Labels = map[string]string{multipartRoleLabel: "user-label"}
	require.Error(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
	_, err := getTestRelease(ctx, s.storage, rls.Name, 1)
	require.NoError(t, err, "invalid input must be rejected before pruning")
}

func TestMultipartMissingPartIsNotMissingRevision(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
	_, state, err := s.backend.readMultipartState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1})
	require.NoError(t, err)

	part := multipartPartName(state, "resources", state.Groups["resources"].Generation, 0)
	require.NoError(t, s.client.Tracker().Delete(s.backend.gvr(), testNamespace, part))

	_, err = getTestRelease(ctx, s.storage, rls.Name, 1)
	require.ErrorIs(t, err, ErrReleaseUndecodable)
	assert.NotErrorIs(t, err, ErrReleaseNotFound)
}

func TestMultipartPreparingPromotionKeepsPredecessorMetadata(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	s.storage.historyLimit = 1
	ordinary := newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, ordinary)))
	s.client.PrependReactor("create", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		obj := multipartActionObject(t, kubeStorageKindSecret, action)
		if obj.DataKey == multipartChunkKey {
			return true, nil, apierrors.NewTimeoutError("part outcome unknown", 1)
		}

		return false, nil, nil
	})

	changed := multipartTestRelease(t, 1)
	changed.Info.Status = helmreleasecommon.StatusFailed
	require.Error(t, writeTestOrdinaryRelease(ctx, t, s.storage, changed))
	s.client.ReactionChain = s.client.ReactionChain[1:]
	s.client.ClearActions()
	revisions, err := s.storage.Revisions(ctx, ordinary.Name)
	require.NoError(t, err)
	require.Len(t, revisions, 1)
	assert.Equal(t, "deployed", revisions[0].Status)
	assert.Empty(t, s.client.Actions(), "promotion metadata must not load either body")
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(ordinary.Name, 2, helmreleasecommon.StatusPendingUpgrade))))
	previous, err := getTestRelease(ctx, s.storage, ordinary.Name, 1)
	require.NoError(t, err, "the last deployed predecessor must survive pruning")
	assert.Equal(t, "deployed", previous.Status())
}

func TestMultipartRevisionMetadataNeverLoadsBodies(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := context.Background()
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			s.client.ClearActions()

			revisions, err := s.storage.Revisions(ctx, rls.Name)
			require.NoError(t, err)
			require.Len(t, revisions, 1)
			assert.Equal(t, 1, revisions[0].Version)

			latest, err := s.storage.LatestRevisions(ctx, LatestRevisionsOptions{})
			require.NoError(t, err)
			require.Len(t, latest, 1)
			assert.Empty(t, s.client.Actions(), "metadata listings must not call the body client")
		})
	}
}

func TestMultipartUnfinishedPromotionAllowsOrdinaryUpdate(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	ordinary := newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, ordinary)))
	s.client.PrependReactor("update", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if multipartActionObject(t, kubeStorageKindSecret, action).DataKey == multipartStateKey {
			return true, nil, apierrors.NewTimeoutError("publication outcome unknown", 1)
		}

		return false, nil, nil
	})
	require.Error(t, writeTestOrdinaryRelease(ctx, t, s.storage, multipartTestRelease(t, 1)))
	s.client.ReactionChain = s.client.ReactionChain[1:]
	ordinary.Manifest = "changed later"
	require.NoError(t, writeTestOrdinaryRelease(ctx, t, s.storage, ordinary))
	old, err := getTestRelease(ctx, s.storage, ordinary.Name, 1)
	require.NoError(t, err)
	assert.Equal(t, ordinary.Manifest, old.Manifest())
}
