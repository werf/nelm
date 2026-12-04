package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stesting "k8s.io/client-go/testing"

	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

func TestDelayedPromotionCleanup(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, outcome := range []string{"delayed", "changed", "missing"} {
			t.Run(string(kind)+"/"+outcome, func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)
				rel := newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusFailed)
				rel.Labels = map[string]string{"retired": "old"}
				rel.Info.Annotations = map[string]string{"audit.example/retired": "old"}
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

				var delayed *storedObject

				headKey := storageKey(rel.Name, 1)
				s.client.PrependReactor("update", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
					obj := multipartActionObject(t, kind, action)
					if obj.Key == headKey {
						delayed = obj

						return true, nil, apierrors.NewTimeoutError("delayed promotion", 1)
					}

					return false, nil, nil
				})

				rel.Labels, rel.Info.Annotations = nil, nil
				rel.Config = multipartTestRelease(t, 1).Config
				require.ErrorContains(t, writeTestOrdinaryRelease(ctx, t, s.storage, rel), "projection is incomplete")
				require.NotNil(t, delayed)
				require.NotContains(t, delayed.Labels, "retired")
				require.NotContains(t, delayed.Annotations, "audit.example/retired")

				s.client.ReactionChain = s.client.ReactionChain[1:]
				switch outcome {
				case "changed":
					require.NoError(t, s.storage.UpdateLabels(ctx, rel.Name, 1, map[string]string{"modified": "true"}))
				case "missing":
					require.NoError(t, s.backend.delete(ctx, testNamespace, headKey))
				case "delayed":
					s.storage.historyLimit = 1
				}

				s.client.ClearActions()
				s.metadataClient.ClearActions()
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(rel.Name, 2, helmreleasecommon.StatusDeployed))))

				stateReads := 0
				for _, a := range s.client.Actions() {
					if a.GetVerb() == "get" {
						require.Equal(t, multipartStateName(rel.Name, 1), a.(k8stesting.GetAction).GetName())

						stateReads++
					}
				}

				headReads := 0
				for _, a := range s.metadataClient.Actions() {
					if a.GetVerb() == "get" && a.(k8stesting.GetAction).GetName() == headKey {
						headReads++
					}
				}

				require.Equal(t, 1, headReads, "orphan cleanup checks the predecessor after a delayed promotion")

				if outcome == "missing" {
					require.Zero(t, stateReads)
				} else {
					require.Equal(t, 1, stateReads)
				}

				if outcome == "delayed" {
					require.NoError(t, s.backend.update(ctx, delayed))
					got, err := getTestRelease(ctx, s.storage, rel.Name, 1)
					require.NoError(t, err)
					require.Equal(t, rel.Config, got.Config())
				} else {
					objects, err := s.backend.multipartMetadata(ctx, testNamespace, rel.Name, 1)
					require.NoError(t, err)
					require.Empty(t, objects)
				}
			})
		}
	}
}

func TestMultipartCleanupPreservesLinkedStateWithBackupHead(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			head, err := s.backend.get(ctx, testNamespace, storageKey(rel.Name, 1))
			require.NoError(t, err)

			stateObj, _, err := s.backend.readMultipartState(ctx, revisionFromRelease(rel))
			require.NoError(t, err)

			stateObj.head = head
			backup := *head
			backup.Key += "-backup"
			backup.UID, backup.ResourceVersion = "", ""
			require.NoError(t, s.backend.create(ctx, &backup))

			for _, objects := range [][]*storedObject{{stateObj, &backup}, {&backup, stateObj}} {
				snapshot := &historyMetadata{name: rel.Name}
				snapshot.setObjects(objects, nil)
				assert.Empty(t, snapshot.orphans())
				storedHead, storedState := snapshot.revisionObjects(testNamespace, 1)
				require.NotNil(t, storedHead)
				require.NotNil(t, storedState)
				assert.Equal(t, head.UID, storedHead.UID)
				assert.Equal(t, stateObj.UID, storedState.UID)
			}

			require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, rel.Name, 2, helmreleasecommon.StatusPendingUpgrade)))
			loaded, err := getTestRelease(ctx, s.storage, rel.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, rel.Config, loaded.Config())
		})
	}
}

