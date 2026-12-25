package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stesting "k8s.io/client-go/testing"

	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	chartv2 "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

func TestDeleteRelease_ErrorIncludesNameAndRevision(t *testing.T) {
	ctx := context.Background()

	backend := &instrumentedBackend{storageBackend: newMemoryStorageBackend(), deleteErr: errors.New("kube delete failed")}
	require.NoError(t, backend.create(ctx, newTestStoredObject(t, newTestReleaseWithStatus("myrelease", 3, helmreleasecommon.StatusDeployed))))

	history, err := BuildHistory(ctx, "myrelease", newReleaseStorage(testNamespace, backend, 0), BuildHistoryOptions{})
	require.NoError(t, err)

	delErr := history.DeleteRelease(ctx, "myrelease", 3)
	require.ErrorIs(t, delErr, backend.deleteErr)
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
	_, err := BuildHistory(ctx, source.Name, s.storage, BuildHistoryOptions{})
	require.NoError(t, err)
}

func TestHistoryCreateChecksOccupiedDestinationBeforePruning(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)

	const name = "app"
	require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, name, 1, helmreleasecommon.StatusSuperseded)))

	h, err := BuildHistory(ctx, name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)

	other := newReleaseStorage(testNamespace, s.backend, 0)
	require.NoError(t, createTestRevision(ctx, t, other, newTestReleaseAccessor(t, name, 2, helmreleasecommon.StatusDeployed)))

	s.storage.historyLimit = 1
	s.client.ClearActions()
	s.metadataClient.ClearActions()

	require.ErrorIs(t, h.CreateRelease(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, name, 2, helmreleasecommon.StatusPendingUpgrade))), ErrReleaseExists)
	assert.Zero(t, countActions(s.client.Actions(), "delete"))
	assert.Zero(t, countActions(s.metadataClient.Actions(), "list"))
}

func TestHistoryCreateRequiresWholeRelease(t *testing.T) {
	ctx := t.Context()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rel := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

	h, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)

	revisions := historyRevisions(t, h)
	require.Len(t, revisions, 1)

	s.client.ClearActions()
	s.metadataClient.ClearActions()

	stored := NewReleaseFromRevision(t.Context(), revisions[0], h)
	require.ErrorContains(t, h.CreateRelease(ctx, stored), "not loaded as a whole", "a revision that was not read as a whole is rejected without reading the storage")
	assert.Zero(t, countActions(s.client.Actions(), "get"))
	assert.Zero(t, countActions(s.metadataClient.Actions(), "list"))

	require.NoError(t, stored.LoadFull(ctx))
	require.ErrorIs(t, h.CreateRelease(ctx, stored), ErrReleaseExists)
}

func TestHistoryDoesNotReuseHeadAfterDeletionReadbackError(t *testing.T) {
	ctx := t.Context()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rel := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
	history, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{})
	require.NoError(t, err)

	revision := historyRevisions(t, history)[0]
	_, err = history.LoadRevision(ctx, revision, LoadRevisionOptions{})
	require.NoError(t, err)

	headKey := storageKey(rel.Name, 1)
	deleteErr := fmt.Errorf("delete Helm head: %w", apierrors.NewTimeoutError("delete response lost", 1))
	s.client.PrependReactor("delete", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.(k8stesting.DeleteAction).GetName() != headKey {
			return false, nil, nil
		}

		require.NoError(t, s.client.Tracker().Delete(s.backend.gvr(), testNamespace, headKey))

		return true, nil, deleteErr
	})

	failed := false
	s.metadataClient.PrependReactor("get", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		if !failed && action.(k8stesting.GetAction).GetName() == headKey {
			failed = true

			return true, nil, apierrors.NewTooManyRequests("retry metadata read", 1)
		}

		return false, nil, nil
	})

	err = history.DeleteRelease(ctx, rel.Name, 1)
	require.ErrorIs(t, err, deleteErr)
	require.True(t, failed)

	_, err = history.LoadRevision(ctx, revision, LoadRevisionOptions{})
	require.ErrorIs(t, err, ErrReleaseNotFound)

	s.client.ClearActions()

	err = history.UpdateReleaseState(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, rel.Name, 1, helmreleasecommon.StatusFailed)), UpdateReleaseStateOptions{})
	require.ErrorIs(t, err, ErrReleaseNotFound)
	assert.Zero(t, countActions(s.client.Actions(), "update"))
}

func TestHistoryLastRevisionDoesNotSkipCorruption(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed))))
	rls := multipartTestRelease(t, 2)
	rls.Info.Status = helmreleasecommon.StatusFailed
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
	_, state, err := s.backend.readMultipartState(ctx, Metadata{Name: rls.Name, Namespace: testNamespace, Version: 2})
	require.NoError(t, err)

	part := multipartPartName(state, "archive", 0)
	require.NoError(t, s.client.Tracker().Delete(s.backend.gvr(), testNamespace, part))
	history, err := BuildHistory(ctx, rls.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)
	data, found, err := loadLastTestRevision(ctx, history, LoadRevisionOptions{Resources: true})
	require.NoError(t, err)
	require.True(t, found)
	require.NotNil(t, data)
	assert.Equal(t, 2, data.Version())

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
	history, err := BuildHistory(ctx, rls.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)
	data, found, err := loadLastTestRevision(ctx, history, LoadRevisionOptions{Resources: true})
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, 1, data.Version())
}

