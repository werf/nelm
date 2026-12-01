package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stesting "k8s.io/client-go/testing"

	"github.com/werf/logboek"
	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	chartv2 "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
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

func (s *stubStorager) Create(ctx context.Context, rls helmrel.Accessor, opts ...ReleaseStorageHistoryOptions) error {
	s.writeErrs = append(s.writeErrs, ctx.Err())

	return nil
}

func (s *stubStorager) Delete(ctx context.Context, name string, version int, opts ...ReleaseStorageHistoryOptions) error {
	return s.deleteErr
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

func (s *stubStorager) Revisions(ctx context.Context, name string, opts ...ReleaseStorageHistoryOptions) ([]Revision, error) {
	return s.revisions, nil
}

func (s *stubStorager) Update(ctx context.Context, rls helmrel.Accessor) error {
	s.writeErrs = append(s.writeErrs, ctx.Err())

	return nil
}

func (s *stubStorager) UpdateLabels(ctx context.Context, name string, version int, labels map[string]string) error {
	return nil
}

func (s *stubStorager) UpdateRevisionState(ctx context.Context, revision Revision, state RevisionState, opts UpdateRevisionStateOptions) error {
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

func TestHistoryAllowsExternalSuccessAfterFailedMultipart(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	source := multipartTestRelease(t, 1)
	source.Info.Status = helmreleasecommon.StatusFailed
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, source)))
	head := newTestStoredObject(t, newTestReleaseWithStatus(source.Name, 2, helmreleasecommon.StatusDeployed))
	head.Annotations = nil
	require.NoError(t, s.backend.create(ctx, head))
	history, err := BuildHistory(ctx, source.Name, s.storage)
	require.NoError(t, err)
	_, err = history.CheckMutation(context.Background(), CheckMutationOptions{})
	require.NoError(t, err)
}

func TestHistoryLastRevisionDoesNotSkipCorruption(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed))))
	rls := multipartTestRelease(t, 2)
	rls.Info.Status = helmreleasecommon.StatusFailed
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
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

	_, _, err = lastTestRelease(ctx, history)
	require.ErrorIs(t, err, ErrReleaseUndecodable)
	assert.NotErrorIs(t, err, ErrReleaseNotFound)
}

func TestHistoryLastRevisionIgnoresOrphanReservation(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 2)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 1, helmreleasecommon.StatusDeployed))))
	s.client.PrependReactor("create", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		obj := multipartActionObject(t, kubeStorageKindSecret, action)
		if obj.DataKey == multipartChunkKey {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, obj.Key, assert.AnError)
		}

		return false, nil, nil
	})
	require.Error(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
	s.client.ReactionChain = s.client.ReactionChain[1:]
	s.client.PrependReactor("delete", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		key := action.(k8stesting.DeleteAction).GetName()

		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, key, assert.AnError)
	})
	require.Error(t, deleteTestRevision(ctx, t, s.storage, rls.Name, 2))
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
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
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
			full, found, err := lastTestRelease(ctx, history)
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
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 1, helmreleasecommon.StatusDeployed))))
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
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

		rel, found, err := lastTestRelease(ctx, history)
		require.NoError(t, err)
		assert.False(t, found)
		assert.Nil(t, rel)
	}
}

func TestHistoryPersistedSnapshot(t *testing.T) {
	ctx := context.Background()
	for _, storage := range []*releaseStorage{newMemoryReleaseStorage(t), newTestMultipartStorage(t, kubeStorageKindSecret).storage, newTestMultipartStorage(t, kubeStorageKindConfigMap).storage} {
		rel := newTestReleaseWithStatus("ordinary", 1, helmreleasecommon.StatusPendingUpgrade)
		rel.Chart = &chartv2.Chart{Metadata: &chartv2.Metadata{Name: "app"}, Raw: []*chartcommon.File{{Name: "Chart.yaml"}}, ExtraValues: map[string]any{"runtime": true}}
		rel.Config = map[string]any{}
		rel.Hooks = []*helmrelease.Hook{}
		rel.Info.Resources = map[string][]runtime.Object{}

		h, err := BuildHistory(ctx, rel.Name, struct{ ReleaseStorager }{ReleaseStorager: storage})
		require.NoError(t, err)
		require.NoError(t, h.CreateRelease(ctx, multipartTestAccessor(t, rel)))

		cold, err := BuildHistory(ctx, rel.Name, newReleaseStorage(storage.namespace, storage.backend, storage.historyLimit))
		require.NoError(t, err)
		want, err := cold.Release(ctx, 1)
		require.NoError(t, err)
		got, err := h.Release(ctx, 1)
		require.NoError(t, err)

		expected := want.Releaser().(*helmrelease.Release)
		actual := got.Releaser().(*helmrelease.Release)
		require.Equal(t, expected.Chart, actual.Chart)
		require.Equal(t, expected.Config, actual.Config)
		require.Equal(t, expected.Hooks, actual.Hooks)
		require.Equal(t, expected.Info.Resources, actual.Info.Resources)
		require.NotEmpty(t, rel.Chart.Raw)
		require.NotNil(t, rel.Config)
	}
}