func TestMultipartCleanupListsMetadataInOneBoundedPass(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, scenario := range []string{"complete", "over-limit", "failed-page"} {
			t.Run(string(kind)+"/"+scenario, func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)

				var heads []*storedObject
				for version := 1; version <= 2; version++ {
					rel := multipartTestRelease(t, version)
					require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
					head, err := s.backend.getObjectMetadata(ctx, testNamespace, storageKey(rel.Name, version))
					require.NoError(t, err)

					heads = append(heads, head)
				}

				objects, orphans, err := s.storage.revisionSnapshot(ctx, "multipart")
				require.NoError(t, err)
				require.Len(t, objects, 2)
				require.Empty(t, orphans)

				const staleKey = "nelm.release.v1.multipart.v1.config.stale.part-0"
				require.NoError(t, s.backend.create(ctx, &storedObject{
					Namespace: testNamespace, Key: staleKey, DataKey: multipartChunkKey, Body: []byte("stale"), Binary: true,
					Labels: map[string]string{storageLabelOwner: multipartOwner, storageLabelName: "multipart", storageLabelVersion: "1", multipartRoleLabel: "part", multipartGroupLabel: "config", multipartGenerationLabel: "stale"},
				}))

				client := paginateTestMultipartListing(t, s, heads)
				if scenario == "failed-page" {
					delete(client.pages, "next")
				}

				if scenario == "over-limit" {
					ignored := metav1.PartialObjectMetadata{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{
						storageLabelOwner: multipartOwner, storageLabelName: "multipart", storageLabelVersion: "3",
					}}}
					for _, token := range []string{"", "next"} {
						page := client.pages[token]
						page.Items = slices.DeleteFunc(page.Items, func(item metav1.PartialObjectMetadata) bool { return item.Labels[storageLabelOwner] != multipartOwner })
						page.Items = append(page.Items, slices.Repeat([]metav1.PartialObjectMetadata{ignored}, kubeStoragePageSize-len(page.Items))...)
					}

					client.pages["next"].Continue = "over-limit"
					client.pages["over-limit"] = &metav1.PartialObjectMetadataList{Items: []metav1.PartialObjectMetadata{ignored}}
				}

				s.client.ClearActions()

				inventory, err := s.backend.snapshotCleanup(ctx, testNamespace, "multipart")
				if err == nil || errors.Is(err, errMultipartCleanupLimit) {
					metadata := &historyMetadata{name: "multipart", loaded: true}
					metadata.setObjects(objects, nil)
					err = s.backend.deleteRevision(ctx, testNamespace, "multipart", 1, false, metadata, inventory)
				}

				_, staleErr := s.backend.getObjectMetadata(ctx, testNamespace, staleKey)
				if scenario == "failed-page" {
					require.ErrorContains(t, err, `unexpected continue token "next"`)
					assert.Zero(t, countActions(s.client.Actions(), "delete"))
					require.NoError(t, staleErr)
				} else {
					require.NoError(t, err)
					require.ErrorIs(t, staleErr, ErrReleaseNotFound)
				}

				var releaseWide, scoped int
				for _, request := range client.requests {
					if strings.Contains(request.LabelSelector, storageLabelVersion+"=") {
						scoped++
					} else {
						releaseWide++
					}
				}

				if scenario == "over-limit" {
					assert.Equal(t, 3, releaseWide)
					assert.Equal(t, 3, scoped, "the pruned revision is listed alone once the release-wide pass exceeds its limit")
				} else {
					assert.Equal(t, 2, releaseWide)
					assert.Zero(t, scoped)
				}
			})
		}
	}
}