func TestHistoryLastRevisionRejectsCopiedStubWithoutFallingBack(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			putTestCopiedMultipartHead(t, s, rel.Name, 1, 2)
			history, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
			require.NoError(t, err)
			require.Len(t, historyRevisions(t, history), 2)
			s.client.ClearActions()

			_, _, err = loadLastTestRevision(ctx, history, LoadRevisionOptions{Resources: true})
			require.ErrorIs(t, err, ErrReleaseUndecodable)
			_, err = getTestRelease(ctx, s.storage, rel.Name, 0)
			require.ErrorIs(t, err, ErrReleaseUndecodable)

			for _, action := range s.client.Actions() {
				if get, ok := action.(k8stesting.GetAction); ok {
					assert.NotContains(t, get.GetName(), ".part-")
				}
			}

			full, err := historyTestRelease(ctx, history, 1)
			require.NoError(t, err)
			assert.Equal(t, rel.Config, full.Config())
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

			history, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
			require.NoError(t, err)

			revision := historyRevisions(t, history)[0]
			_, err = history.LoadRevision(ctx, revision, LoadRevisionOptions{})
			require.NoError(t, err)
			s.client.ClearActions()
			s.metadataClient.ClearActions()
			require.NoError(t, history.UpdateReleaseState(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, rel.Name, 1, helmreleasecommon.StatusSuperseded)), UpdateReleaseStateOptions{}))
			assert.Zero(t, countActions(s.client.Actions(), "get"))
			assert.Zero(t, countActions(s.metadataClient.Actions(), "get"))
			stored, err := s.backend.get(ctx, testNamespace, head.Key)
			require.NoError(t, err)
			assert.Equal(t, head.kubeMeta.Finalizers, stored.kubeMeta.Finalizers)
			assert.Equal(t, head.kubeMeta.OwnerReferences, stored.kubeMeta.OwnerReferences)
		})
	}
}

func TestHistoryPersistedSnapshot(t *testing.T) {
	ctx := context.Background()
	for _, storage := range []*ReleaseStorage{newMemoryReleaseStorage(t), newTestMultipartStorage(t, kubeStorageKindSecret).storage, newTestMultipartStorage(t, kubeStorageKindConfigMap).storage} {
		rel := newTestReleaseWithStatus("ordinary", 1, helmreleasecommon.StatusPendingUpgrade)
		rel.Chart = &chartv2.Chart{Metadata: &chartv2.Metadata{Name: "app"}, Raw: []*chartcommon.File{{Name: "Chart.yaml"}}, ExtraValues: map[string]any{"runtime": true}}
		rel.Config = map[string]any{}
		rel.Hooks = []*helmrelease.Hook{}
		rel.Info.Resources = map[string][]runtime.Object{}

		h, err := BuildHistory(ctx, rel.Name, storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
		require.NoError(t, err)
		require.NoError(t, h.CreateRelease(ctx, NewReleaseFromAccessor(multipartTestAccessor(t, rel))))

		cold, err := BuildHistory(ctx, rel.Name, newReleaseStorage(storage.namespace, storage.backend, storage.historyLimit), BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
		require.NoError(t, err)
		want, err := historyTestRelease(ctx, cold, 1)
		require.NoError(t, err)
		got, err := historyTestRelease(ctx, h, 1)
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

func TestHistoryPruningRequiresReadableLastDeployed(t *testing.T) {
	ctx := t.Context()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rel := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
	putTestCopiedMultipartHead(t, s, rel.Name, 1, 2)
	head, err := s.backend.get(ctx, rel.Namespace, storageKey(rel.Name, 2))
	require.NoError(t, err)
	stub, err := decodeStoredObject(head)
	require.NoError(t, err)

	stub.Info.Status = helmreleasecommon.StatusDeployed
	head.Labels[storageLabelStatus] = stub.Info.Status.String()
	head.Body, err = encodeRelease(stub)
	require.NoError(t, err)
	require.NoError(t, s.backend.update(ctx, head))

	s.storage.historyLimit = 2
	history, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)
	s.client.ClearActions()
	require.ErrorIs(t, history.CreateRelease(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, rel.Name, 3, helmreleasecommon.StatusPendingUpgrade))), ErrReleaseUndecodable)
	assert.Zero(t, countActions(s.client.Actions(), "delete"))
	assert.Zero(t, countActions(s.client.Actions(), "create"))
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
			h, err := BuildHistory(ctx, name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
			require.NoError(t, err)

			key := storageKey(name, 2)
			require.NoError(t, s.backend.delete(ctx, testNamespace, key))
			replacement := newTestStoredObject(t, newTestReleaseWithStatus(name, 2, helmreleasecommon.StatusDeployed))
			require.NoError(t, s.backend.create(ctx, replacement))
			s.client.ClearActions()

			err = h.CreateRelease(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, name, 4, helmreleasecommon.StatusPendingUpgrade)))
			require.ErrorContains(t, err, "revision 2 changed since the history was read")
			assert.Equal(t, 2, countActions(s.metadataClient.Actions(), "list"), "one Helm list and one shared parts inventory")
			assert.Zero(t, countActions(s.client.Actions(), "create"))

			revisions := historyRevisions(t, h)
			require.Len(t, revisions, 2)
			assert.Equal(t, []int{2, 3}, []int{revisions[0].Version, revisions[1].Version})

			current, err := s.backend.getObjectMetadata(ctx, testNamespace, key)
			require.NoError(t, err)
			assert.Equal(t, replacement.UID, current.UID)

			_, err = s.backend.getObjectMetadata(ctx, testNamespace, storageKey(name, 3))
			require.NoError(t, err)

			s.metadataClient.ClearActions()
			require.NoError(t, h.CreateRelease(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, name, 4, helmreleasecommon.StatusPendingUpgrade))), "the retry prunes by reread heads")
			revisions = historyRevisions(t, h)
			assert.Equal(t, 4, revisions[len(revisions)-1].Version)
			assert.Equal(t, coldHistoryRevisions(t, s.storage, name), revisions)
		})
	}
}

