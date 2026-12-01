package release

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stesting "k8s.io/client-go/testing"

	v2release "github.com/werf/nelm/v2/pkg/helm/intern/release/v2"
	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

func TestArchiveProjectionDoesNotExposeUnrequestedDefaults(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, multipart := range []bool{false, true} {
			name := "ordinary"
			if multipart {
				name = "multipart"
			}

			t.Run(string(kind)+"/"+name, func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)

				rls := multipartTestRelease(t, 1)
				if !multipart {
					rls.Config = nil
				}

				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
				data, err := s.storage.LoadRevision(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}, LoadRevisionOptions{Archive: true})
				require.NoError(t, err)
				require.NotNil(t, data.Archive)
				assert.Nil(t, data.Archive.Values)
				assert.Nil(t, data.Defaults)
				assert.False(t, data.Loaded.Defaults)

				full, err := s.storage.GetRelease(ctx, rls.Name, 1)
				require.NoError(t, err)
				assert.Equal(t, rls.Chart.Values, full.Releaser().(*helmrelease.Release).Chart.Values)
			})
		}
	}
}

func TestForeignNelmObjectsDoNotBreakReleaseListings(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))

			for key, labels := range map[string]map[string]string{
				"nelm.release.v1.backup": {storageLabelOwner: multipartOwner, multipartRoleLabel: "state", storageLabelName: rls.Name},
				"backup-state":           {storageLabelOwner: multipartOwner, multipartRoleLabel: "state", storageLabelName: rls.Name},
				"application-config":     {storageLabelOwner: multipartOwner},
				"application-values":     {storageLabelOwner: multipartOwner, storageLabelName: rls.Name, storageLabelVersion: "invalid"},
				"application-state":      {storageLabelOwner: multipartOwner, storageLabelName: rls.Name, storageLabelVersion: "2"},
			} {
				require.NoError(t, s.backend.create(ctx, &storedObject{Namespace: testNamespace, Key: key, DataKey: "settings", Body: []byte("settings"), Labels: labels}))
			}

			revisions, err := s.storage.Revisions(ctx, rls.Name)
			require.NoError(t, err)
			require.Len(t, revisions, 1)

			latest, err := s.storage.LatestRevisions(ctx, LatestRevisionsOptions{})
			require.NoError(t, err)
			require.Len(t, latest, 1)

			summaries, err := s.storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{})
			require.NoError(t, err)
			require.Len(t, summaries, 1)
			require.NoError(t, summaries[0].DecodeErr)

			history, err := s.storage.ListRevisionSummaries(ctx, rls.Name, ListRevisionSummariesOptions{})
			require.NoError(t, err)
			require.Len(t, history, 1)
			require.NoError(t, history[0].DecodeErr)
		})
	}
}

func TestInvalidLabelsPreserveHistoryBeforeCreate(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)

			s.storage.historyLimit = 1
			for version, status := range []helmreleasecommon.Status{helmreleasecommon.StatusSuperseded, helmreleasecommon.StatusDeployed} {
				rls := newTestReleaseWithStatus("app", version+1, status)
				obj, err := newStoredObject(testNamespace, rls, storageLabelCreatedAt)
				require.NoError(t, err)
				require.NoError(t, s.backend.create(ctx, obj))
			}

			s.client.PrependReactor("create", s.backend.gvr().Resource, func(k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, assert.AnError
			})
			s.client.ClearActions()

			rls := newTestReleaseWithStatus("app", 3, helmreleasecommon.StatusPendingUpgrade)
			rls.Labels = map[string]string{"team": "invalid/value"}
			createErr := createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls))
			require.Error(t, createErr)

			for _, action := range s.client.Actions() {
				assert.NotContains(t, []string{"create", "update", "delete"}, action.GetVerb())
			}

			revisions, err := s.storage.Revisions(ctx, rls.Name)
			require.NoError(t, err)
			require.Len(t, revisions, 2)
			assert.Equal(t, 1, revisions[0].Version)
			assert.Equal(t, 2, revisions[1].Version)
			require.ErrorContains(t, createErr, "labels")
		})
	}
}

func TestMalformedMultipartStateStillBreaksListing(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			state, _, err := s.backend.readMultipartState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1})
			require.NoError(t, err)
			delete(state.Labels, multipartRoleLabel)
			require.NoError(t, s.backend.update(ctx, state))
			_, err = s.storage.LatestRevisions(ctx, LatestRevisionsOptions{})
			require.Error(t, err)

			state.Labels[multipartRoleLabel] = "part"
			require.NoError(t, s.backend.update(ctx, state))
			_, err = s.storage.LatestRevisions(ctx, LatestRevisionsOptions{})
			require.ErrorContains(t, err, state.Key)
		})
	}
}