func TestMultipartUninstallFinalizesHeadlessObjects(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			for version := 1; version <= 3; version++ {
				rel := multipartTestRelease(t, version)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			}

			for version := 1; version <= 3; version++ {
				require.NoError(t, s.backend.delete(ctx, testNamespace, storageKey("multipart", version)))
			}

			require.NoError(t, s.backend.delete(ctx, testNamespace, multipartStateName("multipart", 2)))
			revs, err := s.storage.Revisions(ctx, "multipart")
			require.NoError(t, err)
			assert.Empty(t, revs)
			s.client.ClearActions()
			s.metadataClient.ClearActions()
			require.NoError(t, s.storage.FinalizeUninstall(ctx, "multipart"))
			assert.Zero(t, countActions(s.client.Actions(), "get"))
			assert.Zero(t, countActions(s.client.Actions(), "list"))
			assert.Equal(t, 1, countActions(s.metadataClient.Actions(), "list"), "the objects of all revisions are listed once")
			objects, err := s.backend.multipartMetadata(ctx, testNamespace, "multipart", 0)
			require.NoError(t, err)
			assert.Empty(t, objects)
		})
	}
}

func TestMultipartOrphanCleanup(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, limit := range []int{0, 3} {
			t.Run(fmt.Sprintf("%s/limit-%d", kind, limit), func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)
				s.storage.historyLimit = limit
				rls := multipartTestRelease(t, 1)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
				state, _, err := s.backend.readMultipartState(ctx, revisionFromRelease(rls))
				require.NoError(t, err)
				head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
				require.NoError(t, err)
				assert.Equal(t, state.UID, head.Labels["werf.io/nelm-storage-state-uid"])

				ordinary := newTestReleaseWithStatus(rls.Name, 1, helmreleasecommon.StatusFailed)
				ordinary.Manifest = "real ordinary manifest"
				replacement := newTestStoredObject(t, ordinary)
				replacement.UID, replacement.ResourceVersion = head.UID, head.ResourceVersion
				replacement.Labels["werf.io/nelm-storage-state-uid"] = "different"
				require.NoError(t, s.backend.update(ctx, replacement))
				history, err := BuildHistory(ctx, rls.Name, s.storage)
				require.NoError(t, err)

				revs := history.Revisions()
				require.Len(t, revs, 1)
				assert.False(t, revs[0].Multipart)

				got, err := getTestRelease(ctx, s.storage, rls.Name, 1)
				require.NoError(t, err)
				assert.Equal(t, ordinary.Manifest, got.Manifest())
				next := multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusDeployed))

				s.client.PrependReactor("delete", s.backend.gvr().Resource, func(k8stesting.Action) (bool, runtime.Object, error) { return true, nil, assert.AnError })
				s.client.ClearActions()
				require.Error(t, createTestRevision(ctx, t, s.storage, next))
				assert.Zero(t, countActions(s.client.Actions(), "create"))
				s.client.ReactionChain = s.client.ReactionChain[1:]
				s.client.ClearActions()
				require.NoError(t, createTestRevision(ctx, t, s.storage, next))

				deletes := lo.FilterMap(s.client.Actions(), func(action k8stesting.Action, _ int) (string, bool) {
					if action.GetVerb() != "delete" {
						return "", false
					}

					return action.(k8stesting.DeleteAction).GetName(), true
				})

				require.Greater(t, len(deletes), 1)
				assert.Equal(t, state.Key, deletes[len(deletes)-1])

				for _, key := range deletes[:len(deletes)-1] {
					assert.Contains(t, key, ".part-")
				}

				gotHead, err := s.backend.get(ctx, testNamespace, head.Key)
				require.NoError(t, err)
				assert.Equal(t, replacement.ResourceVersion, gotHead.ResourceVersion)
			})
		}
	}
}

func TestMultipartLabelsCannotResurrectDeletingHead(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			obj, _, err := s.backend.readMultipartState(ctx, revisionFromRelease(rls))
			require.NoError(t, err)

			obj.kubeMeta.DeletionTimestamp = lo.ToPtr(metav1.Now())
			require.NoError(t, s.backend.update(ctx, obj))
			s.client.ClearActions()
			require.ErrorIs(t, s.storage.UpdateLabels(ctx, rls.Name, 1, map[string]string{"user": "new"}), ErrRevisionDeleting)
			require.NoError(t, s.backend.delete(ctx, testNamespace, storageKey(rls.Name, 1)))
			require.ErrorIs(t, s.storage.UpdateLabels(ctx, rls.Name, 1, map[string]string{"user": "new"}), ErrReleaseNotFound)

			for _, action := range s.client.Actions() {
				assert.NotContains(t, []string{"create", "update"}, action.GetVerb())
			}
		})
	}
}

