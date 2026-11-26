package release

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stesting "k8s.io/client-go/testing"

	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

var _ ReleaseStorager = (*stubStorager)(nil)

type stubStorager struct {
	ReleaseStorager

	deleteErr error
	revisions []Revision
	writeErrs []error
}

func (s *stubStorager) Create(ctx context.Context, rls helmrel.Accessor) error {
	s.writeErrs = append(s.writeErrs, ctx.Err())

	return nil
}

func (s *stubStorager) Delete(ctx context.Context, name string, version int) error {
	return s.deleteErr
}

func (s *stubStorager) GetRelease(ctx context.Context, name string, version int) (helmrel.Accessor, error) {
	return nil, errors.ErrUnsupported
}

func (s *stubStorager) LatestRevisions(ctx context.Context, opts LatestRevisionsOptions) ([]Revision, error) {
	return nil, nil
}

func (s *stubStorager) ListLatestSummaries(ctx context.Context, opts ListLatestSummariesOptions) ([]RevisionSummary, error) {
	return nil, nil
}

func (s *stubStorager) ListRevisionSummaries(ctx context.Context, name string, opts ListRevisionSummariesOptions) ([]RevisionSummary, error) {
	return nil, nil
}

func (s *stubStorager) LoadRevisionSummary(ctx context.Context, revision Revision) (*ReleaseSummary, error) {
	return nil, errors.ErrUnsupported
}

func (s *stubStorager) Revisions(ctx context.Context, name string) ([]Revision, error) {
	return s.revisions, nil
}

func (s *stubStorager) Update(ctx context.Context, rls helmrel.Accessor) error {
	s.writeErrs = append(s.writeErrs, ctx.Err())

	return nil
}

func (s *stubStorager) UpdateLabels(ctx context.Context, name string, version int, labels map[string]string) error {
	return nil
}

func (s *stubStorager) UpdateRevisionState(ctx context.Context, revision Revision, state RevisionState) error {
	s.writeErrs = append(s.writeErrs, ctx.Err())

	return nil
}

func TestDeleteRelease_ErrorIncludesNameAndRevision(t *testing.T) {
	ctx := context.Background()

	storage := &stubStorager{
		deleteErr: errors.New("kube delete failed"),
		revisions: []Revision{
			{Name: "myrelease", Namespace: testNamespace, Version: 3, Status: helmreleasecommon.StatusDeployed.String()},
		},
	}

	history, err := BuildHistory(ctx, "myrelease", storage)
	require.NoError(t, err)

	var delErr error
	require.NotPanics(t, func() {
		delErr = history.DeleteRelease(ctx, "myrelease", 3)
	})

	require.Error(t, delErr)
	require.ErrorIs(t, delErr, storage.deleteErr)
	assert.Contains(t, delErr.Error(), `"myrelease"`)
	assert.Contains(t, delErr.Error(), "revision: 3")
}

func TestHistoryLastRevisionDoesNotSkipCorruption(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed))))
	rls := multipartTestRelease(t, 2)
	rls.Info.Status = helmreleasecommon.StatusFailed
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
	_, state, err := s.backend.readMultipartState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 2})
	require.NoError(t, err)

	part := multipartPartName(state, "archive", state.Groups["archive"].Generation, 0)
	require.NoError(t, s.client.Tracker().Delete(s.backend.gvr(), testNamespace, part))
	history, err := BuildHistory(ctx, rls.Name, s.storage)
	require.NoError(t, err)
	data, found, err := history.LoadLastRevision(ctx, LoadRevisionOptions{Resources: true})
	require.NoError(t, err)
	require.True(t, found)
	require.NotNil(t, data)
	assert.Equal(t, 2, data.Revision.Version)

	_, _, err = history.LastRelease(ctx)
	require.ErrorIs(t, err, ErrReleaseUndecodable)
	assert.NotErrorIs(t, err, ErrReleaseNotFound)
}

