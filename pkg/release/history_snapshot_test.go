package release

import (
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/werf/logboek"
	helmstatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

func TestReleaseStorageMutationsRequireHistorySnapshot(t *testing.T) {
	ctx := t.Context()

	const name = "app"

	revision := Revision{Name: name, Namespace: testNamespace, Version: 1}
	acc := newTestReleaseAccessor(t, name, 1, helmstatus.StatusPendingInstall)

	for _, tc := range []struct {
		name string
		run  func(*releaseStorage, *historyMetadata) error
	}{
		{"create", func(s *releaseStorage, snapshot *historyMetadata) error {
			return s.Create(ctx, acc, ReleaseStorageHistoryOptions{snapshot: snapshot})
		}},
		{"check", func(s *releaseStorage, snapshot *historyMetadata) error {
			_, err := s.CheckMutation(ctx, name, CheckMutationOptions{snapshot: snapshot})
			return err
		}},
		{"delete", func(s *releaseStorage, snapshot *historyMetadata) error {
			return s.Delete(ctx, name, 1, ReleaseStorageHistoryOptions{snapshot: snapshot})
		}},
		{"update", func(s *releaseStorage, snapshot *historyMetadata) error {
			return s.UpdateRevisionState(ctx, revision, RevisionState{Status: helmstatus.StatusDeployed}, UpdateRevisionStateOptions{snapshot: snapshot})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestMultipartStorage(t, kubeStorageKindSecret)
			for _, snapshot := range []*historyMetadata{nil, {name: name}, {name: "other", loaded: true}} {
				require.ErrorContains(t, tc.run(s.storage, snapshot), "loaded release history snapshot is required")
			}

			assert.Empty(t, s.client.Actions())
			assert.Empty(t, s.metadataClient.Actions())
		})
	}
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
		require.NoError(t, history.CreateRelease(ctx, newTestReleaseAccessor(t, name, version, helmstatus.StatusSuperseded)))
	}

	latest, err := history.Release(ctx, 0)
	require.NoError(t, err)
	assert.Equal(t, 3, latest.Version())
	require.Len(t, history.Revisions(), 2)
	assert.Equal(t, 2, history.Revisions()[0].Version)
	require.NoError(t, history.UpdateReleaseState(ctx, history.Revisions()[1], RevisionState{Status: helmstatus.StatusDeployed}, UpdateReleaseStateOptions{}))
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
	rel := newTestReleaseWithStatus("app", 1, helmstatus.StatusDeployed)
	storage := newMemoryReleaseStorage(t, rel)
	history, err := BuildHistory(ctx, rel.Name, storage)
	require.NoError(t, err)
	initial, err := history.Release(ctx, 1)
	require.NoError(t, err)

	rel.Manifest = "changed"
	require.NoError(t, storage.Update(ctx, multipartTestAccessor(t, rel)))
	require.NoError(t, history.UpdateReleaseState(ctx, history.Revisions()[0], RevisionState{Status: helmstatus.StatusSuperseded}, UpdateReleaseStateOptions{FullRelease: initial}))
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
	require.NoError(t, history.CreateRelease(ctx, newTestReleaseAccessor(t, rel.Name, 3, helmstatus.StatusPendingUpgrade)))
	require.Len(t, history.Revisions(), 2)
	assert.Equal(t, 1, history.Revisions()[0].Version)
	assert.Equal(t, 3, history.Revisions()[1].Version)
}