func TestMultipartOriginAnnotationAloneDoesNotAuthorizeOverwrite(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
	head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
	require.NoError(t, err)
	trueRelease, err := decodeStoredObject(head)
	require.NoError(t, err)

	trueRelease.Manifest = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: real-new-release\n"
	trueRelease.Config = map[string]any{"real": true}
	replacement, err := newStoredObject(testNamespace, trueRelease, storageLabelModifiedAt)
	require.NoError(t, err)

	replacement.Labels[multipartStateUIDLabel] = "different-state"
	replacement.UID, replacement.ResourceVersion = head.UID, head.ResourceVersion
	require.NoError(t, s.backend.update(ctx, replacement))
	err = updateTestRevisionState(ctx, t, s.storage, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}, revisionStateFromRelease(rls), updateRevisionStateOptions{})
	require.NoError(t, err)
	observed, err := s.backend.get(ctx, testNamespace, head.Key)
	require.NoError(t, err)
	decoded, err := decodeStoredObject(observed)
	require.NoError(t, err)
	assert.Equal(t, trueRelease.Manifest, decoded.Manifest)
}

func TestMultipartPreparingMetadataCannotReplaceOrdinaryPayload(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	ordinary := newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed)
	ordinary.Manifest = "ordinary payload"
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, ordinary)))
	s.client.PrependReactor("create", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		object := multipartActionObject(t, kubeStorageKindSecret, action)
		if strings.Contains(object.Key, ".config.") {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, object.Key, errors.New("injected"))
		}

		return false, nil, nil
	})
	require.Error(t, writeTestOrdinaryRelease(ctx, t, s.storage, multipartTestRelease(t, 1)))
	s.client.ReactionChain = s.client.ReactionChain[1:]
	require.NoError(t, s.storage.UpdateLabels(ctx, ordinary.Name, 1, map[string]string{"user": "new"}))
	head, err := s.backend.get(ctx, testNamespace, storageKey(ordinary.Name, 1))
	require.NoError(t, err)
	decoded, err := decodeStoredObject(head)
	require.NoError(t, err)
	assert.Equal(t, ordinary.Manifest, decoded.Manifest)
	assert.Equal(t, "new", decoded.Labels["user"])
}

func TestMultipartStateUpdateKeepsGroups(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := context.Background()
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			revision := Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}
			_, before, err := s.backend.readMultipartState(ctx, revision)
			require.NoError(t, err)
			s.client.ClearActions()

			next := before.Info
			next.Status, next.Description, next.LastDeployed = helmreleasecommon.StatusFailed, "failure", time.Now().UTC().Truncate(time.Second)
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, revision, next, updateRevisionStateOptions{}))

			for _, action := range s.client.Actions() {
				if action.GetVerb() == "get" {
					assert.NotContains(t, action.(k8stesting.GetAction).GetName(), ".part-")
				}

				assert.NotEqual(t, "create", action.GetVerb(), "a state update creates no objects")
			}

			_, after, err := s.backend.readMultipartState(ctx, revision)
			require.NoError(t, err)
			assert.Equal(t, before.Groups, after.Groups)
			assert.Equal(t, next, after.Info)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusDeployed))))
			parts, err := s.backend.snapshotMultipartParts(ctx, testNamespace, after.Name, after.Revision, nil, nil)
			require.NoError(t, err)

			count := 0
			for _, descriptor := range after.Groups {
				count += descriptor.PartCount
			}

			assert.Len(t, parts, count)

			got, err := getTestRelease(ctx, s.storage, rls.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, rls.Config, got.Config())
			require.NoError(t, deleteTestRevision(ctx, t, s.storage, rls.Name, 1))
			parts, err = s.backend.snapshotMultipartParts(ctx, testNamespace, after.Name, after.Revision, nil, nil)
			require.NoError(t, err)
			assert.Empty(t, parts)
		})
	}
}