func TestHistoryReadsMultipartHeadOncePerUpgrade(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

			history, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
			require.NoError(t, err)

			revisions := historyRevisions(t, history)
			require.Len(t, revisions, 1)
			s.client.ClearActions()

			revision := revisions[0]
			_, err = history.LoadRevision(ctx, revision, LoadRevisionOptions{Resources: true})
			require.NoError(t, err)
			require.NoError(t, history.CreateRelease(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, rel.Name, 2, helmreleasecommon.StatusPendingUpgrade))))
			require.NoError(t, history.UpdateReleaseState(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, rel.Name, 1, helmreleasecommon.StatusSuperseded)), UpdateReleaseStateOptions{KeepDeployedTimestamps: true}))

			stateReads := 0
			for _, action := range s.client.Actions() {
				if get, ok := action.(k8stesting.GetAction); ok && get.GetName() == storageKey(rel.Name, 1) {
					stateReads++
				}
			}

			assert.Equal(t, 1, stateReads)
			s.client.ClearActions()
			require.NoError(t, history.UpdateReleaseState(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, rel.Name, 1, helmreleasecommon.StatusSuperseded)), UpdateReleaseStateOptions{KeepDeployedTimestamps: true}))
			assert.Equal(t, helmreleasecommon.StatusSuperseded.String(), historyRevisions(t, history)[0].Status)

			for _, action := range s.client.Actions() {
				if get, ok := action.(k8stesting.GetAction); ok {
					assert.NotEqual(t, storageKey(rel.Name, 1), get.GetName())
				}
			}
		})
	}
}

func TestHistoryRecordsFailedOrdinaryCreateAfterPruning(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, committed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/committed=%t", kind, committed), func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)

				const name = "app"
				require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, name, 1, helmreleasecommon.StatusSuperseded)))
				require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, name, 2, helmreleasecommon.StatusDeployed)))
				s.storage.historyLimit = 2
				history, err := BuildHistory(ctx, name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
				require.NoError(t, err)

				reactors := slices.Clone(s.client.ReactionChain)
				s.client.PrependReactor("create", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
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

					return true, nil, apierrors.NewTimeoutError("create response lost", 1)
				})

				create := func() error {
					return history.CreateRelease(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, name, 3, helmreleasecommon.StatusPendingUpgrade)))
				}
				require.ErrorContains(t, create(), "create response lost")

				s.client.ReactionChain = reactors

				_, err = s.backend.getObjectMetadata(ctx, testNamespace, storageKey(name, 1))
				require.ErrorIs(t, err, ErrReleaseNotFound, "confirmed pruning survives a later error")
				assert.Equal(t, coldHistoryRevisions(t, s.storage, name), historyRevisions(t, history))

				if committed {
					require.ErrorIs(t, create(), ErrReleaseExists)
				} else {
					require.NoError(t, create())
				}

				assert.Equal(t, coldHistoryRevisions(t, s.storage, name), historyRevisions(t, history))
			})
		}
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
				history, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
				require.NoError(t, err)

				reactors := slices.Clone(s.client.ReactionChain)
				s.client.PrependReactor("update", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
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

				err = history.CreateRelease(ctx, NewReleaseFromAccessor(multipartTestAccessor(t, rel)))
				_, pruneErr := s.backend.getObjectMetadata(ctx, testNamespace, storageKey(rel.Name, 1))
				require.ErrorIs(t, pruneErr, ErrReleaseNotFound, "confirmed pruning survives a later error")

				if committed {
					require.NoError(t, err)
					require.Len(t, historyRevisions(t, history), 1)
				} else {
					require.ErrorContains(t, err, "retry with the same release payload")
					assert.Equal(t, coldHistoryRevisions(t, s.storage, rel.Name), historyRevisions(t, history))
					require.NoError(t, history.CreateRelease(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, rel.Name, 3, helmreleasecommon.StatusPendingRollback))))
					assert.Equal(t, coldHistoryRevisions(t, s.storage, rel.Name), historyRevisions(t, history))
				}
			})
		}
	}
}