func TestHistoryLastRevisionIgnoresOrphanReservation(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 2)
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 1, helmreleasecommon.StatusDeployed))))
	s.client.PrependReactor("create", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		obj := multipartActionObject(t, kubeStorageKindSecret, action)
		if obj.DataKey == multipartChunkKey {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, obj.Key, assert.AnError)
		}

		return false, nil, nil
	})
	require.Error(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
	s.client.ReactionChain = s.client.ReactionChain[1:]
	s.client.PrependReactor("delete", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		key := action.(k8stesting.DeleteAction).GetName()

		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, key, assert.AnError)
	})
	require.Error(t, s.storage.Delete(ctx, rls.Name, 2))
	history, err := BuildHistory(ctx, rls.Name, s.storage)
	require.NoError(t, err)
	data, found, err := history.LoadLastRevision(ctx, LoadRevisionOptions{Resources: true})
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, 1, data.Revision.Version)
}

func TestHistoryLastRevisionSeparatesNumberAndPayload(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			rls.Info.Status = helmreleasecommon.StatusFailed
			require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
			putTestCopiedMultipartHead(t, s, rls.Name, 1, 2)
			s.client.ClearActions()
			history, err := BuildHistory(ctx, rls.Name, s.storage)
			require.NoError(t, err)
			assert.Empty(t, s.client.Actions())

			data, found, err := history.LoadLastRevision(ctx, LoadRevisionOptions{Resources: true})
			require.NoError(t, err)
			require.True(t, found)
			require.NotNil(t, data)
			assert.Equal(t, 1, data.Revision.Version)
			assert.Equal(t, helmreleasecommon.StatusFailed, data.State.Status)
			assert.Equal(t, rls.Manifest, data.Resources.Manifest)
			assert.False(t, data.Loaded.Archive)

			for _, action := range s.client.Actions() {
				if action.GetVerb() == "get" {
					name := action.(k8stesting.GetAction).GetName()
					if strings.Contains(name, ".part-") {
						assert.Contains(t, name, ".resources.")
					}
				}
			}

			revisions := history.Revisions()
			require.Len(t, revisions, 2)
			assert.Equal(t, 2, revisions[1].Version)
			assert.True(t, revisions[1].PayloadAbsent)

			_, err = history.RollbackRevision(ctx, 2)
			require.ErrorIs(t, err, ErrRevisionUnpublished)
			_, err = history.Release(ctx, 2)
			require.ErrorIs(t, err, ErrRevisionUnpublished)
			full, found, err := history.LastRelease(ctx)
			require.NoError(t, err)
			require.True(t, found)
			require.NotNil(t, full)
			assert.Equal(t, 1, full.Version())
			assert.Equal(t, helmreleasecommon.StatusFailed.String(), full.Status())
			assert.Equal(t, rls.Config, full.Config())
		})
	}
}

func TestHistoryLastRevisionValidatesUnpublishedState(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 2)
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 1, helmreleasecommon.StatusDeployed))))
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
	obj, _, err := s.backend.readMultipartState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 2})
	require.NoError(t, err)

	obj.Labels[multipartPhaseLabel] = multipartPhaseAborted
	require.NoError(t, s.backend.update(ctx, obj))
	history, err := BuildHistory(ctx, rls.Name, s.storage)
	require.NoError(t, err)
	_, _, err = history.LoadLastRevision(ctx, LoadRevisionOptions{Resources: true})
	require.ErrorIs(t, err, ErrReleaseUndecodable)
}

func TestHistoryLastRevisionWithoutPublishedData(t *testing.T) {
	ctx := context.Background()
	for _, revisions := range [][]Revision{nil, {{Name: "app", Namespace: testNamespace, Version: 1, Status: "pending-install", PayloadAbsent: true}}} {
		history, err := BuildHistory(ctx, "app", &stubStorager{revisions: revisions})
		require.NoError(t, err)
		data, found, err := history.LoadLastRevision(ctx, LoadRevisionOptions{Resources: true})
		require.NoError(t, err)
		assert.False(t, found)
		assert.Nil(t, data)

		rel, found, err := history.LastRelease(ctx)
		require.NoError(t, err)
		assert.False(t, found)
		assert.Nil(t, rel)
	}
}