func TestMultipartUnpublishedAttemptRejectsUpdates(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	ordinary, err := newStoredObject(testNamespace, rls, storageLabelCreatedAt)
	require.NoError(t, err)

	state := newMultipartState(rls)
	object, err := multipartStateObject(state, ordinary)
	require.NoError(t, err)
	require.NoError(t, s.backend.writeMultipartObject(ctx, object, true))
	s.client.ClearActions()
	require.ErrorIs(t, s.storage.UpdateLabels(ctx, rls.Name, 1, map[string]string{"user": "new"}), ErrReleaseNotFound)
	require.ErrorIs(t, updateTestRevisionState(ctx, t, s.storage, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}, RevisionState{Status: helmreleasecommon.StatusFailed}, updateRevisionStateOptions{}), ErrReleaseNotFound)

	for _, action := range s.client.Actions() {
		assert.NotContains(t, []string{"create", "update"}, action.GetVerb())
	}
}

func TestMultipartDeleteContinuesWhenFinalizerDelaysRemoval(t *testing.T) {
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

				s.metadataClient.ClearActions()
				require.NoError(t, h.DeleteRelease(ctx, rls.Name, 1))
				assert.Zero(t, countActions(s.metadataClient.Actions(), "get"))
				assert.Empty(t, h.Revisions())

				retained, err := s.backend.getObjectMetadata(ctx, testNamespace, targetName)
				require.NoError(t, err)
				assert.True(t, retained.deleting)

				objects, err := s.backend.multipartMetadata(ctx, testNamespace, rls.Name, 1)
				require.NoError(t, err)

				if target == "head" {
					assert.Empty(t, objects)
				} else {
					require.Len(t, objects, 1)
					assert.Equal(t, targetName, objects[0].Key)

					_, err := s.backend.getObjectMetadata(ctx, testNamespace, storageKey(rls.Name, 1))
					require.ErrorIs(t, err, ErrReleaseNotFound)
				}
			})
		}
	}
}

func TestStorageMutationFidelity(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind)+"/promotion", func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			rls.Info.Annotations = map[string]string{"team": "legacy"}
			obj := newTestStoredObject(t, rls)
			obj.Body = encodeHelmRelease(t, rls)
			obj.Annotations = map[string]string{"team": "other"}
			require.NoError(t, s.backend.create(ctx, obj))
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, revisionFromRelease(rls), revisionStateFromRelease(rls), updateRevisionStateOptions{}))
			got, err := s.storage.LoadRevisionSummary(ctx, revisionFromRelease(rls))
			require.NoError(t, err)
			assert.Equal(t, "legacy", got.Annotations["team"])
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
			_, err := getTestRelease(ctx, s.storage, rls.Name, 1)
			require.ErrorContains(t, err, "archive")
			assert.NotContains(t, err.Error(), "synthetic-private-value")
		})
	}
}

func TestOrdinaryMetadataUpdatePreservesProvenance(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
			obj, err := newStoredObject(testNamespace, rls, storageLabelCreatedAt)
			require.NoError(t, err)
			delete(obj.Annotations, storageAnnotationReleaseVersion)
			require.NoError(t, s.backend.create(ctx, obj))

			state := revisionStateFromRelease(rls)
			state.Status = helmreleasecommon.StatusSuperseded
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}, state, updateRevisionStateOptions{}))
			head, err := s.backend.get(ctx, testNamespace, obj.Key)
			require.NoError(t, err)
			assert.NotContains(t, head.Annotations, storageAnnotationReleaseVersion)
			assert.Equal(t, "superseded", head.Labels[storageLabelStatus])
		})
	}
}