func TestHistoryRefreshesAfterPartialMultipartStateUpdate(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rel := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

	h, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)

	s.client.PrependReactor("update", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		if multipartActionObject(t, kubeStorageKindSecret, action).Key == storageKey(rel.Name, 1) {
			return true, nil, apierrors.NewTimeoutError("head update not confirmed", 1)
		}

		return false, nil, nil
	})

	require.ErrorContains(t, h.UpdateReleaseState(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, rel.Name, 1, helmreleasecommon.StatusFailed)), UpdateReleaseStateOptions{}), "head update not confirmed")
	s.metadataClient.ClearActions()

	require.NoError(t, h.CreateRelease(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, rel.Name, 2, helmreleasecommon.StatusPendingRollback))))
	assert.NotZero(t, countActions(s.metadataClient.Actions(), "list"), "the next create rereads history")
	assert.Equal(t, coldHistoryRevisions(t, s.storage, rel.Name), historyRevisions(t, h))
}

func TestHistoryRefreshesAfterUnconfirmedMultipartHead(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)

			h, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
			require.NoError(t, err)
			s.client.PrependReactor("update", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
				if multipartActionObject(t, kind, action).Key == storageKey(rel.Name, 1) {
					return true, nil, apierrors.NewTimeoutError("head creation not confirmed", 1)
				}

				return false, nil, nil
			})
			require.ErrorContains(t, h.CreateRelease(ctx, NewReleaseFromAccessor(multipartTestAccessor(t, rel))), "retry with the same release payload")
			s.client.ClearActions()
			s.metadataClient.ClearActions()

			rollback := newTestReleaseAccessor(t, rel.Name, 2, helmreleasecommon.StatusPendingRollback)
			require.NoError(t, h.CreateRelease(ctx, NewReleaseFromAccessor(rollback)))
			assert.NotZero(t, countActions(s.metadataClient.Actions(), "list"), "the next create rereads history")
			assert.Equal(t, coldHistoryRevisions(t, s.storage, rel.Name), historyRevisions(t, h))
			_, err = historyTestRelease(ctx, h, 1)
			require.ErrorIs(t, err, ErrReleaseNotFound, "the reservation is not a published revision")
		})
	}
}

func TestHistoryRefreshesMetadataAfterMutationError(t *testing.T) {
	const name = "app"

	for _, test := range []struct {
		name   string
		mutate func(ctx context.Context, h *History) error
		want   map[int]string
	}{
		{
			name: "create",
			mutate: func(ctx context.Context, h *History) error {
				return h.CreateRelease(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, name, 3, helmreleasecommon.StatusPendingUpgrade)))
			},
			want: map[int]string{1: "superseded", 2: "deployed", 3: "pending-upgrade"},
		},
		{
			name: "update",
			mutate: func(ctx context.Context, h *History) error {
				return h.UpdateReleaseState(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, name, 2, helmreleasecommon.StatusFailed)), UpdateReleaseStateOptions{})
			},
			want: map[int]string{1: "superseded", 2: "failed"},
		},
		{
			name:   "delete",
			mutate: func(ctx context.Context, h *History) error { return h.DeleteRelease(ctx, name, 1) },
			want:   map[int]string{2: "deployed"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			backend := &instrumentedBackend{storageBackend: newMemoryStorageBackend()}
			require.NoError(t, backend.create(ctx, newTestStoredObject(t, newTestReleaseWithStatus(name, 1, helmreleasecommon.StatusSuperseded))))
			require.NoError(t, backend.create(ctx, newTestStoredObject(t, newTestReleaseWithStatus(name, 2, helmreleasecommon.StatusDeployed))))

			h, err := BuildHistory(ctx, name, newReleaseStorage(testNamespace, backend, 0), BuildHistoryOptions{})
			require.NoError(t, err)

			backend.writeErr = errors.New("write response lost")
			require.ErrorIs(t, test.mutate(ctx, h), backend.writeErr)
			backend.writeErr = nil
			assert.Equal(t, 1, backend.lists, "the failed write itself does not reread history")

			backend.listErr = errors.New("list unavailable")
			_, err = h.Revisions(ctx)
			require.ErrorIs(t, err, backend.listErr)
			backend.listErr = nil

			got := map[int]string{}
			for _, revision := range historyRevisions(t, h) {
				got[revision.Version] = revision.Status
			}

			assert.Equal(t, test.want, got)
			assert.Equal(t, 3, backend.lists)

			historyRevisions(t, h)
			assert.Equal(t, 3, backend.lists, "refreshed metadata is cached again")
		})
	}
}

func TestHistoryRejectsInvalidRevisionBeforePruning(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)

	const name = "app"
	require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, name, 1, helmreleasecommon.StatusSuperseded)))
	s.storage.historyLimit = 1

	h, err := BuildHistory(ctx, name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)
	s.client.ClearActions()
	s.metadataClient.ClearActions()

	err = h.CreateRelease(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, name, 0, helmreleasecommon.StatusPendingUpgrade)))
	require.ErrorContains(t, err, "positive revision")
	assert.Empty(t, s.client.Actions())
	assert.Empty(t, s.metadataClient.Actions())
	require.Len(t, historyRevisions(t, h), 1)
	assert.Equal(t, 1, historyRevisions(t, h)[0].Version)
}

func TestHistoryRejectsPublishedMultipartHeadWithoutRole(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rel := multipartTestRelease(t, 1)

	h, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)

	s.client.PrependReactor("update", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		obj, err := apimeta.Accessor(action.(k8stesting.UpdateAction).GetObject())
		require.NoError(t, err)

		if obj.GetName() == storageKey(rel.Name, 1) {
			delete(obj.GetLabels(), multipartRoleLabel)
		}

		return false, nil, nil
	})
	require.ErrorIs(t, h.CreateRelease(ctx, NewReleaseFromAccessor(multipartTestAccessor(t, rel))), ErrReleaseUndecodable)
	assert.Equal(t, coldHistoryRevisions(t, s.storage, rel.Name), historyRevisions(t, h))

	_, err = historyTestRelease(ctx, h, rel.Version)
	require.ErrorIs(t, err, ErrReleaseUndecodable)
}