func TestHistoryPruningKeepsPublishedDeployed(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	s.storage.historyLimit = 1
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed))))
	s.client.PrependReactor("create", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		obj := multipartActionObject(t, kubeStorageKindSecret, action)
		if obj.DataKey == multipartChunkKey {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, obj.Key, assert.AnError)
		}

		return false, nil, nil
	})
	require.Error(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 2))))
	s.client.ReactionChain = s.client.ReactionChain[1:]
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus("multipart", 3, helmreleasecommon.StatusPendingUpgrade))))
	_, err := getTestRelease(ctx, s.storage, "multipart", 1)
	require.NoError(t, err, "an unpublished deployed-looking reservation cannot displace published deployed data")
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

func TestHistoryReusesRevisionMetadataAcrossCreate(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)

			const name = "app"
			require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, name, 1, helmreleasecommon.StatusDeployed)))
			s.storage.historyLimit = 2

			s.metadataClient.ClearActions()

			h, err := BuildHistory(ctx, name, storageWithoutContextValues{ReleaseStorager: s.storage})
			require.NoError(t, err)
			_, err = h.CheckMutation(ctx, CheckMutationOptions{})
			require.NoError(t, err)
			require.NoError(t, h.CreateRelease(ctx, newTestReleaseAccessor(t, name, 2, helmreleasecommon.StatusPendingUpgrade)))
			assert.Equal(t, 2, countActions(s.metadataClient.Actions(), "list"), "one list per owner without pruning")

			v2 := h.Revisions()[1]
			require.NoError(t, h.UpdateReleaseState(ctx, v2, RevisionState{Status: helmreleasecommon.StatusDeployed}, UpdateReleaseStateOptions{}))
			require.NoError(t, h.CreateRelease(ctx, newTestReleaseAccessor(t, name, 3, helmreleasecommon.StatusPendingUpgrade)))
			revisions := h.Revisions()
			require.Len(t, revisions, 2)
			assert.Equal(t, []int{2, 3}, []int{revisions[0].Version, revisions[1].Version})
			assert.Equal(t, 3, countActions(s.metadataClient.Actions(), "list"), "the only additional list is for objects of the pruned revision")
			_, err = s.backend.getObjectMetadata(ctx, testNamespace, storageKey(name, 1))
			assert.ErrorIs(t, err, ErrReleaseNotFound)
		})
	}
}

func TestHistoryPruningStopsWhenRevisionIsReplaced(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)

			const name = "app"
			for version := 1; version <= 3; version++ {
				require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, name, version, helmreleasecommon.StatusSuperseded)))
			}

			s.storage.historyLimit = 1

			s.metadataClient.ClearActions()
			h, err := BuildHistory(ctx, name, s.storage)
			require.NoError(t, err)

			key := storageKey(name, 2)
			require.NoError(t, s.backend.delete(ctx, testNamespace, key))
			replacement := newTestStoredObject(t, newTestReleaseWithStatus(name, 2, helmreleasecommon.StatusDeployed))
			require.NoError(t, s.backend.create(ctx, replacement))
			s.client.ClearActions()

			err = h.CreateRelease(ctx, newTestReleaseAccessor(t, name, 4, helmreleasecommon.StatusPendingUpgrade))
			require.True(t, apierrors.IsConflict(err), "%v", err)
			assert.Equal(t, 3, countActions(s.metadataClient.Actions(), "list"), "one inventory for both pruning candidates")
			assert.Zero(t, countActions(s.client.Actions(), "create"))

			revisions := h.Revisions()
			require.Len(t, revisions, 2)
			assert.Equal(t, []int{2, 3}, []int{revisions[0].Version, revisions[1].Version})

			current, err := s.backend.getObjectMetadata(ctx, testNamespace, key)
			require.NoError(t, err)
			assert.Equal(t, replacement.UID, current.UID)

			_, err = s.backend.getObjectMetadata(ctx, testNamespace, storageKey(name, 3))
			require.NoError(t, err)
		})
	}
}

