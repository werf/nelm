package release

import (
	"context"
	"fmt"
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
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
	before, _, err := s.backend.readMultipartState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1})
	require.NoError(t, err)

	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusDeployed))))
	after, _, err := s.backend.readMultipartState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1})
	require.NoError(t, err)
	assert.Equal(t, before.Body, after.Body)
	assert.Equal(t, before.ResourceVersion, after.ResourceVersion)
}

func TestMultipartCreateWritesFinalHeadOnce(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindConfigMap)
	rls := multipartTestRelease(t, 1)
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))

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

func TestMultipartHistoryRejectsExternalSuccessAndAllowsExplicitRescue(t *testing.T) {
	ctx := context.Background()
	for _, pending := range []bool{false, true} {
		t.Run(fmt.Sprint(pending), func(t *testing.T) {
			s := newTestMultipartStorage(t, kubeStorageKindSecret)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))

			if pending {
				foreign := newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusPendingRollback)
				obj, err := newStoredObject(testNamespace, foreign, storageLabelCreatedAt)
				require.NoError(t, err)
				delete(obj.Annotations, storageAnnotationReleaseVersion)
				require.NoError(t, s.backend.create(ctx, obj))
			}

			foreign := newTestReleaseWithStatus(rls.Name, 3, helmreleasecommon.StatusDeployed)
			obj, err := newStoredObject(testNamespace, foreign, storageLabelCreatedAt)
			require.NoError(t, err)
			delete(obj.Annotations, storageAnnotationReleaseVersion)
			require.NoError(t, s.backend.create(ctx, obj))
			s.client.ClearActions()
			history, err := BuildHistory(ctx, rls.Name, s.storage)
			require.NoError(t, err)
			_, err = history.CheckMutation(ctx, 0)
			require.ErrorContains(t, err, "revision 1")
			_, err = history.CheckMutation(ctx, 3)
			require.Error(t, err)
			recovering, err := history.CheckMutation(ctx, 1)
			require.NoError(t, err)
			assert.True(t, recovering)
			assert.Empty(t, s.client.Actions())
			require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 4, helmreleasecommon.StatusDeployed))))
			history, err = BuildHistory(ctx, rls.Name, s.storage)
			require.NoError(t, err)
			recovering, err = history.CheckMutation(ctx, 0)
			require.NoError(t, err)
			assert.False(t, recovering)
		})
	}
}

func TestMultipartInvalidCreatePreservesHistory(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	s.storage.historyLimit = 2
	rls := multipartTestRelease(t, 1)
	rls.Info.Status = helmreleasecommon.StatusSuperseded
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusDeployed))))
	rls.Version = 3
	rls.Labels = map[string]string{multipartRoleLabel: "user-label"}
	require.Error(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
	_, err := s.storage.GetRelease(ctx, rls.Name, 1)
	require.NoError(t, err, "invalid input must be rejected before pruning")
}

func TestMultipartMissingPartIsNotMissingRevision(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
	_, state, err := s.backend.readMultipartState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1})
	require.NoError(t, err)

	part := multipartPartName(state, "resources", state.Groups["resources"].Generation, 0)
	require.NoError(t, s.client.Tracker().Delete(s.backend.gvr(), testNamespace, part))

	_, err = s.storage.GetRelease(ctx, rls.Name, 1)
	require.ErrorIs(t, err, ErrReleaseUndecodable)
	assert.NotErrorIs(t, err, ErrReleaseNotFound)
}

func TestMultipartPreparingPromotionKeepsPredecessorMetadata(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	s.storage.historyLimit = 1
	ordinary := newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed)
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, ordinary)))
	s.client.PrependReactor("create", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		obj := multipartActionObject(t, kubeStorageKindSecret, action)
		if obj.DataKey == multipartChunkKey {
			return true, nil, apierrors.NewTimeoutError("part outcome unknown", 1)
		}

		return false, nil, nil
	})

	changed := multipartTestRelease(t, 1)
	changed.Info.Status = helmreleasecommon.StatusFailed
	require.Error(t, s.storage.Update(ctx, multipartTestAccessor(t, changed)))
	s.client.ReactionChain = s.client.ReactionChain[1:]
	s.client.ClearActions()
	revisions, err := s.storage.Revisions(ctx, ordinary.Name)
	require.NoError(t, err)
	require.Len(t, revisions, 1)
	assert.Equal(t, "deployed", revisions[0].Status)
	assert.Empty(t, s.client.Actions(), "promotion metadata must not load either body")
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, newTestReleaseWithStatus(ordinary.Name, 2, helmreleasecommon.StatusPendingUpgrade))))
	previous, err := s.storage.GetRelease(ctx, ordinary.Name, 1)
	require.NoError(t, err, "the last deployed predecessor must survive pruning")
	assert.Equal(t, "deployed", previous.Status())
}

func TestMultipartRevisionMetadataNeverLoadsBodies(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := context.Background()
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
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

func TestMultipartUnfinishedPromotionRejectsSmallUpdate(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	ordinary := newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed)
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, ordinary)))
	s.client.PrependReactor("update", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if multipartActionObject(t, kubeStorageKindSecret, action).DataKey == multipartStateKey {
			return true, nil, apierrors.NewTimeoutError("publication outcome unknown", 1)
		}

		return false, nil, nil
	})
	require.Error(t, s.storage.Update(ctx, multipartTestAccessor(t, multipartTestRelease(t, 1))))
	s.client.ReactionChain = s.client.ReactionChain[1:]
	ordinary.Manifest = "changed later"
	require.ErrorIs(t, s.storage.Update(ctx, multipartTestAccessor(t, ordinary)), ErrRevisionUnpublished)
	old, err := s.storage.GetRelease(ctx, ordinary.Name, 1)
	require.NoError(t, err)
	assert.NotEqual(t, ordinary.Manifest, old.Manifest())
}