func TestHistoryRelistsAfterLoadRevisionMetadataError(t *testing.T) {
	ctx := t.Context()
	backend := &instrumentedBackend{storageBackend: newMemoryStorageBackend()}
	rel := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
	require.NoError(t, backend.create(ctx, newTestStoredObject(t, rel)))

	history, err := BuildHistory(ctx, rel.Name, newReleaseStorage(testNamespace, backend, 0), BuildHistoryOptions{})
	require.NoError(t, err)
	revision := historyRevisions(t, history)[0]

	obj := newTestStoredObject(t, rel)
	obj.Labels[storageLabelVersion] = "2"
	require.NoError(t, backend.update(ctx, obj))

	data, err := history.LoadRevision(ctx, revision, LoadRevisionOptions{})
	require.ErrorContains(t, err, "inconsistent version label")
	assert.Nil(t, data)

	require.NoError(t, backend.update(ctx, newTestStoredObject(t, newTestReleaseWithStatus(rel.Name, 1, helmreleasecommon.StatusFailed))))

	revisions := historyRevisions(t, history)
	assert.Equal(t, 2, backend.lists, "metadata that failed to record is reread")
	require.Len(t, revisions, 1)
	assert.Equal(t, helmreleasecommon.StatusFailed.String(), revisions[0].Status)
}

func TestHistoryReplacedRevisionIsNotFound(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, multipart := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/multipart=%t", kind, multipart), func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)
				revision := func(version int, status helmreleasecommon.Status, payload string) helmrel.Accessor {
					rls := newTestReleaseWithStatus("multipart", version, status)
					rls.Config = map[string]any{}

					if multipart {
						rls = multipartTestRelease(t, version)
						rls.Info.Status = status
					}

					rls.Config["payload"] = payload

					return multipartTestAccessor(t, rls)
				}

				require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, "multipart", 1, helmreleasecommon.StatusDeployed)))
				require.NoError(t, createTestRevision(ctx, t, s.storage, revision(2, helmreleasecommon.StatusFailed, "old")))
				s.storage.historyLimit = 2
				history, err := BuildHistory(ctx, "multipart", s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
				require.NoError(t, err)

				selected := historyRevisions(t, history)[1]
				unread := NewReleaseFromRevision(ctx, selected, history)
				loaded := NewReleaseFromRevision(ctx, selected, history)
				require.NoError(t, loaded.LoadFull(ctx))

				if multipart {
					require.NoError(t, unread.LoadHead(ctx))
				}

				s.client.PrependReactor("create", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
					return true, nil, apierrors.NewTimeoutError("create response lost", 1)
				})
				require.Error(t, history.CreateRelease(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, "multipart", 3, helmreleasecommon.StatusPendingUpgrade))))

				s.client.ReactionChain = s.client.ReactionChain[1:]

				require.NoError(t, history.CreateRelease(ctx, NewReleaseFromAccessor(revision(2, helmreleasecommon.StatusPendingRollback, "new"))))

				_, err = unread.Config(ctx)
				require.ErrorIs(t, err, ErrReleaseNotFound)
				err = history.UpdateReleaseState(ctx, loaded.WithStatus(ctx, helmreleasecommon.StatusSuperseded), UpdateReleaseStateOptions{})
				require.ErrorIs(t, err, ErrReleaseNotFound)

				replacement, err := historyTestRelease(ctx, history, 2)
				require.NoError(t, err)
				assert.Equal(t, "new", replacement.Config()["payload"])
				assert.Equal(t, helmreleasecommon.StatusPendingRollback.String(), replacement.Status())
			})
		}
	}
}

func TestHistoryReusesLinkedMultipartHead(t *testing.T) {
	for _, checked := range []bool{false, true} {
		t.Run(fmt.Sprintf("checked=%t", checked), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kubeStorageKindSecret)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

			history, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: !checked})
			require.NoError(t, err)
			s.metadataClient.ClearActions()

			_, err = history.LoadRevision(ctx, historyRevisions(t, history)[0], LoadRevisionOptions{})
			require.NoError(t, err)
			assert.Zero(t, countActions(s.metadataClient.Actions(), "get"))
		})
	}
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

			h, err := BuildHistory(ctx, name, s.storage, BuildHistoryOptions{})
			require.NoError(t, err)

			v2 := newTestReleaseAccessor(t, name, 2, helmreleasecommon.StatusPendingUpgrade)
			require.NoError(t, h.CreateRelease(ctx, NewReleaseFromAccessor(v2)))
			assert.Equal(t, 2, countActions(s.metadataClient.Actions(), "list"), "one Helm history list and one preflight for leftover parts")

			v2.SetStatus(helmreleasecommon.StatusDeployed)
			require.NoError(t, h.UpdateReleaseState(ctx, NewReleaseFromAccessor(v2), UpdateReleaseStateOptions{}))
			require.NoError(t, h.CreateRelease(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, name, 3, helmreleasecommon.StatusPendingUpgrade))))
			revisions := historyRevisions(t, h)
			require.Len(t, revisions, 2)
			assert.Equal(t, []int{2, 3}, []int{revisions[0].Version, revisions[1].Version})
			assert.Equal(t, 3, countActions(s.metadataClient.Actions(), "list"), "one shared inventory for pruning and the destination")
			_, err = s.backend.getObjectMetadata(ctx, testNamespace, storageKey(name, 1))
			assert.ErrorIs(t, err, ErrReleaseNotFound)
		})
	}
}