func TestHistoryStopsCreateAfterUnconfirmedMultipartHead(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)

			h, err := BuildHistory(ctx, rel.Name, s.storage)
			require.NoError(t, err)
			s.client.PrependReactor("create", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
				if multipartActionObject(t, kind, action).Key == storageKey(rel.Name, 1) {
					return true, nil, apierrors.NewTimeoutError("head creation not confirmed", 1)
				}

				return false, nil, nil
			})
			require.ErrorContains(t, h.CreateRelease(ctx, multipartTestAccessor(t, rel)), "Helm projection is incomplete")
			assert.Empty(t, h.Revisions())
			s.client.ClearActions()
			s.metadataClient.ClearActions()

			rollback := newTestReleaseAccessor(t, rel.Name, 2, helmreleasecommon.StatusPendingRollback)
			require.ErrorContains(t, h.CreateRelease(ctx, rollback), "retry the command")
			assert.Empty(t, s.client.Actions())
			assert.Empty(t, s.metadataClient.Actions())
			obj, state, err := s.backend.readMultipartState(ctx, revisionFromRelease(rel))
			require.NoError(t, err)
			_, err = s.backend.loadMultipartData(ctx, obj, state, LoadRevisionOptions{Resources: true, Archive: true, Config: true, Defaults: true})
			require.NoError(t, err)
		})
	}
}

func TestHistoryMultipartStatusPreservesObservedHeadMetadata(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			head, err := s.backend.get(ctx, testNamespace, storageKey(rel.Name, 1))
			require.NoError(t, err)

			head.kubeMeta.Finalizers = []string{"example.com/hold"}
			head.kubeMeta.OwnerReferences = []metav1.OwnerReference{{Name: "owner", UID: "owner"}}
			require.NoError(t, s.backend.update(ctx, head))

			history, err := BuildHistory(ctx, rel.Name, s.storage)
			require.NoError(t, err)

			revision := history.Revisions()[0]
			_, err = history.LoadRevision(ctx, revision, LoadRevisionOptions{})
			require.NoError(t, err)
			s.client.ClearActions()
			s.metadataClient.ClearActions()
			require.NoError(t, history.UpdateReleaseState(ctx, revision, RevisionState{Status: helmreleasecommon.StatusSuperseded}, UpdateReleaseStateOptions{}))
			assert.Zero(t, countActions(s.client.Actions(), "get"))
			assert.Zero(t, countActions(s.metadataClient.Actions(), "get"))
			stored, err := s.backend.get(ctx, testNamespace, head.Key)
			require.NoError(t, err)
			assert.Equal(t, head.kubeMeta.Finalizers, stored.kubeMeta.Finalizers)
			assert.Equal(t, head.kubeMeta.OwnerReferences, stored.kubeMeta.OwnerReferences)
		})
	}
}

