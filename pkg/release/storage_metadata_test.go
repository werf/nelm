package release

import (
	"context"
	"fmt"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	common "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

func TestKubeMetadataConfirmsMultipartHeadOnlyWithReleaseVersion(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			genuine := multipartTestRelease(t, 1)
			genuine.Name = "genuine"
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, genuine)))
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 1))))
			putTestCopiedMultipartHead(t, s, "multipart", 1, 2)

			for _, skip := range []bool{true, false} {
				s.client.ClearActions()
				s.metadataClient.ClearActions()

				revisions, err := s.storage.LatestRevisions(ctx, LatestRevisionsOptions{SkipAnnotations: skip})
				require.NoError(t, err)
				assert.Empty(t, s.client.Actions())
				require.Len(t, s.metadataClient.Actions(), 1)
				assert.Equal(t, "list", s.metadataClient.Actions()[0].GetVerb())

				require.Len(t, revisions, 2)
				assert.Equal(t, Metadata{Name: "genuine", Namespace: testNamespace, Version: 1, Status: common.StatusDeployed.String()}, withoutTestStorageDetails(revisions[0]))
				assert.Equal(t, Metadata{Name: "multipart", Namespace: testNamespace, Version: 2, Status: common.StatusPendingRollback.String()}, withoutTestStorageDetails(revisions[1]))
				assert.Nil(t, revisions[1].Annotations)

				if skip {
					assert.Nil(t, revisions[0].Annotations)
				} else {
					assert.Equal(t, storageAnnotationReleaseVersionV1, revisions[0].Annotations[storageAnnotationReleaseVersion])
				}
			}

			revisions, err := s.storage.Revisions(ctx, "multipart")
			require.NoError(t, err)
			require.Len(t, revisions, 2)
		})
	}
}

func TestKubeMultipartStateUpdateOfAmbiguousHeadChecksHistory(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, changed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s changed=%t", kind, changed), func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 1))))

				head, err := s.backend.get(ctx, testNamespace, storageKey("multipart", 1))
				require.NoError(t, err)
				delete(head.Annotations, storageAnnotationReleaseVersion)
				require.NoError(t, s.backend.update(ctx, head))

				h, err := BuildHistory(ctx, "multipart", s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
				require.NoError(t, err)
				require.Len(t, historyRevisions(t, h), 1)

				if changed {
					require.NoError(t, s.storage.UpdateLabels(ctx, "multipart", 1, map[string]string{"external": "change"}))
				}

				s.metadataClient.ClearActions()

				revision := Metadata{Name: "multipart", Namespace: testNamespace, Version: 1}
				err = h.UpdateReleaseState(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, revision.Name, revision.Version, common.StatusFailed)), UpdateReleaseStateOptions{})

				assert.Empty(t, s.metadataClient.Actions())

				if changed {
					require.ErrorContains(t, err, "changed since the history was read")

					return
				}

				require.NoError(t, err)

				updated, err := s.backend.get(ctx, testNamespace, head.Key)
				require.NoError(t, err)
				assert.Equal(t, common.StatusFailed.String(), updated.Labels[storageLabelStatus])
				assert.Equal(t, storageAnnotationReleaseVersionV1, updated.Annotations[storageAnnotationReleaseVersion])
			})
		}
	}
}

func TestReleaseStorage_LatestRevisionsSkipAnnotationsKeepsStoredMetadata(t *testing.T) {
	for name, backend := range map[string]func(t *testing.T, obj *storedObject) storageBackend{
		"secret": func(t *testing.T, obj *storedObject) storageBackend {
			s := newTestKubeStorage(t, kubeStorageKindSecret, "ns", 0)
			putTestKubeObject(t, s, obj)

			return s.backend
		},
		"configmap": func(t *testing.T, obj *storedObject) storageBackend {
			s := newTestKubeStorage(t, kubeStorageKindConfigMap, "ns", 0)
			putTestKubeObject(t, s, obj)

			return s.backend
		},
		"memory": func(t *testing.T, obj *storedObject) storageBackend {
			b := newMemoryStorageBackend()
			require.NoError(t, b.create(context.Background(), obj))

			return b
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			rls := newTestRelease("ns", "app", 1, common.StatusDeployed)
			rls.Info.Annotations = map[string]string{"team": "platform"}
			obj := newTestStoredObject(t, rls)
			b := backend(t, obj)
			storage := newReleaseStorage("ns", b, 0)
			revisions, err := storage.LatestRevisions(ctx, LatestRevisionsOptions{SkipAnnotations: true})
			require.NoError(t, err)
			require.Len(t, revisions, 1)
			assert.Nil(t, revisions[0].Annotations)
			revisions, err = storage.LatestRevisions(ctx, LatestRevisionsOptions{})
			require.NoError(t, err)
			require.Len(t, revisions, 1)
			assert.Equal(t, obj.Annotations, revisions[0].Annotations)
			stored, err := b.get(ctx, "ns", obj.Key)
			require.NoError(t, err)
			assert.Equal(t, obj.Annotations, stored.Annotations)
		})
	}
}

func TestReleaseStorage_PruningStillRejectsInvalidVersions(t *testing.T) {
	ctx := context.Background()
	backend := newMemoryStorageBackend()
	obj := newTestStoredObject(t, newTestRelease(testNamespace, "app", 1, common.StatusDeployed))
	obj.Labels[storageLabelVersion] = "garbage"
	require.NoError(t, backend.create(ctx, obj))
	storage := newReleaseStorage(testNamespace, backend, 1)
	_, err := BuildHistory(ctx, "app", storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.ErrorContains(t, err, "inconsistent version label")
	_, err = backend.get(ctx, testNamespace, obj.Key)
	require.NoError(t, err)
}

func TestReleaseStorage_VersionReadsDoNotKeepAnnotations(t *testing.T) {
	ctx := context.Background()
	rls := newTestReleaseWithStatus("app", 1, common.StatusDeployed)
	rls.Info.Annotations = map[string]string{"team": "platform"}
	storage := newMemoryReleaseStorage(t, rls)

	heads, err := storage.readableRevisions(ctx, testNamespace, "app")
	require.NoError(t, err)
	require.Len(t, heads, 1)
	assert.Nil(t, heads[0].metadata.Annotations)

	revisions, err := storage.Revisions(ctx, "app")
	require.NoError(t, err)
	require.Len(t, revisions, 1)
	assert.Equal(t, "platform", revisions[0].Annotations["team"])
	assert.Equal(t, storageAnnotationReleaseVersionV1, revisions[0].Annotations[storageAnnotationReleaseVersion])

	loaded, err := getTestRelease(ctx, storage, "app", 0)
	require.NoError(t, err)
	assert.Equal(t, revisions[0].Annotations, loaded.Annotations())
}

func withoutTestLabels(revisions []Metadata) []Metadata {
	return lo.Map(revisions, func(revision Metadata, _ int) Metadata {
		revision.Labels = nil

		return revision
	})
}

func withoutTestStorageDetails(revision Metadata) Metadata {
	revision.Annotations, revision.Labels, revision.objectUID = nil, nil, ""

	return revision
}