func TestOrdinaryStateUpdatePromotesWithoutReclassifying(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			payload := rls.Config["large"].(string)
			rls.Config["large"] = payload[:900000]
			ordinary, err := newStoredObject(testNamespace, rls, storageLabelCreatedAt)
			require.NoError(t, err)
			require.Less(t, len(ordinary.Body), multipartObjectLimit)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			head, err := s.backend.get(ctx, testNamespace, ordinary.Key)
			require.NoError(t, err)

			rls.Info.Description = payload[900000:1150000]
			grown, err := newStoredObject(testNamespace, rls, storageLabelModifiedAt)
			require.NoError(t, err)
			require.Greater(t, len(grown.Body), multipartObjectLimit)
			s.client.ClearActions()

			revision := Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, revision, revisionStateFromRelease(rls), updateRevisionStateOptions{}))

			stateReads := 0
			for _, action := range s.client.Actions() {
				if action.GetVerb() == "get" && action.(k8stesting.GetAction).GetName() == multipartStateName(rls.Name, 1) {
					stateReads++
				}
			}

			assert.Zero(t, stateReads)

			state, _, err := s.backend.readMultipartState(ctx, revision)
			require.NoError(t, err)

			var index struct {
				Predecessor map[string]string `json:"predecessor"`
			}
			require.NoError(t, json.Unmarshal(state.Body, &index))
			assert.Equal(t, map[string]string{"uid": head.UID, "resourceVersion": head.ResourceVersion}, index.Predecessor)

			data, err := s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{Config: true})
			require.NoError(t, err)
			assert.True(t, data.Multipart)
			assert.Equal(t, rls.Info.Description, data.State.Description)
			assert.Equal(t, rls.Config, data.Config)
		})
	}
}

func TestOrdinaryStateUpdateReusesReadObjects(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
			rls.Manifest = "saved manifest"
			rls.Config = map[string]any{"saved": "value"}
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			s.client.ClearActions()

			state := revisionStateFromRelease(rls)
			state.Status = helmreleasecommon.StatusFailed
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}, state, updateRevisionStateOptions{}))

			var stateReads, headReads int
			for _, action := range s.client.Actions() {
				if action.GetVerb() != "get" {
					continue
				}

				name := action.(k8stesting.GetAction).GetName()
				require.Contains(t, []string{multipartStateName(rls.Name, 1), storageKey(rls.Name, 1)}, name, "unexpected body read")

				if name == multipartStateName(rls.Name, 1) {
					stateReads++
				} else {
					headReads++
				}
			}

			assert.Zero(t, stateReads)
			assert.Equal(t, 1, headReads)
			assert.Equal(t, 1, countActions(s.client.Actions(), "update"))
			full, err := getTestRelease(ctx, s.storage, rls.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, helmreleasecommon.StatusFailed.String(), full.Status())
			assert.Equal(t, rls.Manifest, full.Manifest())
			assert.Equal(t, rls.Config, full.Config())
		})
	}
}

func TestRevisionMetadataPublicationPartialCompletion(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, operation := range []string{"state", "labels"} {
			t.Run(string(kind)+"/"+operation, func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)
				rls := multipartTestRelease(t, 1)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
				revision := Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}
				before, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
				require.NoError(t, err)

				mutate := func() error {
					switch operation {
					case "state":
						state := revisionStateFromRelease(rls)
						state.Status = helmreleasecommon.StatusFailed

						return updateTestRevisionState(ctx, t, s.storage, revision, state, updateRevisionStateOptions{})
					case "labels":
						return s.storage.UpdateLabels(ctx, rls.Name, 1, map[string]string{"team": "new"})
					default:
						panic(operation)
					}
				}

				s.client.PrependReactor("update", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
					obj := multipartActionObject(t, kind, action)
					if obj.DataKey == kubeStorageDataKey {
						return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: s.backend.gvr().Resource}, obj.Key, errors.New("injected"))
					}

					return false, nil, nil
				})
				s.client.ClearActions()
				require.ErrorContains(t, mutate(), "was saved")

				for _, action := range s.client.Actions() {
					if action.GetVerb() == "get" {
						assert.NotContains(t, action.(k8stesting.GetAction).GetName(), ".part-")
					}
				}

				data, err := s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{})
				require.NoError(t, err)

				switch operation {
				case "state":
					assert.Equal(t, helmreleasecommon.StatusFailed, data.State.Status)
				case "labels":
					assert.Equal(t, "new", data.Labels["team"])
				}

				head, err := s.backend.get(ctx, testNamespace, before.Key)
				require.NoError(t, err)
				assert.Equal(t, before.Body, head.Body)
				assert.Equal(t, before.Labels, head.Labels)
				assert.Equal(t, before.Annotations, head.Annotations)

				s.client.ReactionChain = s.client.ReactionChain[1:]

				require.NoError(t, mutate())

				head, err = s.backend.get(ctx, testNamespace, before.Key)
				require.NoError(t, err)

				switch operation {
				case "state":
					decoded, err := decodeStoredObject(head)
					require.NoError(t, err)
					assert.Equal(t, helmreleasecommon.StatusFailed, decoded.Info.Status)
				case "labels":
					assert.Equal(t, "new", head.Labels["team"])
				}
			})
		}
	}
}