func TestHistoryRecordsPartialMultipartCreateAfterPruning(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, committed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/committed=%t", kind, committed), func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)
				rel := multipartTestRelease(t, 2)
				require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, rel.Name, 1, helmreleasecommon.StatusSuperseded)))
				s.storage.historyLimit = 1
				history, err := BuildHistory(ctx, rel.Name, s.storage)
				require.NoError(t, err)

				reactors := slices.Clone(s.client.ReactionChain)
				s.client.PrependReactor("create", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
					if multipartActionObject(t, kind, action).Key != storageKey(rel.Name, 2) {
						return false, nil, nil
					}

					if committed {
						for _, reactor := range reactors {
							if reactor.Handles(action) {
								handled, _, err := reactor.React(action)
								require.NoError(t, err)

								if handled {
									break
								}
							}
						}
					}

					return true, nil, apierrors.NewTimeoutError("delayed Helm head response", 1)
				})

				err = history.CreateRelease(ctx, multipartTestAccessor(t, rel))
				assert.Nil(t, history.snapshot.entry(1), "confirmed pruning survives a later error")
				entry := history.snapshot.entry(2)
				require.NotNil(t, entry)
				require.NotNil(t, entry.state)
				require.NotNil(t, entry.state.decoded)
				assert.Equal(t, multipartPhasePublished, entry.state.decoded.Phase)

				if committed {
					require.NoError(t, err)
					require.Len(t, history.Revisions(), 1)
					assert.False(t, entry.state.unresolvedHead)
				} else {
					require.ErrorContains(t, err, "Helm projection is incomplete")
					assert.Empty(t, history.Revisions())
					assert.True(t, entry.state.unresolvedHead)
					assert.Empty(t, history.snapshot.orphans())
					s.client.ClearActions()
					s.metadataClient.ClearActions()
					require.ErrorContains(t, history.CreateRelease(ctx, newTestReleaseAccessor(t, rel.Name, 3, helmreleasecommon.StatusPendingRollback)), "retry the command")
					assert.Empty(t, s.client.Actions())
					assert.Empty(t, s.metadataClient.Actions())
				}
			})
		}
	}
}

func TestHistoryCreateChecksOccupiedDestinationBeforePruning(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)

	const name = "app"
	require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, name, 1, helmreleasecommon.StatusSuperseded)))

	h, err := BuildHistory(ctx, name, s.storage)
	require.NoError(t, err)

	other := newReleaseStorage(testNamespace, s.backend, 0)
	require.NoError(t, createTestRevision(ctx, t, other, newTestReleaseAccessor(t, name, 2, helmreleasecommon.StatusDeployed)))

	s.storage.historyLimit = 1
	s.client.ClearActions()
	s.metadataClient.ClearActions()

	require.ErrorIs(t, h.CreateRelease(ctx, newTestReleaseAccessor(t, name, 2, helmreleasecommon.StatusPendingUpgrade)), ErrReleaseExists)
	assert.Zero(t, countActions(s.client.Actions(), "delete"))
	assert.Zero(t, countActions(s.metadataClient.Actions(), "list"))
}

func TestHistoryStopsCreateAfterPartialMultipartStateUpdate(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rel := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

	h, err := BuildHistory(ctx, rel.Name, s.storage)
	require.NoError(t, err)

	s.client.PrependReactor("update", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		if multipartActionObject(t, kubeStorageKindSecret, action).Key == storageKey(rel.Name, 1) {
			return true, nil, apierrors.NewTimeoutError("head update not confirmed", 1)
		}

		return false, nil, nil
	})

	revision := h.Revisions()[0]
	require.ErrorContains(t, h.UpdateReleaseState(ctx, revision, RevisionState{Status: helmreleasecommon.StatusFailed}, UpdateReleaseStateOptions{}), "Helm projection is incomplete")
	require.ErrorContains(t, h.snapshot.readErr, "Helm projection is incomplete")
	s.client.ClearActions()
	s.metadataClient.ClearActions()

	require.ErrorContains(t, h.CreateRelease(ctx, newTestReleaseAccessor(t, rel.Name, 2, helmreleasecommon.StatusPendingRollback)), "retry the command")
	assert.Empty(t, s.client.Actions())
	assert.Empty(t, s.metadataClient.Actions())
}

func TestHistoryRejectsMultipartProjectionWithoutStateLink(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rel := multipartTestRelease(t, 1)

	h, err := BuildHistory(ctx, rel.Name, s.storage)
	require.NoError(t, err)

	s.client.PrependReactor("create", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		obj, err := apimeta.Accessor(action.(k8stesting.CreateAction).GetObject())
		require.NoError(t, err)

		if obj.GetName() == storageKey(rel.Name, 1) {
			delete(obj.GetLabels(), multipartStateUIDLabel)
		}

		return false, nil, nil
	})
	require.ErrorContains(t, h.CreateRelease(ctx, multipartTestAccessor(t, rel)), "not linked to its state")
	assert.Empty(t, h.Revisions())

	_, _, err = s.backend.readMultipartState(ctx, revisionFromRelease(rel))
	require.NoError(t, err)
}