func TestMultipartDeleteRetainsStateUntilObjectsDisappear(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, target := range []string{"head", "part", "state"} {
			t.Run(string(kind)+"/"+target, func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)
				rls := multipartTestRelease(t, 1)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
				stateObject, state, err := s.backend.readMultipartState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1})
				require.NoError(t, err)

				targetName := storageKey(rls.Name, 1)
				switch target {
				case "part":
					targetName = multipartPartName(state, "archive", state.Groups["archive"].Generation, 0)
				case "state":
					targetName = stateObject.Key
				}

				object, err := s.client.Tracker().Get(s.backend.gvr(), testNamespace, targetName)
				require.NoError(t, err)
				meta, err := apimeta.Accessor(object)
				require.NoError(t, err)
				meta.SetFinalizers([]string{"test.nelm.io/hold"})

				owners := []metav1.OwnerReference{{APIVersion: "v1", Kind: "ConfigMap", Name: "controller", UID: "owner-uid"}}
				meta.SetOwnerReferences(owners)
				require.NoError(t, s.client.Tracker().Update(s.backend.gvr(), object, testNamespace))
				s.client.PrependReactor("delete", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
					if action.(k8stesting.DeleteAction).GetName() != targetName {
						return false, nil, nil
					}

					pending, err := s.client.Tracker().Get(s.backend.gvr(), testNamespace, targetName)
					require.NoError(t, err)
					pendingMeta, err := apimeta.Accessor(pending)
					require.NoError(t, err)

					if len(pendingMeta.GetFinalizers()) == 0 {
						return false, nil, nil
					}

					assert.Equal(t, owners, pendingMeta.GetOwnerReferences())

					now := metav1.Now()
					pendingMeta.SetDeletionTimestamp(&now)
					require.NoError(t, s.client.Tracker().Update(s.backend.gvr(), pending, testNamespace))

					return true, nil, nil
				})
				require.NoError(t, s.storage.UpdateLabels(ctx, rls.Name, 1, map[string]string{"team": "new"}))

				h, err := BuildHistory(ctx, rls.Name, s.storage)
				require.NoError(t, err)
				require.Len(t, h.Revisions(), 1)

				_, err = h.CheckMutation(ctx, CheckMutationOptions{})
				require.NoError(t, err)

				revision := h.Revisions()[0]
				deleteErr := h.DeleteRelease(ctx, rls.Name, 1)
				_, remaining, err := s.backend.readMultipartState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1})
				require.NoError(t, err)
				assert.False(t, remaining.Deleting)

				_, headErr := s.backend.getObjectMetadata(ctx, testNamespace, storageKey(rls.Name, 1))
				if target == "head" {
					require.NoError(t, headErr)

					_, err := s.storage.GetRelease(ctx, rls.Name, 1)
					require.ErrorIs(t, err, ErrRevisionDeleting)
					_, err = h.LoadRevision(ctx, revision, LoadRevisionOptions{})
					require.ErrorIs(t, err, ErrRevisionDeleting)
				} else {
					require.ErrorIs(t, headErr, ErrReleaseNotFound)
					s.metadataClient.ClearActions()
					assert.Empty(t, h.Revisions())
					assert.Empty(t, s.metadataClient.Actions())
				}

				require.ErrorIs(t, deleteErr, ErrRevisionDeleting)
				require.ErrorContains(t, deleteErr, targetName)
			})
		}
	}
}

func TestMultipartEmptyFieldsMatchOrdinaryCodec(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, empty := range []bool{false, true} {
			name := "nil"
			if empty {
				name = "empty"
			}

			t.Run(string(kind)+"/"+name, func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)
				rls := multipartTestRelease(t, 1)
				rls.Manifest = rls.Config["large"].(string)
				rls.Config, rls.Hooks, rls.Info.Resources = nil, nil, nil

				var fileData []byte
				if empty {
					rls.Config = map[string]any{}
					rls.Hooks = []*helmrelease.Hook{}
					rls.Info.Resources = map[string][]runtime.Object{}
					fileData = []byte{}
				}

				rls.Chart.Files = []*chartcommon.File{{Name: "patches.yaml", Data: fileData}}
				body, err := encodeRelease(rls)
				require.NoError(t, err)
				ordinary, err := decodeRelease(body)
				require.NoError(t, err)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
				full, err := s.storage.GetRelease(ctx, rls.Name, 1)
				require.NoError(t, err)

				multipart := full.Releaser().(*helmrelease.Release)
				assert.Equal(t, ordinary.Config, multipart.Config)
				assert.Equal(t, ordinary.Hooks, multipart.Hooks)
				assert.Equal(t, ordinary.Info.Resources, multipart.Info.Resources)
				data, err := s.storage.LoadRevision(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}, LoadRevisionOptions{Resources: true})
				require.NoError(t, err)
				require.Len(t, data.Resources.Patches, 1)
				assert.Equal(t, ordinary.Chart.Files[0].Data, data.Resources.Patches[0].Data)
			})
		}
	}
}

func TestMultipartStubDescriptionIsDiagnostic(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			rls.Info.Description = "native deployment description"
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
			require.NoError(t, err)
			stub, err := decodeStoredObject(head)
			require.NoError(t, err)
			assert.Equal(t, multipartMessage, stub.Info.Description)

			full, err := s.storage.GetRelease(ctx, rls.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, rls.Info.Description, full.Releaser().(*helmrelease.Release).Info.Description)
		})
	}
}