func TestHistoryRollbackRevisionSelection(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name      string
		revisions []Metadata
		target    int
		want      int
	}{
		{name: "explicit failed target", revisions: []Metadata{{Version: 1, Status: "failed"}}, target: 1, want: 1},
		{name: "previous successful", revisions: []Metadata{{Version: 1, Status: "superseded"}, {Version: 2, Status: "deployed"}}, want: 1},
		{name: "pending tail", revisions: []Metadata{{Version: 1, Status: "superseded"}, {Version: 2, Status: "deployed"}, {Version: 3, Status: "pending-rollback"}}, want: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			revision, err := newTestHistoryOfRevisions("app", test.revisions).RollbackRevision(ctx, test.target)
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

	history, err := BuildHistory(ctx, "myrelease", storage, BuildHistoryOptions{})
	require.NoError(t, err)

	revisions := historyRevisions(t, history)
	require.Len(t, revisions, 2)
	assert.Equal(t, 1, revisions[0].Version)
	assert.Equal(t, 2, revisions[1].Version)

	rel, err := historyTestRelease(ctx, history, 1)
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

	history, err := BuildHistory(ctx, "myrelease", storage, BuildHistoryOptions{})
	require.NoError(t, err)

	revisions := historyRevisions(t, history)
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

	history, err := BuildHistory(ctx, "myrelease", storage, BuildHistoryOptions{})
	require.NoError(t, err)
	require.Len(t, historyRevisions(t, history), 1)

	newRel := newTestReleaseAccessor(t, "myrelease", 2, helmreleasecommon.StatusPendingUpgrade)
	require.NoError(t, history.CreateRelease(ctx, NewReleaseFromAccessor(newRel)))

	revisions := historyRevisions(t, history)
	require.Len(t, revisions, 2)
	assert.Equal(t, 2, revisions[1].Version)
	assert.Equal(t, helmreleasecommon.StatusPendingUpgrade.String(), revisions[1].Status)

	newRel.SetStatus(helmreleasecommon.StatusDeployed)
	require.NoError(t, history.UpdateReleaseState(ctx, NewReleaseFromAccessor(newRel), UpdateReleaseStateOptions{}))

	revisions = historyRevisions(t, history)
	require.Len(t, revisions, 2)
	assert.Equal(t, helmreleasecommon.StatusDeployed.String(), revisions[1].Status,
		"UpdateReleaseState must refresh the cached revision status")

	require.NoError(t, history.DeleteRelease(ctx, "myrelease", 1))

	revisions = historyRevisions(t, history)
	require.Len(t, revisions, 1)
	assert.Equal(t, 2, revisions[0].Version)
}

func TestHistory_WritesAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	backend := &instrumentedBackend{storageBackend: newMemoryStorageBackend()}

	history, err := BuildHistory(ctx, "myrelease", newReleaseStorage(testNamespace, backend, 0), BuildHistoryOptions{})
	require.NoError(t, err)

	cancel()

	rls, err := helmrel.NewAccessor(newTestReleaseWithStatus("myrelease", 1, helmreleasecommon.StatusFailed))
	require.NoError(t, err)
	require.NoError(t, history.CreateRelease(ctx, NewReleaseFromAccessor(rls)))
	require.NoError(t, history.UpdateReleaseState(ctx, NewReleaseFromAccessor(rls), UpdateReleaseStateOptions{}))
	assert.Equal(t, []error{nil, nil}, backend.writeCtxErrs)
}

func TestMemoryHistoryReusesSnapshotAcrossMutations(t *testing.T) {
	ctx := t.Context()

	const name = "app"

	backend := &instrumentedBackend{storageBackend: newMemoryStorageBackend()}
	storage := newReleaseStorage(testNamespace, backend, 2)
	history, err := BuildHistory(ctx, name, storage, BuildHistoryOptions{})
	require.NoError(t, err)
	require.Empty(t, historyRevisions(t, history))

	for version := 1; version <= 3; version++ {
		require.NoError(t, history.CreateRelease(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, name, version, helmreleasecommon.StatusSuperseded))))
	}

	latest, err := historyTestRelease(ctx, history, 0)
	require.NoError(t, err)
	assert.Equal(t, 3, latest.Version())
	require.Len(t, historyRevisions(t, history), 2)
	assert.Equal(t, 2, historyRevisions(t, history)[0].Version)
	latest.SetStatus(helmreleasecommon.StatusDeployed)
	require.NoError(t, history.UpdateReleaseState(ctx, NewReleaseFromAccessor(latest), UpdateReleaseStateOptions{}))
	assert.Equal(t, "deployed", historyRevisions(t, history)[1].Status)
	require.NoError(t, history.DeleteRelease(ctx, name, 2))
	require.Len(t, historyRevisions(t, history), 1)
	assert.Equal(t, 1, backend.lists)
}