func TestRevisionSnapshotBelongsToOneHistory(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindConfigMap)

	const name, otherName = "app", "other"
	require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, name, 1, helmreleasecommon.StatusDeployed)))

	h, err := BuildHistory(ctx, name, s.storage)
	require.NoError(t, err)
	require.Len(t, h.Revisions(), 1)

	nextCommand := newReleaseStorage(testNamespace, s.backend, 0)
	require.NoError(t, createTestRevision(ctx, t, nextCommand, newTestReleaseAccessor(t, name, 2, helmreleasecommon.StatusPendingUpgrade)))
	require.NoError(t, createTestRevision(ctx, t, nextCommand, newTestReleaseAccessor(t, otherName, 1, helmreleasecommon.StatusDeployed)))

	s.metadataClient.ClearActions()

	require.Len(t, h.Revisions(), 1)
	assert.Zero(t, countActions(s.metadataClient.Actions(), "list"))

	later, err := BuildHistory(ctx, name, s.storage)
	require.NoError(t, err)
	require.Len(t, later.Revisions(), 2)
	assert.Equal(t, 2, countActions(s.metadataClient.Actions(), "list"))

	revisions, err := s.storage.Revisions(ctx, otherName)
	require.NoError(t, err)
	require.Len(t, revisions, 1)
	assert.Equal(t, otherName, revisions[0].Name)
	assert.Equal(t, 4, countActions(s.metadataClient.Actions(), "list"))
}

func TestHistoryRefreshesConfirmedRevisionsAfterAdapterError(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindConfigMap)

	const name = "app"
	require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, name, 1, helmreleasecommon.StatusSuperseded)))
	s.storage.historyLimit = 1

	h, err := BuildHistory(ctx, name, storageWithCreatePostWriteError{ReleaseStorager: s.storage})
	require.NoError(t, err)
	s.metadataClient.ClearActions()

	require.ErrorContains(t, h.CreateRelease(ctx, newTestReleaseAccessor(t, name, 2, helmreleasecommon.StatusPendingUpgrade)), "post-write hook failed")
	revisions := h.Revisions()
	require.Len(t, revisions, 1)
	assert.Equal(t, 2, revisions[0].Version)
	assert.Equal(t, 1, countActions(s.metadataClient.Actions(), "list"), "only the pruned revision is listed")

	s.client.ClearActions()
	s.metadataClient.ClearActions()
	require.ErrorContains(t, h.CreateRelease(ctx, newTestReleaseAccessor(t, name, 3, helmreleasecommon.StatusPendingRollback)), "retry the command")
	assert.Empty(t, s.client.Actions())
	assert.Empty(t, s.metadataClient.Actions())
}

func TestSnapshotLabelsUpdatePreservesOtherStorageData(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindConfigMap)

	const name = "app"
	require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, name, 1, helmreleasecommon.StatusDeployed)))
	cms := s.client.CoreV1().ConfigMaps(testNamespace)
	key := storageKey(name, 1)
	cm, err := cms.Get(ctx, key, metav1.GetOptions{})
	require.NoError(t, err)

	cm.Data["other"] = "keep"
	cm.BinaryData = map[string][]byte{"other-binary": {0, 1}}
	_, err = cms.Update(ctx, cm, metav1.UpdateOptions{})
	require.NoError(t, err)

	_, err = s.storage.Revisions(ctx, name)
	require.NoError(t, err)

	require.NoError(t, s.storage.UpdateLabels(ctx, name, 1, map[string]string{"team": "blue"}))
	updated, err := cms.Get(ctx, key, metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, cm.Data, updated.Data)
	assert.Equal(t, cm.BinaryData, updated.BinaryData)
	assert.Equal(t, "blue", updated.Labels["team"])
}