func TestOrdinaryStorageReadsExactNumbers(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := newTestReleaseWithStatus("ordinary", 1, helmreleasecommon.StatusDeployed)
			rls.Config = map[string]any{"nested": []any{json.Number("1.25"), json.Number("9007199254740993"), "3"}}
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))

			ordinary, err := s.storage.GetRelease(ctx, rls.Name, rls.Version)
			require.NoError(t, err)
			assert.Equal(t, rls.Config, ordinary.Config())

			history, err := BuildHistory(ctx, rls.Name, s.storage)
			require.NoError(t, err)
			fromHistory, err := history.Release(ctx, rls.Version)
			require.NoError(t, err)
			assert.Equal(t, rls.Config, fromHistory.Config())

			cached, err := history.Release(ctx, rls.Version)
			require.NoError(t, err)
			assert.Equal(t, rls.Config, cached.Config())
		})
	}
}

func TestStorageMutationFidelity(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind)+"/status", func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
			rls.Config = map[string]any{"exact": int64(9007199254740993)}
			obj := newTestStoredObject(t, rls)
			require.NoError(t, s.backend.create(ctx, obj))

			state := revisionStateFromRelease(rls)
			state.Status = helmreleasecommon.StatusFailed
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, revisionFromRelease(rls), state, UpdateRevisionStateOptions{}))
			obj, err := s.backend.get(ctx, testNamespace, obj.Key)
			require.NoError(t, err)

			var raw struct{ Config map[string]json.RawMessage }
			require.NoError(t, decodeReleaseBody(obj.Body, &raw))
			assert.Equal(t, "9007199254740993", string(raw.Config["exact"]))
		})
		t.Run(string(kind)+"/promotion", func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			rls.Info.Annotations = map[string]string{"team": "legacy"}
			obj := newTestStoredObject(t, rls)
			obj.Body = encodeHelmRelease(t, rls)
			obj.Annotations = map[string]string{"team": "other"}
			require.NoError(t, s.backend.create(ctx, obj))
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, revisionFromRelease(rls), revisionStateFromRelease(rls), UpdateRevisionStateOptions{}))
			got, err := s.storage.LoadRevisionSummary(ctx, revisionFromRelease(rls))
			require.NoError(t, err)
			assert.Equal(t, "legacy", got.Annotations["team"])
		})
		t.Run(string(kind)+"/stub", func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
			require.NoError(t, err)
			stub, err := decodeStoredObject(head)
			require.NoError(t, err)
			require.Error(t, s.storage.Update(ctx, multipartTestAccessor(t, stub)))
			got, err := s.storage.GetRelease(ctx, rls.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, rls.Manifest, got.Manifest())
		})
		t.Run(string(kind)+"/foreign", func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			obj := newTestStoredObject(t, rls)
			obj.Key = "app-settings"
			obj.Labels[storageLabelVersion] = "1.2.3"
			require.NoError(t, s.backend.create(ctx, obj))
			revs, err := s.storage.Revisions(ctx, rls.Name)
			require.NoError(t, err)
			assert.Len(t, revs, 1)
		})
		t.Run(string(kind)+"/diagnostic", func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			rls.Info.Resources = map[string][]runtime.Object{"Secret": {&unstructured.Unstructured{Object: map[string]any{"data": map[string]any{"key": "synthetic-private-value"}}}}}
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			_, err := s.storage.GetRelease(ctx, rls.Name, 1)
			require.ErrorContains(t, err, "archive")
			assert.NotContains(t, err.Error(), "synthetic-private-value")
		})
	}
}

func TestUnfinishedPromotionKeepsOrdinaryReadAfterInterruptedDelete(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 1, helmreleasecommon.StatusDeployed))))
			s.client.PrependReactor("create", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
				obj := multipartActionObject(t, kind, action)
				if obj.DataKey == multipartChunkKey {
					return true, nil, assert.AnError
				}

				return false, nil, nil
			})
			require.Error(t, s.storage.Update(ctx, multipartTestAccessor(t, rls)))
			s.client.ReactionChain = s.client.ReactionChain[1:]
			s.client.PrependReactor("delete", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: s.backend.gvr().Resource}, action.(k8stesting.DeleteAction).GetName(), assert.AnError)
			})
			require.Error(t, deleteTestRevision(ctx, t, s.storage, rls.Name, 1))
			history, err := BuildHistory(ctx, rls.Name, s.storage)
			require.NoError(t, err)
			data, found, err := history.LoadLastRevision(ctx, LoadRevisionOptions{Resources: true})
			require.NoError(t, err)
			require.True(t, found)
			assert.False(t, data.Multipart)
		})
	}
}

func TestV2ReleaseAdapterPreservesNumbers(t *testing.T) {
	config := map[string]any{"nested": []any{json.Number("1.25"), json.Number("9007199254740993"), "3"}}
	converted, err := ReleaserToV1Release(&v2release.Release{Config: config})
	require.NoError(t, err)
	assert.Equal(t, config, converted.Config)
}
