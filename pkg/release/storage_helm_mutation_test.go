package release

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

// rewriteTestHeadAsHelmUninstall stores the head the way Helm marks an uninstall: the release is
// re-encoded with its own labels only, and the description replaced.
func rewriteTestHeadAsHelmUninstall(t *testing.T, s *testKubeStorage, name string, version int) {
	t.Helper()

	ctx := context.Background()
	head, err := s.backend.get(ctx, testNamespace, storageKey(name, version))
	require.NoError(t, err)
	rls, err := decodeStoredObject(head)
	require.NoError(t, err)

	rls.Info.Status = helmreleasecommon.StatusUninstalling
	rls.Info.Description = "Deletion in progress (or silently failed)"
	obj, err := newStoredObject(testNamespace, rls, storageLabelModifiedAt)
	require.NoError(t, err)

	obj.Annotations = nil
	obj.UID, obj.ResourceVersion, obj.kubeMeta = head.UID, head.ResourceVersion, head.kubeMeta
	require.NoError(t, s.backend.update(ctx, obj))
}

func TestHelmUninstallOfMultipartReleaseFails(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 1))))
			rewriteTestHeadAsHelmUninstall(t, s, "multipart", 1)
			before := multipartTestPartIdentities(ctx, t, s.backend, "multipart", 1)

			h, err := BuildHistory(ctx, "multipart", s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
			require.NoError(t, err)
			s.client.ClearActions()

			err = h.HandleFailedHelmOperations(ctx)
			require.ErrorContains(t, err, "interrupted Helm uninstall")

			for _, action := range s.client.Actions() {
				assert.Equal(t, "get", action.GetVerb())
			}

			assert.Equal(t, before, multipartTestPartIdentities(ctx, t, s.backend, "multipart", 1))
		})
	}
}

func TestUninstallingRevisionsAcceptedByHelmOperationsCheck(t *testing.T) {
	for _, test := range []struct {
		name  string
		setup func(t *testing.T, s *testKubeStorage)
		reads int
	}{
		{name: "nelm uninstall in progress", reads: 1, setup: func(t *testing.T, s *testKubeStorage) {
			require.NoError(t, createTestRevision(t.Context(), t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 1))))
			state := revisionStateFromRelease(multipartTestRelease(t, 1))
			state.Status = helmreleasecommon.StatusUninstalling
			require.NoError(t, updateTestRevisionState(t.Context(), t, s.storage, Revision{Name: "multipart", Namespace: testNamespace, Version: 1}, state, updateRevisionStateOptions{}))
		}},
		{name: "older revision left by Helm", setup: func(t *testing.T, s *testKubeStorage) {
			require.NoError(t, createTestRevision(t.Context(), t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 1))))
			rewriteTestHeadAsHelmUninstall(t, s, "multipart", 1)
			require.NoError(t, createTestRevision(t.Context(), t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus("multipart", 2, helmreleasecommon.StatusDeployed))))
		}},
		{name: "ordinary release", reads: 1, setup: func(t *testing.T, s *testKubeStorage) {
			require.NoError(t, createTestRevision(t.Context(), t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusUninstalling))))
		}},
		{name: "copied stub", reads: 1, setup: func(t *testing.T, s *testKubeStorage) {
			require.NoError(t, createTestRevision(t.Context(), t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 1))))
			putTestCopiedMultipartHead(t, s, "multipart", 1, 2)
			rewriteTestHeadAsHelmUninstall(t, s, "multipart", 2)
		}},
	} {
		for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
			t.Run(string(kind)+"/"+test.name, func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)
				test.setup(t, s)

				h, err := BuildHistory(ctx, "multipart", s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
				require.NoError(t, err)
				s.client.ClearActions()
				s.metadataClient.ClearActions()

				err = h.HandleFailedHelmOperations(ctx)
				require.NoError(t, err)
				assert.Equal(t, test.reads, countActions(s.client.Actions(), "get"))
				assert.Len(t, s.client.Actions(), test.reads)
				assert.Empty(t, s.metadataClient.Actions())
			})
		}
	}
}

func TestHelmRollbackTailIsPreserved(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			source := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, source)))
			putTestCopiedMultipartHead(t, s, source.Name, 1, 2)
			pending := newTestStoredObject(t, newTestReleaseWithStatus(source.Name, 3, helmreleasecommon.StatusPendingRollback))
			pending.Annotations = nil
			require.NoError(t, s.backend.create(ctx, pending))

			h, err := BuildHistory(ctx, source.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
			require.NoError(t, err)
			s.client.ClearActions()

			err = h.HandleFailedHelmOperations(ctx)
			require.NoError(t, err)
			assert.Empty(t, s.client.Actions())

			revisions := historyRevisions(t, h)
			require.Len(t, revisions, 3)

			_, err = getTestRelease(ctx, s.storage, source.Name, 2)
			require.ErrorIs(t, err, ErrReleaseUndecodable)
			require.ErrorContains(t, err, "copied")

			got, err := getTestRelease(ctx, s.storage, source.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, source.Config, got.Config())

			for _, action := range s.client.Actions() {
				_, deletion := action.(k8stesting.DeleteAction)
				assert.False(t, deletion)
			}
		})
	}
}

func TestHistoryChecksHelmOperationsOnRefreshAfterFailedMutation(t *testing.T) {
	for _, test := range []struct {
		name     string
		skip     bool
		explicit bool
		checked  bool
	}{
		{name: "enabled", checked: true},
		{name: "explicit", skip: true, explicit: true, checked: true},
		{name: "skipped", skip: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kubeStorageKindSecret)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

			h, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: test.skip})
			require.NoError(t, err)

			if test.explicit {
				require.NoError(t, h.HandleFailedHelmOperations(ctx))
			}

			revision := historyRevisions(t, h)[0]
			_, err = h.LoadRevision(ctx, revision, LoadRevisionOptions{})
			require.NoError(t, err)
			s.client.ClearActions()
			s.metadataClient.ClearActions()

			_, err = h.LoadRevision(ctx, revision, LoadRevisionOptions{})
			require.NoError(t, err)
			assert.Empty(t, s.client.Actions(), "verified payload index is reused")
			assert.Empty(t, s.metadataClient.Actions(), "verified payload index is reused")

			rewriteTestHeadAsHelmUninstall(t, s, rel.Name, 1)

			createErr := errors.New("create failed")
			s.client.PrependReactor("create", s.backend.gvr().Resource, func(k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, createErr
			})
			require.ErrorIs(t, h.CreateRelease(ctx, multipartTestAccessor(t, multipartTestRelease(t, 2))), createErr)

			_, err = h.Revisions(ctx)
			if test.checked {
				require.ErrorContains(t, err, "interrupted Helm uninstall")
			} else {
				require.NoError(t, err)
			}
		})
	}
}