func TestHistoryPruningKeepsPublishedDeployed(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	s.storage.historyLimit = 1
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed))))
	s.client.PrependReactor("create", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		obj := multipartActionObject(t, kubeStorageKindSecret, action)
		if obj.DataKey == multipartChunkKey {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, obj.Key, assert.AnError)
		}

		return false, nil, nil
	})
	require.Error(t, s.storage.Create(ctx, multipartTestAccessor(t, multipartTestRelease(t, 2))))
	s.client.ReactionChain = s.client.ReactionChain[1:]
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, newTestReleaseWithStatus("multipart", 3, helmreleasecommon.StatusPendingUpgrade))))
	_, err := s.storage.GetRelease(ctx, "multipart", 1)
	require.NoError(t, err, "an unpublished deployed-looking reservation cannot displace published deployed data")
}

func TestHistoryPruningKeepsRescueAnchorUntilSuccess(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	s.storage.historyLimit = 1
	rls := multipartTestRelease(t, 1)
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
	foreign := newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusDeployed)
	obj, err := newStoredObject(testNamespace, foreign, storageLabelCreatedAt)
	require.NoError(t, err)
	delete(obj.Annotations, storageAnnotationReleaseVersion)
	require.NoError(t, s.backend.create(ctx, obj))
	s.client.PrependReactor("create", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		obj := multipartActionObject(t, kubeStorageKindSecret, action)
		if obj.Key == multipartStateName(rls.Name, 3) {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, obj.Key, assert.AnError)
		}

		return false, nil, nil
	})

	rescue := multipartTestRelease(t, 3)
	rescue.Info.Status = helmreleasecommon.StatusPendingRollback
	require.Error(t, s.storage.Create(ctx, multipartTestAccessor(t, rescue)))
	s.client.ReactionChain = s.client.ReactionChain[1:]
	_, err = s.storage.GetRelease(ctx, rls.Name, 1)
	require.NoError(t, err)
	history, err := BuildHistory(ctx, rls.Name, s.storage)
	require.NoError(t, err)
	_, err = history.CheckMutation(ctx, 0)
	require.ErrorContains(t, err, "revision 1")
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rescue)))
	history, err = BuildHistory(ctx, rls.Name, s.storage)
	require.NoError(t, err)
	_, err = history.CheckMutation(ctx, 0)
	require.ErrorContains(t, err, "revision 1", "publishing a pending rescue is not a successful rescue")

	state := revisionStateFromRelease(rescue)
	state.Status = helmreleasecommon.StatusDeployed
	require.NoError(t, s.storage.UpdateRevisionState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 3}, state))
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 4, helmreleasecommon.StatusPendingUpgrade))))
	_, err = s.storage.GetRelease(ctx, rls.Name, 1)
	require.ErrorIs(t, err, ErrReleaseNotFound, "a successful native rescue releases the old anchor")
}