func TestMemoryHistoryStatusWritesSuppliedRelease(t *testing.T) {
	ctx := t.Context()
	rel := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
	rel.Manifest = "original"
	storage := newMemoryReleaseStorage(t, rel)
	history, err := BuildHistory(ctx, rel.Name, storage, BuildHistoryOptions{})
	require.NoError(t, err)
	initial, err := historyTestRelease(ctx, history, 1)
	require.NoError(t, err)

	rel.Manifest = "changed"
	require.NoError(t, writeTestOrdinaryRelease(ctx, t, storage, rel))
	initial.SetStatus(helmreleasecommon.StatusSuperseded)
	require.NoError(t, history.UpdateReleaseState(ctx, NewReleaseFromAccessor(initial), UpdateReleaseStateOptions{}))
	stored, err := historyTestRelease(ctx, history, 1)
	require.NoError(t, err)
	assert.Equal(t, "original", stored.Manifest())
	assert.Equal(t, helmreleasecommon.StatusSuperseded.String(), stored.Status())
}

func TestMultipartHistoryKeepsCreatedRevisionIdentity(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	history, err := BuildHistory(ctx, rls.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)
	require.NoError(t, history.CreateRelease(ctx, NewReleaseFromAccessor(multipartTestAccessor(t, rls))))
	revisions := historyRevisions(t, history)
	require.Len(t, revisions, 1)
	assert.True(t, testHeadIsMultipart(t, s, rls.Name, 1))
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

			history, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{})
			require.NoError(t, err)

			data, found, err := loadLastTestRevision(ctx, history, LoadRevisionOptions{Resources: true})
			require.NoError(t, err)
			require.True(t, found)

			config, err := data.Config(ctx)
			require.NoError(t, err)
			assert.Equal(t, rel.Config, config)
			require.NoError(t, history.CreateRelease(ctx, NewReleaseFromAccessor(multipartTestAccessor(t, multipartTestRelease(t, 2)))))
			require.NoError(t, history.UpdateReleaseState(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, rel.Name, 1, helmreleasecommon.StatusSuperseded)), UpdateReleaseStateOptions{}))
			require.NoError(t, history.UpdateReleaseState(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, rel.Name, 2, helmreleasecommon.StatusDeployed)), UpdateReleaseStateOptions{}))

			assert.Zero(t, countActions(s.metadataClient.Actions(), "get"))

			var selectors []string
			for _, a := range s.metadataClient.Actions() {
				if listed, ok := a.(k8stesting.ListAction); ok && a.GetVerb() == "list" {
					selectors = append(selectors, listed.GetListRestrictions().Labels.String())
				}
			}

			require.Equal(t, []string{"name=multipart,owner=helm", "name=multipart,owner=nelm,version=2"}, selectors)
			assert.Equal(t, 2, countActions(s.client.Actions(), "get"), "first read of state and resources with config")
		})
	}
}

func TestOrdinaryHistoryStatusReusesExactPayload(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, operation := range []string{"create", "read", "unseen"} {
			t.Run(string(kind)+"/"+operation, func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)

				rel := newTestReleaseWithStatus("ordinary", 1, helmreleasecommon.StatusDeployed)
				rel.Config = map[string]any{"exact": json.Number("9007199254740993")}

				h, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
				require.NoError(t, err)

				s.client.PrependReactor("create", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
					object := action.(k8stesting.CreateAction).GetObject().(metav1.Object)
					annotations := object.GetAnnotations()
					annotations["admission.example/keep"] = "yes"
					object.SetAnnotations(annotations)
					object.SetFinalizers([]string{"example/hold"})

					return false, nil, nil
				})

				full := multipartTestAccessor(t, rel)
				require.NoError(t, h.CreateRelease(ctx, NewReleaseFromAccessor(full)))

				if operation != "create" {
					h, err = BuildHistory(ctx, rel.Name, newReleaseStorage(testNamespace, s.backend, s.storage.historyLimit), BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
					require.NoError(t, err)
				}

				if operation == "read" {
					last, found, err := loadLastTestRevision(ctx, h, LoadRevisionOptions{Resources: true})
					require.NoError(t, err)
					require.True(t, found)

					full, err = testFullRelease(ctx, last)
					require.NoError(t, err)
				}

				target, err := full.Copy()
				require.NoError(t, err)
				target.SetStatus(helmreleasecommon.StatusSuperseded)

				s.client.ClearActions()

				require.NoError(t, h.UpdateReleaseState(ctx, NewReleaseFromAccessor(target), UpdateReleaseStateOptions{}))

				assert.Zero(t, countActions(s.client.Actions(), "get"))
				s.client.ClearActions()

				loaded, err := historyTestRelease(ctx, h, 1)
				require.NoError(t, err)
				assert.Equal(t, "superseded", loaded.Labels()["status"])
				loaded.Config()["exact"] = "caller modification"
				again, err := historyTestRelease(ctx, h, 1)
				require.NoError(t, err)
				assert.Equal(t, json.Number("9007199254740993"), again.Config()["exact"])
				assert.Equal(t, 2, countActions(s.client.Actions(), "get"), "independent reads do not share ordinary payloads")

				saved, err := s.backend.get(ctx, testNamespace, storageKey(rel.Name, 1))
				require.NoError(t, err)
				assert.Equal(t, "yes", saved.Annotations["admission.example/keep"])
				assert.Equal(t, []string{"example/hold"}, saved.kubeMeta.Finalizers)

				var raw struct{ Config map[string]json.RawMessage }
				require.NoError(t, decodeReleaseBody(saved.Body, &raw))
				assert.Equal(t, "9007199254740993", string(raw.Config["exact"]))
			})
		}
	}
}