func TestHistoryRejectsInvalidRevisionBeforePruning(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)

	const name = "app"
	require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, name, 1, helmreleasecommon.StatusSuperseded)))
	s.storage.historyLimit = 1

	h, err := BuildHistory(ctx, name, s.storage)
	require.NoError(t, err)
	s.client.ClearActions()
	s.metadataClient.ClearActions()

	err = h.CreateRelease(ctx, newTestReleaseAccessor(t, name, 0, helmreleasecommon.StatusPendingUpgrade))
	require.ErrorContains(t, err, "positive revision")
	assert.Empty(t, s.client.Actions())
	assert.Empty(t, s.metadataClient.Actions())
	require.Len(t, h.Revisions(), 1)
	assert.Equal(t, 1, h.Revisions()[0].Version)
}

func TestMemoryHistoryReusesSnapshotAcrossMutations(t *testing.T) {
	ctx := t.Context()

	const name = "app"

	backend := &countingHistoryBackend{storageBackend: newMemoryStorageBackend()}
	storage := newReleaseStorage(testNamespace, backend, 2)
	history, err := BuildHistory(ctx, name, storage)
	require.NoError(t, err)
	require.Empty(t, history.Revisions())
	_, err = history.CheckMutation(ctx, CheckMutationOptions{})
	require.NoError(t, err)

	for version := 1; version <= 3; version++ {
		require.NoError(t, history.CreateRelease(ctx, newTestReleaseAccessor(t, name, version, helmreleasecommon.StatusSuperseded)))
	}

	latest, err := history.Release(ctx, 0)
	require.NoError(t, err)
	assert.Equal(t, 3, latest.Version())
	require.Len(t, history.Revisions(), 2)
	assert.Equal(t, 2, history.Revisions()[0].Version)
	require.NoError(t, history.UpdateReleaseState(ctx, history.Revisions()[1], RevisionState{Status: helmreleasecommon.StatusDeployed}, UpdateReleaseStateOptions{}))
	assert.Equal(t, "deployed", history.Revisions()[1].Status)
	require.NoError(t, history.DeleteRelease(ctx, name, 2))
	require.Len(t, history.Revisions(), 1)
	assert.Equal(t, 1, backend.lists)
}

func TestHistoryRejectsMutationWithLogicalOnlySnapshot(t *testing.T) {
	ctx := t.Context()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rel := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

	history, err := BuildHistory(ctx, rel.Name, storageWithoutSnapshot{ReleaseStorager: s.storage})
	require.NoError(t, err)
	require.Len(t, history.Revisions(), 1)
	s.client.ClearActions()
	s.metadataClient.ClearActions()

	_, err = history.CheckMutation(ctx, CheckMutationOptions{})
	require.ErrorContains(t, err, "loaded release history snapshot is required")
	assert.Empty(t, s.client.Actions())
	assert.Empty(t, s.metadataClient.Actions())
}

func TestMemoryHistoryStatusPreservesCurrentPayload(t *testing.T) {
	ctx := t.Context()
	rel := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
	storage := newMemoryReleaseStorage(t, rel)
	history, err := BuildHistory(ctx, rel.Name, storage)
	require.NoError(t, err)
	initial, err := history.Release(ctx, 1)
	require.NoError(t, err)

	rel.Manifest = "changed"
	require.NoError(t, writeTestOrdinaryRelease(ctx, t, storage, rel))
	require.NoError(t, history.UpdateReleaseState(ctx, history.Revisions()[0], RevisionState{Status: helmreleasecommon.StatusSuperseded}, UpdateReleaseStateOptions{FullRelease: initial}))
	stored, err := history.Release(ctx, 1)
	require.NoError(t, err)
	assert.Equal(t, "changed", stored.Manifest())
}

func TestHistoryPruningKeepsLastDeployedWithUnpublishedTail(t *testing.T) {
	ctx := logboek.NewContext(t.Context(), logboek.NewLogger(io.Discard, io.Discard))
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rel := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
	head, err := s.backend.get(ctx, testNamespace, storageKey(rel.Name, 1))
	require.NoError(t, err)
	stub, err := decodeStoredObject(head)
	require.NoError(t, err)

	stub.Version = 2
	require.NoError(t, s.backend.create(ctx, newTestStoredObject(t, stub)))

	s.storage.historyLimit = 2
	history, err := BuildHistory(ctx, rel.Name, s.storage)
	require.NoError(t, err)
	_, found, err := history.LoadLastRevision(ctx, LoadRevisionOptions{Resources: true})
	require.NoError(t, err)
	require.True(t, found)
	require.True(t, history.Revisions()[1].PayloadAbsent)
	require.NoError(t, history.CreateRelease(ctx, newTestReleaseAccessor(t, rel.Name, 3, helmreleasecommon.StatusPendingUpgrade)))
	require.Len(t, history.Revisions(), 2)
	assert.Equal(t, 1, history.Revisions()[0].Version)
	assert.Equal(t, 3, history.Revisions()[1].Version)
}