func TestHistoryPruningRetainsMultipartEvidenceForOrdinaryAnchor(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	rls.Info.Status = helmreleasecommon.StatusSuperseded
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusSuperseded))))

	for _, version := range []int{3, 4} {
		status := helmreleasecommon.StatusSuperseded
		if version == 4 {
			status = helmreleasecommon.StatusDeployed
		}

		obj, err := newStoredObject(testNamespace, newTestReleaseWithStatus(rls.Name, version, status), storageLabelCreatedAt)
		require.NoError(t, err)
		delete(obj.Annotations, storageAnnotationReleaseVersion)
		require.NoError(t, s.backend.create(ctx, obj))
	}

	history, err := BuildHistory(ctx, rls.Name, s.storage)
	require.NoError(t, err)
	recovering, err := history.CheckMutation(ctx, 2)
	require.NoError(t, err)
	require.True(t, recovering)

	s.storage.historyLimit = 1
	rescue := newTestReleaseWithStatus(rls.Name, 5, helmreleasecommon.StatusPendingRollback)
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rescue)))
	history, err = BuildHistory(ctx, rls.Name, s.storage)
	require.NoError(t, err)
	_, err = history.CheckMutation(ctx, 0)
	require.ErrorContains(t, err, "revision 2", "pending rescue cannot erase the evidence of external changes")
	_, err = s.storage.GetRelease(ctx, rls.Name, 1)
	require.NoError(t, err)

	state := revisionStateFromRelease(rescue)
	state.Status = helmreleasecommon.StatusDeployed
	require.NoError(t, s.storage.UpdateRevisionState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 5}, state))
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 6, helmreleasecommon.StatusPendingUpgrade))))
	_, err = s.storage.GetRelease(ctx, rls.Name, 1)
	require.ErrorIs(t, err, ErrReleaseNotFound)
}

func TestHistoryRollbackRevisionSelection(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name      string
		revisions []Revision
		target    int
		want      int
	}{
		{name: "explicit failed target", revisions: []Revision{{Version: 1, Status: "failed"}}, target: 1, want: 1},
		{name: "previous successful", revisions: []Revision{{Version: 1, Status: "superseded"}, {Version: 2, Status: "deployed"}}, want: 1},
		{name: "unpublished tail", revisions: []Revision{{Version: 1, Status: "superseded"}, {Version: 2, Status: "deployed"}, {Version: 3, Status: "pending-rollback", PayloadAbsent: true}}, want: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			history, err := BuildHistory(ctx, "app", &stubStorager{revisions: test.revisions})
			require.NoError(t, err)
			revision, err := history.RollbackRevision(ctx, test.target)
			require.NoError(t, err)
			assert.Equal(t, test.want, revision.Version)
		})
	}
}

func TestHistoryStateUpdatePreservesFullStorageUpdate(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
	history, err := BuildHistory(ctx, rls.Name, s.storage)
	require.NoError(t, err)

	rls.Manifest = "changed manifest"
	rls.Config = map[string]any{"changed": true}
	require.NoError(t, s.storage.Update(ctx, multipartTestAccessor(t, rls)))
	full, err := s.storage.GetRelease(ctx, rls.Name, 1)
	require.NoError(t, err)
	assert.Equal(t, rls.Manifest, full.Manifest())
	assert.Equal(t, rls.Config, full.Config())
	s.client.ClearActions()
	full.SetStatus(helmreleasecommon.StatusFailed)
	require.NoError(t, history.UpdateReleaseState(ctx, NewRevisionFromAccessor(full), revisionStateFromRelease(full.Releaser().(*helmrelease.Release)), UpdateReleaseStateOptions{KeepDeployedTimestamps: true}))

	for _, action := range s.client.Actions() {
		if action.GetVerb() == "get" {
			assert.NotContains(t, action.(k8stesting.GetAction).GetName(), ".part-")
		}
	}
}

func TestHistoryUnknownRecoveryTargetDoesNotRecommendZero(t *testing.T) {
	history, err := BuildHistory(context.Background(), "app", &stubStorager{revisions: []Revision{
		{Version: 1, Multipart: true, Status: "failed"},
		{Version: 2, Status: "deployed"},
	}})
	require.NoError(t, err)
	_, err = history.CheckMutation(context.Background(), 0)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "revision 0")
}