func TestOrdinaryHistoryStatusUpdateRejectsStaleCache(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, tc := range []struct {
			name      string
			read      bool
			promotion bool
		}{
			{name: "create"},
			{name: "read", read: true},
			{name: "read before promotion", read: true, promotion: true},
		} {
			t.Run(string(kind)+"/"+tc.name, func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)

				rel := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusFailed)
				if tc.promotion {
					rel = statusGrowthTestRelease(t, testNamespace, "app")
				}

				full := multipartTestAccessor(t, rel)
				if tc.read {
					require.NoError(t, createTestRevision(ctx, t, s.storage, full))
				}

				history, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
				require.NoError(t, err)

				if tc.read {
					last, found, err := loadLastTestRevision(ctx, history, LoadRevisionOptions{Resources: true})
					require.NoError(t, err)
					require.True(t, found)

					full, err = testFullRelease(ctx, last)
					require.NoError(t, err)
				} else {
					require.NoError(t, history.CreateRelease(ctx, NewReleaseFromAccessor(full)))
				}

				head, err := s.backend.get(ctx, testNamespace, storageKey(rel.Name, 1))
				require.NoError(t, err)

				head.Labels["team"] = "blue"
				head.Annotations["changed"] = "after-read"
				require.NoError(t, s.backend.update(ctx, head))

				target, err := full.Copy()
				require.NoError(t, err)
				target.SetStatus(helmreleasecommon.StatusSuperseded)

				s.client.ClearActions()

				err = history.UpdateReleaseState(ctx, NewReleaseFromAccessor(target), UpdateReleaseStateOptions{KeepDeployedTimestamps: true})
				assert.True(t, apierrors.IsConflict(err), "%v", err)
				assert.Zero(t, countActions(s.client.Actions(), "create"), "an already stale head must not leave promotion parts")

				current, err := s.backend.get(ctx, testNamespace, head.Key)
				require.NoError(t, err)
				assert.Equal(t, "failed", current.Labels[storageLabelStatus])
				assert.Equal(t, "blue", current.Labels["team"])
				assert.Equal(t, "after-read", current.Annotations["changed"])
				assert.Equal(t, head.Body, current.Body)
			})
		}
	}
}

func TestOrdinaryHistoryStatusUpdateUsesSuppliedOrdinaryBodyAfterObservation(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			rel := newTestLifecycleRelease(t, false)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

			history, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
			require.NoError(t, err)

			_, found, err := loadLastTestRevision(ctx, history, LoadRevisionOptions{Resources: true})
			require.NoError(t, err)
			require.True(t, found)

			s.client.ClearActions()

			full := multipartTestAccessor(t, rel)
			rel.Manifest = "manifest from the accessor"

			full.SetStatus(helmreleasecommon.StatusSuperseded)
			require.NoError(t, history.UpdateReleaseState(ctx, NewReleaseFromAccessor(full), UpdateReleaseStateOptions{KeepDeployedTimestamps: true}))

			assert.Zero(t, countActions(s.client.Actions(), "get"))

			data, err := history.LoadRevision(ctx, revisionFromRelease(rel), LoadRevisionOptions{Resources: true})
			require.NoError(t, err)

			want := revisionStateFromInfo(rel.Info)
			want.Status = helmreleasecommon.StatusSuperseded
			assertRevisionDataState(t, want, data)
			assert.Equal(t, rel.Manifest, data.Resources.Manifest)
			assert.Equal(t, rel.Config, data.Config)
		})
	}
}

func TestRevisionSnapshotBelongsToOneHistory(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindConfigMap)

	const name, otherName = "app", "other"
	require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, name, 1, helmreleasecommon.StatusDeployed)))

	h, err := BuildHistory(ctx, name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)
	require.Len(t, historyRevisions(t, h), 1)

	nextCommand := newReleaseStorage(testNamespace, s.backend, 0)
	require.NoError(t, createTestRevision(ctx, t, nextCommand, newTestReleaseAccessor(t, name, 2, helmreleasecommon.StatusPendingUpgrade)))
	require.NoError(t, createTestRevision(ctx, t, nextCommand, newTestReleaseAccessor(t, otherName, 1, helmreleasecommon.StatusDeployed)))

	s.metadataClient.ClearActions()

	require.Len(t, historyRevisions(t, h), 1)
	assert.Zero(t, countActions(s.metadataClient.Actions(), "list"))

	later, err := BuildHistory(ctx, name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)
	require.Len(t, historyRevisions(t, later), 2)
	assert.Equal(t, 1, countActions(s.metadataClient.Actions(), "list"))

	revisions, err := s.storage.Revisions(ctx, otherName)
	require.NoError(t, err)
	require.Len(t, revisions, 1)
	assert.Equal(t, otherName, revisions[0].Name)
	assert.Equal(t, 2, countActions(s.metadataClient.Actions(), "list"))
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