func TestOrdinaryHistoryStatusReusesExactPayload(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, operation := range []string{"create", "read", "stale", "unseen"} {
			for _, adapter := range []string{"direct", "embedded"} {
				t.Run(string(kind)+"/"+adapter+"/"+operation, func(t *testing.T) {
					s := newTestMultipartStorage(t, kind)

					var storage ReleaseStorager = s.storage
					if adapter == "embedded" {
						storage = struct{ ReleaseStorager }{ReleaseStorager: storage}
					}

					rel := newTestReleaseWithStatus("ordinary", 1, helmreleasecommon.StatusDeployed)
					rel.Config = map[string]any{"exact": json.Number("9007199254740993")}

					h, err := BuildHistory(ctx, rel.Name, storage)
					require.NoError(t, err)

					// Model an admission controller modifying metadata before the API records the object.
					s.client.PrependReactor("create", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
						object := action.(k8stesting.CreateAction).GetObject().(metav1.Object)
						annotations := object.GetAnnotations()
						annotations["admission.example/keep"] = "yes"
						object.SetAnnotations(annotations)
						object.SetFinalizers([]string{"example/hold"})

						return false, nil, nil
					})

					full := multipartTestAccessor(t, rel)
					require.NoError(t, h.CreateRelease(ctx, full))

					if operation != "create" {
						newCommand := newReleaseStorage(testNamespace, s.backend, s.storage.historyLimit)

						storage = newCommand
						if adapter == "embedded" {
							storage = struct{ ReleaseStorager }{ReleaseStorager: storage}
						}

						h, err = BuildHistory(ctx, rel.Name, storage)
						require.NoError(t, err)

						if operation != "unseen" {
							data, found, err := h.LoadLastRevision(ctx, LoadRevisionOptions{Resources: true})
							require.NoError(t, err)
							require.True(t, found)

							full, err = FullRevisionAccessor(ctx, data)
							require.NoError(t, err)
						}
					}

					if operation == "stale" {
						head, err := s.backend.get(ctx, testNamespace, storageKey(rel.Name, 1))
						require.NoError(t, err)

						head.Annotations["changed"] = "after-read"
						require.NoError(t, s.backend.update(ctx, head))
					}

					if operation == "stale" || operation == "unseen" {
						full = nil
					}

					s.client.ClearActions()

					state := revisionStateFromRelease(rel)
					state.Status = helmreleasecommon.StatusSuperseded
					require.NoError(t, h.UpdateReleaseState(ctx, revisionFromRelease(rel), state, UpdateReleaseStateOptions{FullRelease: full}))

					want := 0
					if operation == "stale" || operation == "unseen" {
						want = 1
					}

					assert.Equal(t, want, countActions(s.client.Actions(), "get"))
					s.client.ClearActions()

					loaded, err := h.Release(ctx, 1)
					require.NoError(t, err)
					assert.Equal(t, "superseded", loaded.Labels()["status"])
					loaded.Config()["exact"] = "caller modification"
					again, err := h.Release(ctx, 1)
					require.NoError(t, err)
					assert.Equal(t, json.Number("9007199254740993"), again.Config()["exact"])
					assert.Equal(t, 2, countActions(s.client.Actions(), "get"), "independent reads do not share ordinary payloads")

					saved, err := s.backend.get(ctx, testNamespace, storageKey(rel.Name, 1))
					require.NoError(t, err)
					assert.Equal(t, "yes", saved.Annotations["admission.example/keep"])
					assert.Equal(t, []string{"example/hold"}, saved.kubeMeta.Finalizers)

					if operation == "stale" {
						assert.Equal(t, "after-read", saved.Annotations["changed"])
					}

					var raw struct{ Config map[string]json.RawMessage }
					require.NoError(t, decodeReleaseBody(saved.Body, &raw))
					assert.Equal(t, "9007199254740993", string(raw.Config["exact"]))
				})
			}
		}
	}
}