func TestHistory_ReleaseLoadsBodyOnDemand(t *testing.T) {
	ctx := context.Background()

	storage := newMemoryReleaseStorage(t,
		newTestReleaseWithStatus("myrelease", 1, helmreleasecommon.StatusSuperseded),
		newTestReleaseWithStatus("myrelease", 2, helmreleasecommon.StatusDeployed),
	)

	history, err := BuildHistory(ctx, "myrelease", storage)
	require.NoError(t, err)

	revisions := history.Revisions()
	require.Len(t, revisions, 2)
	assert.Equal(t, 1, revisions[0].Version)
	assert.Equal(t, 2, revisions[1].Version)

	rel, err := history.Release(ctx, 1)
	require.NoError(t, err)
	assert.Equal(t, "myrelease", rel.Name())
	assert.Equal(t, 1, rel.Version())
	assert.Equal(t, helmreleasecommon.StatusSuperseded.String(), rel.Status())
}

func TestHistory_RevisionsSnapshotSurvivesDelete(t *testing.T) {
	ctx := context.Background()

	storage := newMemoryReleaseStorage(t,
		newTestReleaseWithStatus("myrelease", 1, helmreleasecommon.StatusSuperseded),
		newTestReleaseWithStatus("myrelease", 2, helmreleasecommon.StatusDeployed),
	)

	history, err := BuildHistory(ctx, "myrelease", storage)
	require.NoError(t, err)

	revisions := history.Revisions()
	require.Len(t, revisions, 2)

	require.NoError(t, history.DeleteRelease(ctx, "myrelease", 1))

	assert.Equal(t, 1, revisions[0].Version, "captured revisions must not be mutated by DeleteRelease")
	assert.Equal(t, helmreleasecommon.StatusSuperseded.String(), revisions[0].Status)
	assert.Equal(t, 2, revisions[1].Version)
	assert.Equal(t, helmreleasecommon.StatusDeployed.String(), revisions[1].Status)
}

func TestHistory_RevisionsStayConsistentAfterMutations(t *testing.T) {
	ctx := context.Background()

	storage := newMemoryReleaseStorage(t,
		newTestReleaseWithStatus("myrelease", 1, helmreleasecommon.StatusDeployed),
	)

	history, err := BuildHistory(ctx, "myrelease", storage)
	require.NoError(t, err)
	require.Len(t, history.Revisions(), 1)

	newRel := newTestReleaseAccessor(t, "myrelease", 2, helmreleasecommon.StatusPendingUpgrade)
	require.NoError(t, history.CreateRelease(ctx, newRel))

	revisions := history.Revisions()
	require.Len(t, revisions, 2)
	assert.Equal(t, 2, revisions[1].Version)
	assert.Equal(t, helmreleasecommon.StatusPendingUpgrade.String(), revisions[1].Status)

	newRel.SetStatus(helmreleasecommon.StatusDeployed)
	require.NoError(t, history.UpdateReleaseState(ctx, NewRevisionFromAccessor(newRel), RevisionState{Status: helmreleasecommon.StatusDeployed}, UpdateReleaseStateOptions{}))

	revisions = history.Revisions()
	require.Len(t, revisions, 2)
	assert.Equal(t, helmreleasecommon.StatusDeployed.String(), revisions[1].Status,
		"UpdateReleaseState must refresh the cached revision status")

	require.NoError(t, history.DeleteRelease(ctx, "myrelease", 1))

	revisions = history.Revisions()
	require.Len(t, revisions, 1)
	assert.Equal(t, 2, revisions[0].Version)
}

func TestHistory_WritesAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	storage := &stubStorager{}

	history, err := BuildHistory(ctx, "myrelease", storage)
	require.NoError(t, err)

	cancel()

	rls, err := helmrel.NewAccessor(newTestReleaseWithStatus("myrelease", 1, helmreleasecommon.StatusFailed))
	require.NoError(t, err)
	require.NoError(t, history.CreateRelease(ctx, rls))
	require.NoError(t, history.UpdateReleaseState(ctx, NewRevisionFromAccessor(rls), RevisionState{Status: helmreleasecommon.StatusFailed}, UpdateReleaseStateOptions{}))
	assert.Equal(t, []error{nil, nil}, storage.writeErrs)
}