func TestRevisionMetadataRejectsNamespaceMismatch(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
	s.client.ClearActions()

	revision := Revision{Name: rls.Name, Namespace: "another-namespace", Version: 1}
	state := revisionStateFromRelease(rls)
	state.Status = helmreleasecommon.StatusFailed
	require.Error(t, updateTestRevisionState(ctx, t, s.storage, revision, state, updateRevisionStateOptions{}))
	assert.Empty(t, s.client.Actions())
}

func TestStateUpdateReportsUnreadableAdmittedRevision(t *testing.T) {
	for _, test := range []struct {
		name    string
		release func(t *testing.T) *helmrelease.Release
		admit   func(labels map[string]string)
	}{
		{"multipart-phase-removed", func(t *testing.T) *helmrelease.Release { return multipartTestRelease(t, 1) }, func(labels map[string]string) {
			if labels[multipartRoleLabel] == "state" {
				delete(labels, multipartPhaseLabel)
			}
		}},
		{"multipart-phase-deleting", func(t *testing.T) *helmrelease.Release { return multipartTestRelease(t, 1) }, func(labels map[string]string) {
			if labels[multipartRoleLabel] == "state" {
				labels[multipartPhaseLabel] = "deleting"
			}
		}},
		{"ordinary-version-removed", func(t *testing.T) *helmrelease.Release {
			return newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
		}, func(labels map[string]string) {
			delete(labels, storageLabelVersion)
		}},
		{"ordinary-name-removed", func(t *testing.T) *helmrelease.Release {
			return newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusSuperseded)
		}, func(labels map[string]string) {
			delete(labels, storageLabelName)
		}},
		{"ordinary-owner-removed", func(t *testing.T) *helmrelease.Release {
			return newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
		}, func(labels map[string]string) {
			delete(labels, storageLabelOwner)
		}},
	} {
		for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
			t.Run(string(kind)+"/"+test.name, func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)
				rel := test.release(t)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

				history, err := BuildHistory(ctx, rel.Name, s.storage)
				require.NoError(t, err)

				before := history.Revisions()
				require.Len(t, before, 1)

				s.client.PrependReactor("update", s.backend.gvr().Resource, func(a k8stesting.Action) (bool, runtime.Object, error) {
					metadata, err := apimeta.Accessor(a.(k8stesting.UpdateAction).GetObject())
					require.NoError(t, err)
					test.admit(metadata.GetLabels())

					return false, nil, nil
				})

				err = history.UpdateReleaseState(ctx, before[0], RevisionState{Status: helmreleasecommon.StatusFailed}, UpdateReleaseStateOptions{})

				if before[0].Multipart {
					require.ErrorContains(t, err, "invalid multipart state phase")
					assert.Empty(t, history.Revisions())
				} else {
					require.ErrorContains(t, err, "does not match updated revision")
					assert.Equal(t, before, history.Revisions())
				}
			})
		}
	}
}