func TestCommandStorageReusesMultipartState(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

			history, err := BuildHistory(ctx, rel.Name, s.storage)
			require.NoError(t, err)

			revisions := history.Revisions()
			require.Len(t, revisions, 1)
			s.client.ClearActions()

			revision := revisions[0]
			_, err = history.LoadRevision(ctx, revision, LoadRevisionOptions{Resources: true})
			require.NoError(t, err)
			require.NoError(t, history.CreateRelease(ctx, newTestReleaseAccessor(t, rel.Name, 2, helmreleasecommon.StatusPendingUpgrade)))
			state := revisionStateFromRelease(rel)
			state.Status = helmreleasecommon.StatusSuperseded
			require.NoError(t, history.UpdateReleaseState(ctx, revision, state, UpdateReleaseStateOptions{KeepDeployedTimestamps: true}))

			stateReads := 0
			for _, action := range s.client.Actions() {
				if get, ok := action.(k8stesting.GetAction); ok && get.GetName() == multipartStateName(rel.Name, 1) {
					stateReads++
				}
			}

			assert.Equal(t, 1, stateReads)
			s.client.ClearActions()
			require.NoError(t, history.UpdateReleaseState(ctx, revision, state, UpdateReleaseStateOptions{KeepDeployedTimestamps: true}))
			assert.Equal(t, state.Status.String(), history.Revisions()[0].Status)

			for _, action := range s.client.Actions() {
				if get, ok := action.(k8stesting.GetAction); ok {
					assert.NotEqual(t, storageKey(rel.Name, 1), get.GetName())
					assert.NotEqual(t, multipartStateName(rel.Name, 1), get.GetName())
				}
			}
		})
	}
}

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
			require.NoError(t, history.UpdateReleaseState(ctx, history.Revisions()[0], RevisionState{Status: helmreleasecommon.StatusSuperseded}, UpdateReleaseStateOptions{}))
			require.NoError(t, history.UpdateReleaseState(ctx, history.Revisions()[1], RevisionState{Status: helmreleasecommon.StatusDeployed}, UpdateReleaseStateOptions{}))

			assert.Zero(t, countActions(s.metadataClient.Actions(), "get"))
			assert.Equal(t, 2, countActions(s.metadataClient.Actions(), "list"), "history heads and states")
			assert.Equal(t, 3, countActions(s.client.Actions(), "get"), "first read of state, resources and config")
		})
	}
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

func TestOrdinaryHistoryDoesNotReusePayloadRewrittenOnUpdate(t *testing.T) {
	ctx := t.Context()
	s := newTestMultipartStorage(t, kubeStorageKindConfigMap)
	rel := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
	rel.Manifest = "original"
	full := multipartTestAccessor(t, rel)
	history, err := BuildHistory(ctx, rel.Name, s.storage)
	require.NoError(t, err)
	require.NoError(t, history.CreateRelease(ctx, full))
	revision := history.Revisions()[0]

	s.client.PrependReactor("update", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		object := action.(k8stesting.UpdateAction).GetObject().(*corev1.ConfigMap)
		admitted, err := decodeRelease([]byte(object.Data[kubeStorageDataKey]))
		require.NoError(t, err)

		admitted.Manifest = "server rewrite"
		body, err := encodeRelease(admitted)
		require.NoError(t, err)

		object.Data[kubeStorageDataKey] = string(body)

		return false, nil, nil
	})

	opts := UpdateReleaseStateOptions{FullRelease: full}
	require.NoError(t, history.UpdateReleaseState(ctx, revision, RevisionState{Status: helmreleasecommon.StatusFailed}, opts))

	s.client.ReactionChain = s.client.ReactionChain[1:]
	_, err = history.LoadRevision(ctx, revision, LoadRevisionOptions{})
	require.NoError(t, err)
	require.NoError(t, history.UpdateReleaseState(ctx, revision, RevisionState{Status: helmreleasecommon.StatusSuperseded}, opts))
	stored, err := getTestRelease(ctx, s.storage, rel.Name, 1)
	require.NoError(t, err)
	assert.Equal(t, "server rewrite", stored.Manifest())
}
